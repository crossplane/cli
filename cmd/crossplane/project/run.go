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

package project

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/go-containerregistry/pkg/name"
	"github.com/spf13/afero"
	"golang.org/x/sync/errgroup"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
	"sigs.k8s.io/kind/pkg/apis/config/v1alpha4"
	"sigs.k8s.io/yaml"

	"github.com/crossplane/crossplane-runtime/v2/pkg/errors"
	"github.com/crossplane/crossplane-runtime/v2/pkg/logging"

	xpkgv1 "github.com/crossplane/crossplane/apis/v2/pkg/v1"
	xpkgv1beta1 "github.com/crossplane/crossplane/apis/v2/pkg/v1beta1"

	devv1alpha1 "github.com/crossplane/cli/v2/apis/dev/v1alpha1"
	"github.com/crossplane/cli/v2/internal/async"
	"github.com/crossplane/cli/v2/internal/config"
	"github.com/crossplane/cli/v2/internal/dependency"
	"github.com/crossplane/cli/v2/internal/project"
	"github.com/crossplane/cli/v2/internal/project/controlplane"
	"github.com/crossplane/cli/v2/internal/project/functions"
	"github.com/crossplane/cli/v2/internal/project/projectfile"
	"github.com/crossplane/cli/v2/internal/schemas/generator"
	"github.com/crossplane/cli/v2/internal/schemas/manager"
	"github.com/crossplane/cli/v2/internal/schemas/runner"
	"github.com/crossplane/cli/v2/internal/terminal"
	clixpkg "github.com/crossplane/cli/v2/internal/xpkg"
	"github.com/crossplane/cli/v2/pkg/render"

	_ "embed"
)

//go:embed help/run.md
var runHelp string

// RunCmd builds a project and runs it in a local dev control plane.
type RunCmd struct {
	ProjectFile    string `default:"${project_file}"       help:"Path to project definition."                 short:"f"`
	Repository     string `help:"Override the repository." optional:""`
	MaxConcurrency uint   `default:"8"                     help:"Max concurrent builds."`
	CacheDir       string `env:"CROSSPLANE_XPKG_CACHE"     help:"Directory for cached xpkg package contents." name:"cache-dir"`

	ControlPlaneName  string        `help:"Name of the dev control plane. Defaults to project name."`
	Provider          string        `help:"Dev control plane provider to run the project on. Defaults to the provider in the project's runtime configuration, or the built-in kind provider."`
	CrossplaneVersion string        `help:"Version of Crossplane to install."`
	Internal          *bool         `help:"Use internal addresses in the exported kubeconfig. Enable if running crossplane project in a container. This overrides the corresponding configuration in the project file."`
	KindConfig        string        `help:"The path to the KinD configuration which should be used to create the local development cluster. This overrides the corresponding configuration in the project file."`
	RegistryDir       string        `help:"Directory for local registry images."`
	CABundle          string        `env:"CROSSPLANE_CA_BUNDLE"                                                                                                                                                         help:"Path to a PEM-encoded CA bundle the dev control plane trusts in addition to its defaults, such as the certificate of a TLS-intercepting proxy. Overrides the project's runtime configuration." name:"ca-bundle" type:"existingfile"`
	ClusterAdmin      bool          `default:"true"                                                                                                                                                                     help:"Grant Crossplane the cluster-admin role."                                                                                                                                                      negatable:""`
	DefaultMRAP       bool          `default:"true"                                                                                                                                                                     help:"Install the default wildcard ManagedResourceActivationPolicy in the dev control plane."                                                                                                        negatable:""`
	Timeout           time.Duration `default:"5m"                                                                                                                                                                       help:"Max wait for project readiness."`
	InitResources     []string      `help:"Resources to apply before installing."                                                                                                                                       type:"path"`
	ExtraResources    []string      `help:"Resources to apply after installing."                                                                                                                                        type:"path"`

	proj    *devv1alpha1.Project
	projFS  afero.Fs
	projDir string

	initResources  []runtime.RawExtension
	extraResources []runtime.RawExtension
	kindConfig     *v1alpha4.Cluster
	xpHelmValues   map[string]any
}

