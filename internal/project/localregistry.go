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
	"context"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"

	"github.com/google/go-containerregistry/pkg/name"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/daemon"
	"github.com/google/go-containerregistry/pkg/v1/layout"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/mount"
	"github.com/spf13/afero"

	"github.com/crossplane/crossplane-runtime/v2/pkg/errors"
	"github.com/crossplane/crossplane-runtime/v2/pkg/logging"
	runtimexpkg "github.com/crossplane/crossplane-runtime/v2/pkg/xpkg"

	pkgv1beta1 "github.com/crossplane/crossplane/apis/v2/pkg/v1beta1"

	"github.com/crossplane/cli/v2/internal/docker"
	clixpkg "github.com/crossplane/cli/v2/internal/xpkg"
)

// LocalRegistryDataDir is the path at which a `crossplane project run` dev
// control plane's local registry container mounts its image storage.
const LocalRegistryDataDir = "/registry-data"

// refNameAnnotation is the OCI annotation Sideload stores the built tag
// under, so a reader can reconstruct a tag for a digest-pinned package.
const refNameAnnotation = "org.opencontainers.image.ref.name"

// LocalRegistryMaterializer loads function packages a `crossplane project
// run` dev control plane sideloaded into its local registry into the local
// Docker daemon, so a simulation can run them without pulling. The embedded
// functions of a project exist only there: the cluster resolves them through
// an ImageConfig that rewrites their package to the registry container, which
// only the cluster's nodes can reach.
//
// Materialize follows the same rewrite: a package an ImageConfig rewrites to
// a registry whose hostname is a container on the local Docker daemon is read
// from that container's storage, the OCI layout Sideload wrote, and loaded
// into the daemon under a tag. A digest-pinned package cannot be satisfied by
// loading the image, the daemon only records repo digests for real pulls, so
// the returned tag replaces the package instead.
type LocalRegistryMaterializer struct {
	store runtimexpkg.ConfigStore
	log   logging.Logger

	mu    sync.Mutex
	cache map[string]string

	// Test seams; the defaults talk to Docker.
	findContainer func(ctx context.Context, name string) (*container.Summary, bool, error)
	copyFrom      func(ctx context.Context, cid, basePath string, fs afero.Fs) error
	hasImage      func(ctx context.Context, ref string) (bool, error)
	writeDaemon   func(ctx context.Context, tag name.Tag, img v1.Image) error
	daemonArch    func(ctx context.Context) string
}

// A LocalRegistryOption configures a LocalRegistryMaterializer.
type LocalRegistryOption func(*LocalRegistryMaterializer)

// NewLocalRegistryMaterializer returns a materializer resolving packages
// through ics, the cluster's ImageConfigs.
func NewLocalRegistryMaterializer(ics []pkgv1beta1.ImageConfig, log logging.Logger, opts ...LocalRegistryOption) *LocalRegistryMaterializer {
	m := &LocalRegistryMaterializer{
		store: clixpkg.NewStaticImageConfigStore(ics),
		log:   log,
		cache: map[string]string{},
		findContainer: func(ctx context.Context, name string) (*container.Summary, bool, error) {
			return docker.GetContainerByName(ctx, name, true)
		},
		copyFrom: docker.CopyFromContainer,
		hasImage: docker.HasImage,
		writeDaemon: func(ctx context.Context, tag name.Tag, img v1.Image) error {
			_, err := daemon.Write(tag, img, daemon.WithContext(ctx))
			return err
		},
		daemonArch: getDockerDaemonArchitecture,
	}
	for _, o := range opts {
		o(m)
	}
	return m
}

// Materialize returns a replacement reference, present in the local Docker
// daemon, for a package only a dev control plane's local registry has, or ""
// for any package it does not recognize as one: the normal pull path applies.
// A package it recognizes but cannot load is an error, since running it would
// fail anyway, with less to go on.
func (m *LocalRegistryMaterializer) Materialize(ctx context.Context, pkg string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if ref, ok := m.cache[pkg]; ok {
		return ref, nil
	}

	ref, err := m.materialize(ctx, pkg)
	if err != nil {
		return "", err
	}

	m.cache[pkg] = ref
	return ref, nil
}

