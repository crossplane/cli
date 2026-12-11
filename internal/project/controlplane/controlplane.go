/*
Copyright 2026 The Crossplane Authors.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

// Package controlplane manages local development control planes.
package controlplane

import (
	"bytes"
	"context"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"

	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/v1/empty"
	"github.com/google/go-containerregistry/pkg/v1/layout"
	"github.com/moby/go-archive"
	mobyclient "github.com/moby/moby/client"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	kerrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/kind/pkg/apis/config/defaults"
	"sigs.k8s.io/kind/pkg/apis/config/v1alpha4"
	kind "sigs.k8s.io/kind/pkg/cluster"
	"sigs.k8s.io/yaml"

	"github.com/crossplane/crossplane-runtime/v2/pkg/errors"
	"github.com/crossplane/crossplane-runtime/v2/pkg/logging"

	pkgv1beta1 "github.com/crossplane/crossplane/apis/v2/pkg/v1beta1"

	"github.com/crossplane/cli/v2/apis/dev/v1alpha1"
	"github.com/crossplane/cli/v2/internal/docker"
	"github.com/crossplane/cli/v2/internal/project"
	"github.com/crossplane/cli/v2/internal/project/certs"
	"github.com/crossplane/cli/v2/internal/project/helm"
	"github.com/crossplane/cli/v2/pkg/images"
)

const (
	crossplaneNamespace = "crossplane-system"
)

// DevControlPlane is a local development control plane.
type DevControlPlane interface {
	// Info returns human-friendly information about the control plane.
	Info() string
	// Client returns a controller-runtime client for the control plane.
	Client() client.Client
	// Kubeconfig returns a kubeconfig for the control plane.
	Kubeconfig() clientcmd.ClientConfig
	// Teardown tears down the control plane, deleting any resources it may use.
	Teardown(ctx context.Context) error
	// Sideload sideloads packages into the control plane.
	Sideload(ctx context.Context, imgMap project.ImageTagMap, tag name.Tag) error
}

var _ DevControlPlane = (*localDevControlPlane)(nil)

type localDevControlPlane struct {
	name                string
	kubeconfig          clientcmd.ClientConfig
	client              client.Client
	registryDir         string
	registryContainerID string
	registryHostname    string
	registryStorage     docker.Storage
}

func (l *localDevControlPlane) Info() string {
	return fmt.Sprintf("Local dev control plane running in kind cluster %q.", l.name)
}

func (l *localDevControlPlane) Client() client.Client {
	return l.client
}

func (l *localDevControlPlane) Kubeconfig() clientcmd.ClientConfig {
	return l.kubeconfig
}

func (l *localDevControlPlane) Teardown(ctx context.Context) error {
	provider := kind.NewProvider()

	if err := ctx.Err(); err != nil {
		return err
	}

	if err := provider.Delete(l.name, ""); err != nil {
		return errors.Wrap(err, "failed to delete the local control plane")
	}

	if err := teardownLocalRegistry(ctx, l.registryContainerID); err != nil {
		return errors.Wrap(err, "failed to tear down registry")
	}

	_ = os.RemoveAll(l.registryDir)

	return nil
}

func (l *localDevControlPlane) Sideload(ctx context.Context, imgMap project.ImageTagMap, tag name.Tag) error {
	cfgImage, fnImages, err := project.SortImages(imgMap, tag.Repository.Name())
	if err != nil {
		return err
	}

	for repo, images := range fnImages {
		p := filepath.Join(l.registryDir, repo.RepositoryStr())
		if err := os.MkdirAll(p, 0o750); err != nil {
			return err
		}

		idx, _, err := project.BuildIndex(images...)
		if err != nil {
			return err
		}

		lp, err := layout.Write(p, empty.Index)
		if err != nil {
			return err
		}

		if err := lp.AppendIndex(idx, layout.WithAnnotations(map[string]string{
			"org.opencontainers.image.ref.name": tag.TagStr(),
		})); err != nil {
			return err
		}
	}

	p := filepath.Join(l.registryDir, tag.RepositoryStr())
	if err := os.MkdirAll(p, 0o750); err != nil {
		return err
	}

	lpath, err := layout.Write(p, empty.Index)
	if err != nil {
		return err
	}

	if err := lpath.AppendImage(cfgImage, layout.WithAnnotations(map[string]string{
		"org.opencontainers.image.ref.name": tag.TagStr(),
	})); err != nil {
		return err
	}

	// Make everything world-readable for unprivileged container access.
	if err := filepath.WalkDir(l.registryDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}

		if d.IsDir() {
			return os.Chmod(path, 0o755) //nolint:gosec // Container needs to read the dir.
		}

		return os.Chmod(path, 0o644) //nolint:gosec // Container needs to read the file.
	}); err != nil {
		return errors.Wrap(err, "failed to adjust permissions on sideloaded images")
	}

	rewrite := path.Join(l.registryHostname, tag.RepositoryStr())
	imgcfg := &pkgv1beta1.ImageConfig{
		Name: "local-registry",
		Spec: pkgv1beta1.ImageConfigSpec{
			MatchImages: []pkgv1beta1.ImageMatch{{
				Type:   pkgv1beta1.Prefix,
				Prefix: tag.Repository.Name(),
			}},
			RewriteImage: &pkgv1beta1.ImageRewrite{
				Prefix: rewrite,
			},
		},
	}

	if err := pkgv1beta1.AddToScheme(l.client.Scheme()); err != nil {
		return err
	}
	if err := l.client.Create(ctx, imgcfg); err != nil && !kerrors.IsAlreadyExists(err) {
		return errors.Wrap(err, "failed to create image config")
	}

	if l.registryStorage == nil {
		return errors.Errorf("registry storage is not initialized")
	}

	if err := l.registryStorage.Sync(ctx, l.registryContainerID); err != nil {
		return errors.Wrap(err, "failed to sync packages to registry")
	}

	return nil
}

// Option configures EnsureLocalDevControlPlane.
type Option func(*config)

type config struct {
	name              string
	crossplaneVersion string
	registryDir       string
	clusterAdmin      bool
	defaultMRAP       bool
	pipelineOCIRefs   bool
	log               logging.Logger
	kindConfig        *v1alpha4.Cluster
	internal          bool
	attachContainers  []string
	storageType       v1alpha1.StorageType
	caBundlePath      string
	caBundle          []byte
	extraHelmValues   map[string]any
	extraFlags        []string
}

// WithName sets the name of the local dev control plane.
func WithName(n string) Option {
	return func(c *config) {
		c.name = n
	}
}

// WithCrossplaneVersion sets the Crossplane version to install.
func WithCrossplaneVersion(v string) Option {
	return func(c *config) {
		c.crossplaneVersion = v
	}
}

// WithRegistryDir sets the directory for local registry images.
func WithRegistryDir(d string) Option {
	return func(c *config) {
		c.registryDir = d
	}
}

// WithClusterAdmin sets whether to grant Crossplane cluster admin privileges.
func WithClusterAdmin(enabled bool) Option {
	return func(c *config) {
		c.clusterAdmin = enabled
	}
}

// WithDefaultMRAP sets whether to install the default wildcard
// ManagedResourceActivationPolicy, which activates every managed resource CRD
// in the control plane.
func WithDefaultMRAP(enabled bool) Option {
	return func(c *config) {
		c.defaultMRAP = enabled
	}
}

// WithPipelineOCIReferences sets whether to enable Crossplane's alpha support for
// referencing functions by OCI reference in Composition and Operation
// pipelines.
func WithPipelineOCIReferences(enabled bool) Option {
	return func(c *config) {
		c.pipelineOCIRefs = enabled
	}
}

// WithLogger sets the logger for progress updates.
func WithLogger(l logging.Logger) Option {
	return func(c *config) {
		c.log = l
	}
}

// WithKindConfig sets the kind cluster configuration used to create the local dev control plane.
func WithKindConfig(kc *v1alpha4.Cluster) Option {
	return func(c *config) {
		c.kindConfig = kc
	}
}

// WithInternal configures the local development controlplane to use internal addresses
// in the exported kubeconfig. Set this to true when running crossplane project in a container.
func WithInternal(internal bool) Option {
	return func(c *config) {
		c.internal = internal
	}
}

// WithAttachContainers sets the existing containers to attach to the KinD
// network. Each entry accepts a Docker container name or ID.
func WithAttachContainers(attachContainers []string) Option {
	return func(c *config) {
		c.attachContainers = attachContainers
	}
}

// WithStorageType configures which kind of storage type to use in the local registry.
func WithStorageType(storageType v1alpha1.StorageType) Option {
	return func(c *config) {
		c.storageType = storageType
	}
}

// WithCustomCABundle makes the dev control plane trust an additional
// PEM-encoded CA bundle, such as the certificate of a TLS-intercepting
// proxy: the bundle is mounted into the kind node's trust store and added to
// the CA bundle Crossplane uses when pulling packages. The node's trust
// store is configured only when a cluster is created.
func WithCustomCABundle(path string) Option {
	return func(c *config) {
		c.caBundlePath = path
	}
}

// WithExtraHelmValues sets additional Helm values for the Crossplane
// installation, which are deep-merged over the default values.
func WithExtraHelmValues(v map[string]any) Option {
	return func(c *config) {
		c.extraHelmValues = v
	}
}

// WithExtraFlags sets additional flags to pass to Crossplane.
func WithExtraFlags(f []string) Option {
	return func(c *config) {
		c.extraFlags = f
	}
}

const (
	certDirName string = ".certs"
)

// EnsureLocalDevControlPlane creates or reuses a local kind-based development
// control plane with Crossplane installed.
func EnsureLocalDevControlPlane(ctx context.Context, opts ...Option) (DevControlPlane, error) { //nolint:gocyclo // Main orchestration function.
	cfg := &config{
		clusterAdmin: true,
		defaultMRAP:  true,
		log:          logging.NewNopLogger(),
		storageType:  v1alpha1.StorageTypeBindMount,
	}
	for _, opt := range opts {
		opt(cfg)
	}

	cfg.log.Debug("Checking Docker connectivity")
	if err := docker.Check(ctx); err != nil {
		return nil, errors.Wrap(err, "failed to connect to Docker; local dev control planes require a Docker-compatible container runtime")
	}

	// kind creates a docker container named <name>-control-plane, and uses the
	// name as the container's hostname. Hostnames can be at most 63 characters.
	nameLen := len(cfg.name)
	nameLen = min(nameLen, 63-len("-control-plane"))
	cfg.name = cfg.name[:nameLen]

	cfg.log.Debug("Ensuring kind cluster", "name", cfg.name, "internal", cfg.internal)
	if err := loadCustomCABundle(cfg); err != nil {
		return nil, err
	}

	kubeconfig, err := ensureKindCluster(*cfg)
	if err != nil {
		return nil, err
	}

	for _, containerRef := range cfg.attachContainers {
		err := docker.ConnectContainerToNetwork(ctx, containerRef, "kind")
		if err != nil {
			return nil, err
		}
	}

	restConfig, err := kubeconfig.ClientConfig()
	if err != nil {
		return nil, errors.Wrap(err, "cannot get rest config")
	}

	cl, err := client.New(restConfig, client.Options{
		Scheme: newScheme(),
	})
	if err != nil {
		return nil, errors.Wrap(err, "cannot construct control plane client")
	}

	// Create the crossplane namespace.
	ns := &corev1.Namespace{
		Name: crossplaneNamespace,
	}
	if err := cl.Create(ctx, ns); err != nil && !kerrors.IsAlreadyExists(err) {
		return nil, errors.Wrap(err, "failed to create crossplane-system namespace")
	}

	// Generate a CA and certificate for the local registry.
	regName := cfg.name + "-registry"
	cfg.log.Debug("Ensuring local registry certificate")
	certSecret, ca, err := ensureLocalRegistryCertificate(ctx, cl, regName, cfg.caBundle)
	if err != nil {
		return nil, errors.Wrap(err, "cannot generate certificate for registry")
	}

	// Create a directory to store cert and sideloaded images.
	registryDir := cfg.registryDir
	if registryDir == "" {
		registryDir = filepath.Join(os.TempDir(), "crossplane-local-registry")
	}
	registryDir = filepath.Join(registryDir, cfg.name)
	if err := os.MkdirAll(registryDir, 0o755); err != nil { //nolint:gosec // Container needs to read the dir.
		return nil, err
	}

	if err := writeRegistryCerts(ctx, registryDir, regName, certSecret); err != nil {
		return nil, err
	}

	// Create docker registry storage of the specified type (bind-mount or volume).
	destDir := project.LocalRegistryDataDir
	var storage docker.Storage
	switch cfg.storageType {
	case v1alpha1.StorageTypeBindMount:
		storage = docker.NewBindMountStorage(registryDir, destDir)
	case v1alpha1.StorageTypeVolume:
		certTarball, err := docker.TarDirectory(registryDir, archive.TarOptions{
			IncludeFiles: []string{certDirName},
		})
		if err != nil {
			return nil, errors.Wrap(err, "failed to tar cert-directory")
		}
		storage = docker.NewVolumeStorage(registryDir, destDir, certTarball)
	default:
		return nil, errors.Errorf("unknown registry storage type %q", cfg.storageType)
	}

	cfg.log.Debug("Ensuring local registry container")

	cid, err := ensureLocalRegistry(ctx, cl, storage, regName, certSecret)
	if err != nil {
		return nil, err
	}

	cfg.log.Debug("Ensuring Crossplane is installed")
	if err := ensureCrossplane(restConfig, *cfg, ca.Name); err != nil {
		return nil, err
	}

	cfg.log.Debug("Local dev control plane ready")
	return &localDevControlPlane{
		name:                cfg.name,
		kubeconfig:          kubeconfig,
		client:              cl,
		registryDir:         registryDir,
		registryContainerID: cid,
		registryHostname:    regName + ":5000",
		registryStorage:     storage,
	}, nil
}

func newScheme() *runtime.Scheme {
	sch := runtime.NewScheme()
	_ = clientgoscheme.AddToScheme(sch)
	return sch
}

// TeardownLocalDevControlPlane tears down a local dev control plane by name.
// It deletes the kind cluster, stops the registry container, and removes the
// registry data directory.
func TeardownLocalDevControlPlane(ctx context.Context, name string, registryDir string) error {
	// Truncate name the same way EnsureLocalDevControlPlane does.
	nameLen := len(name)
	nameLen = min(nameLen, 63-len("-control-plane"))
	name = name[:nameLen]

	provider := kind.NewProvider()

	existing, err := provider.List()
	if err != nil {
		return errors.Wrap(err, "failed to list kind clusters")
	}
	if !slices.Contains(existing, name) {
		return errors.Errorf("kind cluster %q not found", name)
	}

	if err := provider.Delete(name, ""); err != nil {
		return errors.Wrap(err, "failed to delete the local control plane")
	}

	// Stop and remove the registry container.
	regName := name + "-registry"
	cid, found, err := docker.GetContainerIDByName(ctx, regName, true)
	if err != nil {
		return errors.Wrap(err, "failed to look up registry container")
	}
	if found {
		if err := teardownLocalRegistry(ctx, cid); err != nil {
			return errors.Wrap(err, "failed to tear down registry")
		}
	}

	// Remove the registry data directory.
	if registryDir == "" {
		registryDir = filepath.Join(os.TempDir(), "crossplane-local-registry")
	}
	registryDir = filepath.Join(registryDir, name)
	_ = os.RemoveAll(registryDir)

	return nil
}

func ensureKindCluster(cfg config) (clientcmd.ClientConfig, error) {
	provider := kind.NewProvider()

	kubeconfigFile, err := os.CreateTemp("", "crossplane-*.kubeconfig")
	if err != nil {
		return nil, errors.Wrap(err, "failed to create temporary kubeconfig")
	}
	_ = kubeconfigFile.Close()
	defer func() { _ = os.Remove(kubeconfigFile.Name()) }()

	existing, err := provider.List()
	if err != nil {
		return nil, errors.Wrap(err, "failed to list kind clusters")
	}

	if !slices.Contains(existing, cfg.name) {
		if err := createNewKindCluster(provider, cfg, kubeconfigFile.Name()); err != nil {
			return nil, err
		}
	}

	if err := provider.ExportKubeConfig(cfg.name, kubeconfigFile.Name(), cfg.internal); err != nil {
		return nil, errors.Wrap(err, "failed to get kubeconfig for kind cluster")
	}

	kubeconfigBytes, err := os.ReadFile(kubeconfigFile.Name())
	if err != nil {
		return nil, errors.Wrap(err, "failed to load kubeconfig")
	}

	kubeconfig, err := clientcmd.NewClientConfigFromBytes(kubeconfigBytes)
	if err != nil {
		return nil, errors.Wrap(err, "failed to parse kubeconfig")
	}

	return kubeconfig, nil
}

func createNewKindCluster(provider *kind.Provider, c config, kubeconfigPath string) error {
	cfg := createKindClusterConfig()

	if c.kindConfig != nil {
		cfg = c.kindConfig
	}

	mountCustomCABundle(cfg, c.caBundlePath)

	cfgBytes, err := yaml.Marshal(cfg)
	if err != nil {
		return errors.Wrap(err, "failed to marshal kind config")
	}

	options := []kind.CreateOption{
		kind.CreateWithRawConfig(cfgBytes),
		kind.CreateWithDisplayUsage(false),
		kind.CreateWithDisplaySalutation(false),
		kind.CreateWithKubeconfigPath(kubeconfigPath),
	}
	if c.kindConfig == nil {
		options = append(options, kind.CreateWithNodeImage(defaults.Image))
	}

	if err := provider.Create(c.name, options...); err != nil {
		return errors.Wrap(err, "failed to create kind cluster")
	}

	return nil
}

func createKindClusterConfig() *v1alpha4.Cluster {
	return &v1alpha4.Cluster{
		APIVersion: "kind.x-k8s.io/v1alpha4",
		Kind:       "Cluster",
		Nodes: []v1alpha4.Node{{
			Role: v1alpha4.ControlPlaneRole,
		}},
		ContainerdConfigPatches: []string{
			"[plugins.\"io.containerd.grpc.v1.cri\".registry]\nconfig_path = \"/etc/containerd/certs.d\"\n",
		},
	}
}

// writeRegistryCerts writes the registry's TLS material under the registry
// directory, recreating a registry whose persisted CA no longer matches so
// its storage and the cluster trust agree.
func writeRegistryCerts(ctx context.Context, registryDir, regName string, certSecret *corev1.Secret) error {
	certDir := filepath.Join(registryDir, certDirName)
	if err := os.MkdirAll(certDir, 0o755); err != nil { //nolint:gosec // Container needs to read the dir.
		return errors.Wrap(err, "failed to create cert directory")
	}
	// Check the persisted CA before replacing it. A registry initialized with a
	// different CA must be recreated so its storage and the cluster trust agree.
	existing, found, err := docker.GetContainerIDByName(ctx, regName, true)
	if err != nil {
		return errors.Wrap(err, "failed to look up existing registry container")
	}
	if found {
		//nolint:gosec // We don't do anything dangerous with the CA data.
		caData, err := os.ReadFile(filepath.Join(certDir, "ca.crt"))
		if err != nil || !bytes.Equal(caData, certSecret.Data[certs.SecretKeyCACert]) {
			if err := teardownLocalRegistry(ctx, existing); err != nil {
				return errors.Wrap(err, "failed to tear down outdated registry")
			}
		}
	}

	if err := os.WriteFile(filepath.Join(certDir, "ca.crt"), certSecret.Data[certs.SecretKeyCACert], 0o644); err != nil { //nolint:gosec // Container needs to read the file.
		return errors.New("failed to write ca cert")
	}
	if err := os.WriteFile(filepath.Join(certDir, "tls.crt"), certSecret.Data[corev1.TLSCertKey], 0o644); err != nil { //nolint:gosec // Container needs to read the file.
		return errors.New("failed to write tls cert")
	}
	if err := os.WriteFile(filepath.Join(certDir, "tls.key"), certSecret.Data[corev1.TLSPrivateKeyKey], 0o644); err != nil { //nolint:gosec // Container needs to read the file.
		return errors.New("failed to write tls key")
	}

	return nil
}

// loadCustomCABundle loads and validates the configured custom CA bundle,
// if any, before anything is created. The path is bind-mounted into the
// kind node container, which requires an absolute path.
func loadCustomCABundle(cfg *config) error {
	if cfg.caBundlePath == "" {
		return nil
	}

	abs, err := filepath.Abs(cfg.caBundlePath)
	if err != nil {
		return errors.Wrap(err, "failed to resolve CA bundle path")
	}
	cfg.caBundlePath = abs
	cfg.caBundle, err = certs.LoadCABundle(abs)

	return err
}

// nodeCustomCACertPath is where a custom CA bundle is mounted in kind
// nodes. Go programs, including containerd, load all certificates in
// /etc/ssl/certs in addition to the distribution bundle, so mounting the
// file there adds the custom CAs to the nodes' trust store without
// replacing anything.
const nodeCustomCACertPath = "/etc/ssl/certs/crossplane-custom-ca.pem"

// mountCustomCABundle mounts the CA bundle at path into every node's trust
// store, so containerd trusts it when pulling images, e.g. through a
// TLS-intercepting proxy. An empty path mounts nothing.
func mountCustomCABundle(cfg *v1alpha4.Cluster, path string) {
	if path == "" {
		return
	}
	for i := range cfg.Nodes {
		cfg.Nodes[i].ExtraMounts = append(cfg.Nodes[i].ExtraMounts, v1alpha4.Mount{
			HostPath:      path,
			ContainerPath: nodeCustomCACertPath,
			Readonly:      true,
		})
	}
}

// pipelineOCIRefsFlag enables Crossplane's alpha support for referencing
// functions by OCI reference in pipelines.
const pipelineOCIRefsFlag = "--enable-pipeline-oci-references"

// ensureCrossplane installs Crossplane in the control plane if it isn't already
// installed. It returns an error if an existing installation doesn't match cfg
// closely enough to run the project.
func ensureCrossplane(restConfig *rest.Config, cfg config, caConfigMap string) error {
	dist := currentDistribution()

	mgrOpts := []helm.ManagerOption{helm.Wait()}
	if dist.VersionFilter != nil {
		mgrOpts = append(mgrOpts, helm.WithVersionFilter(dist.VersionFilter))
	}
	mgr, err := helm.NewManager(restConfig,
		dist.Chart,
		dist.RepoURL,
		crossplaneNamespace,
		mgrOpts...,
	)
	if err != nil {
		return errors.Wrap(err, "failed to build new helm manager")
	}

	// If the distribution is already installed, check the version and that it
	// supports the features we need.
	if v, err := mgr.GetCurrentVersion(); err == nil {
		if cfg.crossplaneVersion != "" && v != cfg.crossplaneVersion {
			return errors.Errorf("existing cluster has wrong crossplane version installed: got %s, want %s", v, cfg.crossplaneVersion)
		}
		if !cfg.pipelineOCIRefs {
			return nil
		}
		values, err := mgr.GetCurrentValues()
		if err != nil {
			return errors.Wrap(err, "failed to get existing crossplane installation's values")
		}
		if installed, _ := values["args"].([]any); !slices.Contains(installed, any(pipelineOCIRefsFlag)) {
			return errors.Errorf("existing cluster's crossplane installation isn't running with %s; delete it with \"crossplane project stop\" and try again", pipelineOCIRefsFlag)
		}
		return nil
	}

	values, err := crossplaneHelmValues(dist, caConfigMap, cfg)
	if err != nil {
		return err
	}

	if err = mgr.Install(cfg.crossplaneVersion, values); err != nil {
		return errors.Wrap(err, "failed to install crossplane")
	}

	return nil
}

func crossplaneHelmValues(dist Distribution, caConfigMap string, cfg config) (map[string]any, error) {
	// The provider's values are merged over the distribution's, so the
	// provider's flags keep working regardless of the distribution. The
	// distribution owns its own args, including the defaults.
	values := dist.Values
	if values == nil {
		values = map[string]any{}
	}
	values["registryCaBundleConfig"] = map[string]string{
		"name": caConfigMap,
		"key":  certs.SecretKeyCACert,
	}
	values["rbac"] = map[string]any{
		"clusterAdmin": cfg.clusterAdmin,
	}

	if !cfg.defaultMRAP {
		// The chart defaults provider.defaultActivations to ["*"], which makes
		// Crossplane create a wildcard ManagedResourceActivationPolicy. An
		// explicit null removes the chart default during value coalescing, so
		// no activations are passed and no default MRAP is created.
		values["provider"] = map[string]any{
			"defaultActivations": nil,
		}
	}

	mergeValues(values, cfg.extraHelmValues)

	flags := slices.Clone(cfg.extraFlags)
	if cfg.pipelineOCIRefs {
		flags = append(flags, pipelineOCIRefsFlag)
	}
	if len(flags) > 0 {
		var args []any
		switch a := values["args"].(type) {
		case nil:
		case []any:
			args = slices.Clone(a)
		default:
			return nil, errors.Errorf("helm value args must be a list, got %T", a)
		}
		for _, f := range flags {
			args = append(args, f)
		}
		values["args"] = args
	}

	return values, nil
}

// mergeValues deep-merges src into dst, with src taking precedence.
func mergeValues(dst, src map[string]any) {
	for k, sv := range src {
		sm, sok := sv.(map[string]any)
		dm, dok := dst[k].(map[string]any)
		if sok && dok {
			mergeValues(dm, sm)
			continue
		}
		dst[k] = sv
	}
}

func ensureLocalRegistry(ctx context.Context, cl client.Client, storage docker.Storage, regName string, certSecret *corev1.Secret) (string, error) {
	regImage := images.ToolImage(images.ToolDevRegistry)
	networkName := "kind"

	// Check for existing registry container.
	existing, found, err := docker.GetContainerIDByName(ctx, regName, true)
	if err != nil {
		return "", errors.Wrap(err, "failed to look up existing registry container")
	}
	if found {
		cli, err := docker.NewClient()
		if err != nil {
			return "", errors.Wrap(err, "failed to connect to Docker to reconcile existing registry network")
		}
		inspect, err := cli.ContainerInspect(ctx, existing, mobyclient.ContainerInspectOptions{})
		if err != nil {
			return "", errors.Wrap(err, "failed to inspect existing registry container")
		}

		storageMatches := false
		for _, mount := range inspect.Container.Mounts {
			if mount.Destination == storage.DestDir() && string(mount.Type) == string(storage.Type()) {
				storageMatches = true
				break
			}
		}

		if !storageMatches {
			if err := teardownLocalRegistry(ctx, existing); err != nil {
				return "", errors.Wrap(err, "failed to recreate registry with selected storage backend")
			}
		} else {
			if err := docker.StartContainerByID(ctx, existing); err != nil {
				return "", errors.Wrap(err, "failed to start existing registry container")
			}
			return existing, nil
		}
	}

	// Find the cluster's docker network, so the registry can join it.
	nid, found, err := docker.GetNetworkIDByName(ctx, networkName)
	if err != nil {
		return "", errors.Wrap(err, "failed to get docker network ID")
	}
	if !found {
		return "", errors.Errorf("missing docker network %q", networkName)
	}

	// Start the registry container.
	storageOptions := storage.ContainerOptions()
	startOptions := make([]docker.StartContainerOption, 0, 2+len(storageOptions))
	startOptions = append(startOptions,
		docker.StartWithCommand([]string{
			"serve",
			"--dir=" + storage.DestDir(),
			"--api-push=false",
			"--store-ro",
			"--tls-cert=" + filepath.Join(storage.DestDir(), certDirName, "tls.crt"),
			"--tls-key=" + filepath.Join(storage.DestDir(), certDirName, "tls.key"),
		}),
		docker.StartWithNetworkID(nid))
	startOptions = append(startOptions, storageOptions...)

	cid, err := docker.StartContainer(ctx, regName, regImage, startOptions...)
	if err != nil {
		return "", errors.Wrap(err, "failed to start registry container")
	}

	// Configure containerd in the cluster to accept the local registry's CA
	// certificate.
	if err := configureContainerdLocalRegistry(ctx, cl, regName, string(certSecret.Data[certs.SecretKeyCACert])); err != nil {
		return "", errors.Wrap(err, "failed to configure registry in kind cluster")
	}

	return cid, nil
}

func teardownLocalRegistry(ctx context.Context, cid string) error {
	return errors.Wrap(docker.StopContainerByID(ctx, cid), "failed to stop registry container")
}

func ensureLocalRegistryCertificate(ctx context.Context, cl client.Client, hostname string, customCABundle []byte) (*corev1.Secret, *corev1.ConfigMap, error) {
	const secretName = "local-registry-tls"

	gen := certs.NewTLSCertificateGenerator(crossplaneNamespace, certs.RootCACertSecretName,
		certs.TLSCertificateGeneratorWithServerSecretName(secretName, []string{hostname}),
	)

	if err := gen.Run(ctx, cl); err != nil {
		return nil, nil, errors.Wrap(err, "failed to generate local registry certificate")
	}

	var s corev1.Secret
	if err := cl.Get(ctx, types.NamespacedName{Namespace: crossplaneNamespace, Name: secretName}, &s); err != nil {
		return nil, nil, errors.Wrap(err, "failed to retrieve local registry certificate")
	}

	// The custom CA bundle rides along in the configmap Crossplane reads
	// its registry CA trust from, so package pulls trust it too.
	cm := &corev1.ConfigMap{
		Name:      "local-registry-cert",
		Namespace: crossplaneNamespace,
		BinaryData: map[string][]byte{
			certs.SecretKeyCACert: certs.MergeCABundles(s.Data[certs.SecretKeyCACert], customCABundle),
		},
	}
	if err := cl.Create(ctx, cm); err != nil && !kerrors.IsAlreadyExists(err) {
		return nil, nil, errors.Wrap(err, "failed to save local registry ca certificate")
	}

	return &s, cm, nil
}

func configureContainerdLocalRegistry(ctx context.Context, cl client.Client, regName, caCert string) error {
	hostsToml := fmt.Sprintf(`server = "https://%s:5000"

[host."https://%s:5000"]
  ca = "ca.crt"
`, regName, regName)
	cmd := fmt.Sprintf("mkdir -p /containerd-certs/%s:5000", regName)
	cmd += fmt.Sprintf("&& echo '%s' > /containerd-certs/%s:5000/ca.crt", caCert, regName)
	cmd += fmt.Sprintf("&& echo '%s' > /containerd-certs/%s:5000/hosts.toml", hostsToml, regName)
	j := &batchv1.Job{
		Name:      "configure-kind-registry",
		Namespace: "default",
		Spec: batchv1.JobSpec{
			Template: corev1.PodTemplateSpec{
				Spec: corev1.PodSpec{
					RestartPolicy: corev1.RestartPolicyNever,
					Containers: []corev1.Container{{
						Name: "configurator",
						VolumeMounts: []corev1.VolumeMount{{
							Name:      "containerd-certs",
							MountPath: "/containerd-certs",
						}},
						Image:   images.ToolImage(images.ToolDevRegistryConfigurator),
						Command: []string{"sh", "-c", cmd},
					}},
					Volumes: []corev1.Volume{{
						Name: "containerd-certs",
						HostPath: &corev1.HostPathVolumeSource{
							Path: "/etc/containerd/certs.d",
						},
					}},
				},
			},
		},
	}

	if err := cl.Create(ctx, j); err != nil && !kerrors.IsAlreadyExists(err) {
		return err
	}

	return nil
}