// caBundlePath resolves the CA bundle to trust: the flag, or the project's
// runtime configuration with its project-relative path resolved against the
// project root. Validation rejects absolute paths in the project file.
func (c *RunCmd) caBundlePath() string {
	if c.CABundle != "" {
		return c.CABundle
	}
	fromProject := c.proj.Spec.Runtime.Kind.CABundlePath
	if fromProject == "" {
		return ""
	}
	return filepath.Join(c.projDir, fromProject)
}

// Help returns help for the run command.
func (c *RunCmd) Help() string {
	return runHelp
}

// AfterApply parses flags and reads the project file.
func (c *RunCmd) AfterApply() error {
	projFilePath, err := filepath.Abs(c.ProjectFile)
	if err != nil {
		return err
	}
	projDirPath := filepath.Dir(projFilePath)
	c.projDir = projDirPath
	c.projFS = afero.NewBasePathFs(afero.NewOsFs(), projDirPath)

	projFileName := filepath.Base(c.ProjectFile)
	prj, err := projectfile.Parse(c.projFS, projFileName)
	if err != nil {
		return errors.Wrapf(err, "failed to parse project file %q", c.ProjectFile)
	}
	c.proj = prj

	for _, m := range c.InitResources {
		yamls, err := render.LoadYAMLStream(afero.NewOsFs(), m)
		if err != nil {
			return errors.Wrapf(err, "failed to read init resources from %s", m)
		}
		for _, bs := range yamls {
			var e runtime.RawExtension
			if err := yaml.Unmarshal(bs, &e); err != nil {
				return errors.Wrapf(err, "failed to unmarshal init resource from %s", m)
			}
			c.initResources = append(c.initResources, e)
		}
	}
	for _, m := range c.ExtraResources {
		yamls, err := render.LoadYAMLStream(afero.NewOsFs(), m)
		if err != nil {
			return errors.Wrapf(err, "failed to read extra resources from %s", m)
		}
		for _, bs := range yamls {
			var e runtime.RawExtension
			if err := yaml.Unmarshal(bs, &e); err != nil {
				return errors.Wrapf(err, "failed to unmarshal extra resource from %s", m)
			}
			c.extraResources = append(c.extraResources, e)
		}
	}

	if len(strings.TrimSpace(c.KindConfig)) == 0 {
		c.KindConfig = c.proj.Spec.Runtime.Kind.Config.Path
	}

	if len(strings.TrimSpace(c.KindConfig)) > 0 {
		kindCfgBytes, err := afero.ReadFile(c.projFS, c.KindConfig)
		if err != nil {
			return errors.Wrapf(err, "failed to load kind configuration from %q", c.KindConfig)
		}

		kindCfg := &v1alpha4.Cluster{}
		if err := yaml.Unmarshal(kindCfgBytes, kindCfg); err != nil {
			return errors.Wrapf(err, "failed to unmarshal KinD configuration from %q", c.KindConfig)
		}

		c.kindConfig = kindCfg
	}

	if v := c.proj.Spec.Runtime.Crossplane.ExtraHelmValues; len(v) > 0 {
		if err := yaml.Unmarshal(v, &c.xpHelmValues); err != nil {
			return errors.Wrap(err, "failed to parse crossplane extraHelmValues")
		}
	}

	return nil
}

// resolveRunOptions applies command overrides and project runtime defaults.
func (c *RunCmd) resolveRunOptions() error {
	if c.Internal == nil {
		c.Internal = &c.proj.Spec.Runtime.Kind.Internal
	}

	if c.Repository != "" {
		ref, err := name.NewRepository(c.Repository)
		if err != nil {
			return errors.Wrap(err, "failed to parse repository")
		}
		c.proj.Spec.Repository = ref.String()
	}

	if c.ControlPlaneName == "" {
		c.ControlPlaneName = "crossplane-" + c.proj.Name
	}

	if c.Internal == nil {
		c.Internal = &c.proj.Spec.Runtime.Kind.Internal
	}

	return nil
}