func (m *LocalRegistryMaterializer) materialize(ctx context.Context, pkg string) (string, error) {
	// Rewrite the package as the cluster's package manager would.
	ic, rewritten, err := m.store.RewritePath(ctx, pkg)
	if err != nil {
		return "", errors.Wrapf(err, "cannot rewrite package %q with the cluster's ImageConfigs", pkg)
	}
	if rewritten == "" {
		return "", nil
	}

	target, err := name.ParseReference(rewritten, name.StrictValidation)
	if err != nil {
		return "", errors.Wrapf(err, "cannot parse package %q rewritten by ImageConfig %q", rewritten, ic)
	}

	// A rewrite to a registry whose hostname is a container on the local
	// Docker daemon is a `project run` local registry; anything else is a
	// mirror the normal pull path handles.
	host, _, _ := strings.Cut(target.Context().RegistryStr(), ":")

	reg, found, err := m.findContainer(ctx, host)
	if err != nil {
		return "", errors.Wrapf(err, "cannot look up Docker container %q for the registry ImageConfig %q rewrites to", host, ic)
	}
	if !found {
		m.log.Debug("Package rewritten to a registry that is not a local container, leaving it to the normal pull path",
			"package", pkg, "imageConfig", ic, "registry", target.Context().RegistryStr())
		return "", nil
	}

	layoutDir, cleanup, err := m.layoutDir(ctx, reg, target.Context().RepositoryStr())
	if err != nil {
		return "", errors.Wrapf(err, "cannot read the local registry storage of container %q", host)
	}
	defer cleanup()

	img, tagStr, err := m.resolve(ctx, layoutDir, target)
	if err != nil {
		return "", errors.Wrapf(err, "cannot resolve package %q, rewritten from %q by ImageConfig %q, in the local registry storage of container %q", rewritten, pkg, ic, host)
	}

	// Tag the image back under the package's own repository: the daemon
	// cannot satisfy the original digest, only a real pull records repo
	// digests, so the tag is what replaces the package.
	orig, err := name.ParseReference(pkg, name.StrictValidation)
	if err != nil {
		return "", errors.Wrapf(err, "cannot parse package %q", pkg)
	}

	if tagStr == "" {
		d, err := img.Digest()
		if err != nil {
			return "", errors.Wrapf(err, "cannot get the digest of the local registry image for package %q", pkg)
		}
		tagStr = "sideload-" + d.Hex[:12]
	}

	tag := orig.Context().Tag(tagStr)

	if ok, err := m.hasImage(ctx, tag.Name()); err == nil && ok {
		// Already loaded, e.g. by a previous run: the tag embeds the build
		// timestamp or the image digest, so same tag means same image.
		m.log.Debug("Local registry image already in the Docker daemon", "package", pkg, "image", tag.Name())
		return tag.Name(), nil
	}

	m.log.Debug("Loading local registry image into the Docker daemon", "package", pkg, "image", tag.Name())

	if err := m.writeDaemon(ctx, tag, img); err != nil {
		return "", errors.Wrapf(err, "cannot load the local registry image for package %q into the Docker daemon", pkg)
	}

	return tag.Name(), nil
}

// layoutDir returns the directory holding the OCI layout for repo in the
// registry container's storage, and a cleanup for any temporary copy. A
// bind-mounted storage is read in place; any other storage, e.g. a volume,
// is copied out of the container first.
func (m *LocalRegistryMaterializer) layoutDir(ctx context.Context, reg *container.Summary, repo string) (string, func(), error) {
	nop := func() {}

	var data *container.MountPoint
	for i, mp := range reg.Mounts {
		if mp.Destination == LocalRegistryDataDir {
			data = &reg.Mounts[i]
			break
		}
	}
	if data == nil {
		return "", nop, errors.Errorf("container has no mount at %s", LocalRegistryDataDir)
	}

	// A bind mount's layout can be read in place, but only when the mount
	// source is a path on this host: a VM-based Docker, e.g. Docker Desktop,
	// reports the VM's view of the path (/host_mnt/...). When the layout
	// isn't where the source says, copy it out of the container instead,
	// which works regardless of where the daemon runs.
	if data.Type == mount.TypeBind {
		dir := filepath.Join(data.Source, filepath.FromSlash(repo))
		if _, err := os.Stat(filepath.Join(dir, "index.json")); err == nil {
			return dir, nop, nil
		}
	}

	tmp, err := os.MkdirTemp("", "crossplane-local-registry-")
	if err != nil {
		return "", nop, err
	}
	cleanup := func() { _ = os.RemoveAll(tmp) }

	if err := m.copyFrom(ctx, reg.ID, path.Join(LocalRegistryDataDir, repo), afero.NewBasePathFs(afero.NewOsFs(), tmp)); err != nil {
		cleanup()
		return "", nop, errors.Wrapf(err, "cannot copy %s out of the container", path.Join(LocalRegistryDataDir, repo))
	}

	return tmp, cleanup, nil
}

// resolve returns the image target points at within the OCI layout at dir,
// picking the Docker daemon's architecture from a multi-arch index, and the
// tag the layout annotates it with, if any.
func (m *LocalRegistryMaterializer) resolve(ctx context.Context, dir string, target name.Reference) (v1.Image, string, error) {
	lp, err := layout.FromPath(dir)
	if err != nil {
		return nil, "", errors.Wrapf(err, "cannot read OCI layout at %q", dir)
	}

	top, err := lp.ImageIndex()
	if err != nil {
		return nil, "", errors.Wrap(err, "cannot read the OCI layout's index")
	}

	topMf, err := top.IndexManifest()
	if err != nil {
		return nil, "", errors.Wrap(err, "cannot read the OCI layout's index manifest")
	}

	var desc *v1.Descriptor
	for i, d := range topMf.Manifests {
		switch ref := target.(type) {
		case name.Digest:
			if d.Digest.String() == ref.DigestStr() {
				desc = &topMf.Manifests[i]
			}
		case name.Tag:
			if d.Annotations[refNameAnnotation] == ref.TagStr() {
				desc = &topMf.Manifests[i]
			}
		}
		if desc != nil {
			break
		}
	}
	if desc == nil {
		return nil, "", errors.Errorf("%s is not in the layout; was the control plane's project re-run since the Function was installed?", target.Identifier())
	}

	tagStr := desc.Annotations[refNameAnnotation]

	if !desc.MediaType.IsIndex() {
		img, err := top.Image(desc.Digest)
		return img, tagStr, errors.Wrapf(err, "cannot read image %s from the layout", desc.Digest)
	}

	// A sideloaded function is an index of one image per architecture; run
	// the daemon's.
	idx, err := top.ImageIndex(desc.Digest)
	if err != nil {
		return nil, "", errors.Wrapf(err, "cannot read index %s from the layout", desc.Digest)
	}

	mf, err := idx.IndexManifest()
	if err != nil {
		return nil, "", errors.Wrapf(err, "cannot read the manifest of index %s", desc.Digest)
	}

	arch := m.daemonArch(ctx)

	archs := make([]string, 0, len(mf.Manifests))
	for _, d := range mf.Manifests {
		if d.Platform == nil {
			continue
		}
		if d.Platform.Architecture == arch {
			img, err := idx.Image(d.Digest)
			return img, tagStr, errors.Wrapf(err, "cannot read image %s from the layout", d.Digest)
		}
		archs = append(archs, d.Platform.Architecture)
	}

	return nil, "", errors.Errorf("no image for the Docker daemon's architecture %q; the layout has %v", arch, archs)
}