// Run executes the run command.
func (c *RunCmd) Run(logger logging.Logger, sp terminal.SpinnerPrinter, cfg *config.Config) error { //nolint:gocyclo // Main command orchestration.
	ctx := context.Background()

	if err := c.resolveRunOptions(); err != nil {
		return err
	}

	schemasFS := afero.NewBasePathFs(c.projFS, c.proj.Spec.Paths.Schemas)
	generators := generator.Filter(
		generator.AllLanguages(
			generator.WithGoModelAccessors(cfg.Features.GenerateGoModelAccessors),
			generator.WithGoRuntimeObjects(cfg.Features.GenerateGoRuntimeObjects),
			generator.WithGoRequiredObjectFields(cfg.Features.GenerateGoRequiredObjectFields),
		),
		c.proj.Spec.Schemas.GetLanguages(),
	)
	schemaRunner := runner.NewRealSchemaRunner(runner.WithImageConfig(c.proj.Spec.ImageConfigs))
	schemaMgr := manager.New(schemasFS, generators, schemaRunner)
	client, err := clixpkg.NewClient(clixpkg.WithCacheDir(afero.NewOsFs(), cmp.Or(c.CacheDir, dependency.DefaultCacheDir())), clixpkg.WithImageConfigs(c.proj.Spec.ImageConfigs))
	if err != nil {
		return errors.Wrap(err, "cannot create xpkg client")
	}

	depMgr := dependency.NewManager(c.proj, c.projFS,
		dependency.WithProjectFile(c.ProjectFile),
		dependency.WithSchemaFS(schemasFS),
		dependency.WithSchemaGenerators(generators),
		dependency.WithSchemaRunner(schemaRunner),
		dependency.WithXpkgClient(client),
	)

	// The builder may decompress function runtime tarballs into this directory;
	// the built images read from it lazily, so we remove it only after they have
	// been sideloaded below.
	tempDir, err := os.MkdirTemp("", "crossplane-build-")
	if err != nil {
		return errors.Wrap(err, "failed to create temporary build directory")
	}
	defer os.RemoveAll(tempDir) //nolint:errcheck // Best-effort cleanup of temporary files.

	b := project.NewBuilder(
		project.BuildWithMaxConcurrency(c.MaxConcurrency),
		project.BuildWithFunctionIdentifier(functions.DefaultIdentifier),
		project.BuildWithSchemaManager(schemaMgr),
		project.BuildWithDependencyManager(depMgr),
		project.BuildWithTempDir(tempDir),
		project.BuildWithBaseImageCacheDir(functions.DefaultBaseImageCacheDir()),
	)

	var (
		imgMap project.ImageTagMap
		devCtp controlplane.DevControlPlane
	)

	// The project selects the provider that runs its dev control plane; the
	// flag overrides it.
	providerName := c.proj.Spec.Runtime.Provider
	if c.Provider != "" {
		providerName = c.Provider
	}
	provider, err := controlplane.LookupProvider(providerName)
	if err != nil {
		return err
	}

	// Parallel build + control plane setup with async spinners.
	err = sp.WrapAsyncWithSuccessSpinners(func(ch async.EventChannel) error {
		eg, egCtx := errgroup.WithContext(ctx)

		eg.Go(func() error {
			ch.SendEvent("Setting up control plane", async.EventStatusStarted)
			var ctpErr error
			// Only the built-in kind provider understands kind options;
			// other providers get none from this command.
			var po any
			if _, ok := provider.(*controlplane.KindProvider); ok {
				po = controlplane.KindOptions{
					RegistryDir:      c.RegistryDir,
					Internal:         *c.Internal,
					KindConfig:       c.kindConfig,
					AttachContainers: c.proj.Spec.Runtime.Kind.Network.AttachContainers,
					StorageType:      devv1alpha1.StorageType(c.proj.Spec.Runtime.Registry.Storage.Type),
					CABundlePath:     c.caBundlePath(),
				}
			}
			devCtp, ctpErr = provider.Ensure(egCtx, controlplane.EnsureOptions{
				Name:              c.ControlPlaneName,
				CrossplaneVersion: c.CrossplaneVersion,
				ClusterAdmin:      c.ClusterAdmin,
				DefaultMRAP:       c.DefaultMRAP,
				Logger:            logger,
				Project:           c.proj,
				ExtraHelmValues:   c.xpHelmValues,
				ExtraFlags:        c.proj.Spec.Runtime.Crossplane.ExtraFlags,
			}, po)
			if ctpErr != nil {
				ch.SendEvent("Setting up control plane", async.EventStatusFailure)
				return ctpErr
			}

			bld := runtime.NewSchemeBuilder(
				xpkgv1.SchemeBuilder.AddToScheme,
				xpkgv1beta1.SchemeBuilder.AddToScheme,
			)
			if err := bld.AddToScheme(devCtp.Client().Scheme()); err != nil {
				ch.SendEvent("Setting up control plane", async.EventStatusFailure)
				return err
			}
			ch.SendEvent("Setting up control plane", async.EventStatusSuccess)
			return nil
		})

		eg.Go(func() error {
			var buildErr error
			imgMap, _, buildErr = b.Build(egCtx, c.proj, c.projFS,
				project.BuildWithLogger(logger),
				project.BuildWithEventChannel(ch),
			)
			return buildErr
		})

		return eg.Wait()
	})
	if err != nil {
		return err
	}

	// Sideload built images into the local registry.
	tagStr := fmt.Sprintf("%s:v0.0.0-%d", c.proj.Spec.Repository, time.Now().Unix())
	tag, err := name.NewTag(tagStr, name.StrictValidation)
	if err != nil {
		return errors.Wrap(err, "failed to construct image tag")
	}

	logger.Debug("Loading packages into control plane")
	if err := sp.WrapWithSuccessSpinner("Loading packages into control plane", func() error {
		return devCtp.Sideload(ctx, imgMap, tag)
	}); err != nil {
		return errors.Wrap(err, "failed to sideload packages")
	}

	// Apply init resources.
	if len(c.initResources) > 0 {
		logger.Debug("Applying init resources")
		if err := sp.WrapWithSuccessSpinner("Applying init resources", func() error {
			return project.ApplyResources(ctx, devCtp.Client(), c.initResources)
		}); err != nil {
			return errors.Wrap(err, "failed to apply init resources")
		}
	}

	// Install the configuration and wait for readiness.
	readyCtx := ctx
	if c.Timeout != 0 {
		timeoutCtx, cancel := context.WithTimeout(ctx, c.Timeout)
		defer cancel()
		readyCtx = timeoutCtx
	}

	logger.Debug("Installing configuration package")
	if err := sp.WrapWithSuccessSpinner("Installing configuration", func() error {
		return project.InstallConfiguration(readyCtx, devCtp.Client(), c.proj.Name, tag, logger)
	}); err != nil {
		return errors.Wrap(err, "failed to install configuration")
	}

	// Apply extra resources.
	if len(c.extraResources) > 0 {
		logger.Debug("Applying extra resources")
		if err := sp.WrapWithSuccessSpinner("Applying extra resources", func() error {
			return project.ApplyResources(ctx, devCtp.Client(), c.extraResources)
		}); err != nil {
			return errors.Wrap(err, "failed to apply extra resources")
		}
	}

	// Update kubeconfig.
	ctpKubeconfig, err := devCtp.Kubeconfig().RawConfig()
	if err != nil {
		return errors.Wrap(err, "failed to get kubeconfig")
	}

	if err := writeKubeconfig(ctpKubeconfig); err != nil {
		return errors.Wrap(err, "failed to update kubeconfig")
	}

	fmt.Println(devCtp.Info())                                                                   //nolint:forbidigo // CLI output.
	fmt.Printf("Kubeconfig updated. Current context is %q.\n", ctpKubeconfig.CurrentContext)     //nolint:forbidigo // CLI output.
	fmt.Printf("Run `kubectl get configurations` to see the installed project configuration.\n") //nolint:forbidigo // CLI output.
	fmt.Printf("Run `kind delete cluster --name %s` to clean up.\n", c.ControlPlaneName)         //nolint:forbidigo // CLI output.

	return nil
}

func writeKubeconfig(rawConfig clientcmdapi.Config) error {
	// Merge the control plane's kubeconfig into the user's default kubeconfig
	// and set it as the current context.
	defaultPath := clientcmd.RecommendedHomeFile

	existing, err := clientcmd.LoadFromFile(defaultPath)
	if err != nil {
		// If the file doesn't exist, start fresh.
		existing = clientcmdapi.NewConfig()
	}

	maps.Copy(existing.Clusters, rawConfig.Clusters)
	maps.Copy(existing.AuthInfos, rawConfig.AuthInfos)
	maps.Copy(existing.Contexts, rawConfig.Contexts)
	existing.CurrentContext = rawConfig.CurrentContext

	return clientcmd.WriteToFile(*existing, defaultPath)
}
