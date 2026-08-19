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

package functions

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"path"
	"path/filepath"
	"strings"

	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/google/go-containerregistry/pkg/name"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/mutate"
	"github.com/google/go-containerregistry/pkg/v1/tarball"
	"github.com/spf13/afero"
	"golang.org/x/sync/errgroup"

	"github.com/crossplane/crossplane-runtime/v2/pkg/errors"
	"github.com/crossplane/crossplane-runtime/v2/pkg/xpkg"

	pkgv1beta1 "github.com/crossplane/crossplane/apis/v2/pkg/v1beta1"

	"github.com/crossplane/cli/v2/internal/docker"
	"github.com/crossplane/cli/v2/internal/filesystem"
	clixpkg "github.com/crossplane/cli/v2/internal/xpkg"
	"github.com/crossplane/cli/v2/pkg/images"
)

const (
	// pythonVersion is the Python version we use. Both the build image and the
	// runtime image must have this version of Python installed.
	pythonVersion = "3.13"

	// pythonBuildScript is the shell pipeline that runs in the build
	// container. The default build image has the python toolchain baked in, so
	// the build starts right away. An overridden build image without them
	// (e.g. plain debian) installs them first.
	//
	// The build is reproducible so that rebuilding an unchanged function
	// yields the identical layer: SOURCE_DATE_EPOCH (1980-01-01, the oldest
	// time a zip can represent) pins the timestamps hatchling stamps into the
	// wheel and so the installed files, and the bytecode is compiled with
	// hash-based invalidation, whose .pyc content doesn't embed source
	// mtimes the way the default timestamp mode does.
	pythonBuildScript = `set -euo pipefail
export DEBIAN_FRONTEND=noninteractive
export SOURCE_DATE_EPOCH=315532800
if ! python3 -m venv -h >/dev/null 2>&1; then
  apt-get update
  apt-get install -y --no-install-recommends python3 python3-venv
fi
if [ ! -x /build/bin/hatch ]; then
  python3 -m venv /build
  /build/bin/pip install --quiet hatch
fi
/build/bin/hatch build -t wheel /whl
for arch in $ARCHS ; do
  python3 -m venv /fn_$arch
  /fn_$arch/bin/pip install \
    --platform=manylinux2014_$arch \
    --platform=manylinux_2_28_$arch \
    --platform=manylinux_2_34_$arch \
    --platform=manylinux_2_39_$arch \
    --platform=manylinux_1_2_$arch \
    --only-binary=:all: \
    --no-compile \
    --target=/fn_$arch/lib/python$PY_VERSION/site-packages \
    /whl/*.whl
  /fn_$arch/bin/python -m compileall -q --invalidation-mode checked-hash \
    /fn_$arch/lib/python$PY_VERSION/site-packages
done
`

	// pythonPipCacheVolume is a Docker volume holding pip's HTTP cache. It's
	// mounted into every python build container so that wheel downloads are
	// shared across builds, functions, and projects rather than re-fetched
	// each time. pip manages the contents; `docker volume rm` clears it.
	pythonPipCacheVolume = "crossplane-python-pip-cache"

	// pythonPipCacheDir is pip's default cache location for root, which is
	// the user the build container runs as.
	pythonPipCacheDir = "/root/.cache/pip"
)

// pythonBuilder builds Python composition functions.
//
// A Python embedded function is a full crossplane-function-sdk-python project
// (pyproject.toml + function/). We build it the same way function-template-
// python's Dockerfile does: in a throwaway debian build container we run
// `hatch build` to produce a wheel, install it into a fresh venv, then copy
// that venv onto a distroless python base.
type pythonBuilder struct {
	buildImage   string
	runtimeImage string
	transport    http.RoundTripper
	keychain     authn.Keychain
	configStore  xpkg.ConfigStore

	// pipCacheVolume is the Docker volume mounted as pip's cache in the
	// build container.
	pipCacheVolume string
}

func (b *pythonBuilder) Name() string {
	return "python"
}

func (b *pythonBuilder) match(fromFS afero.Fs) (bool, error) {
	hasPyproject, err := afero.Exists(fromFS, "pyproject.toml")
	if err != nil {
		return false, err
	}
	hasFnDir, err := afero.DirExists(fromFS, "function")
	if err != nil {
		return false, err
	}
	return hasPyproject && hasFnDir, nil
}

func (b *pythonBuilder) Build(ctx context.Context, c BuildContext) ([]v1.Image, error) {
	if err := docker.Check(ctx); err != nil {
		return nil, errors.Wrap(err, "python builds require a Docker-compatible container runtime")
	}

	venvTars, err := b.buildVenv(ctx, c)
	if err != nil {
		return nil, err
	}

	runtimeImage := b.runtimeImage
	_, rewritten, err := b.configStore.RewritePath(ctx, b.runtimeImage)
	if err != nil {
		return nil, errors.Wrap(err, "failed to rewrite runtime image")
	}
	if rewritten != "" {
		runtimeImage = rewritten
	}

	runtimeRef, err := name.ParseReference(runtimeImage)
	if err != nil {
		return nil, errors.Wrap(err, "failed to parse python runtime base image")
	}

	images := make([]v1.Image, len(c.Architectures))
	eg, _ := errgroup.WithContext(ctx)
	for i, arch := range c.Architectures {
		eg.Go(func() error {
			baseImg, err := baseImageForArch(ctx, runtimeRef, arch, b.transport, b.keychain, c.BaseImageCacheDir)
			if err != nil {
				return errors.Wrap(err, "failed to fetch python runtime base image")
			}

			venvLayer, err := tarball.LayerFromOpener(func() (io.ReadCloser, error) {
				return io.NopCloser(bytes.NewReader(venvTars[arch])), nil
			})
			if err != nil {
				return errors.Wrap(err, "failed to create venv layer")
			}

			img, err := mutate.AppendLayers(baseImg, venvLayer)
			if err != nil {
				return errors.Wrap(err, "failed to append venv layer")
			}

			img, err = configurePythonImage(img, arch)
			if err != nil {
				return errors.Wrap(err, "failed to configure python image")
			}

			images[i] = img
			return nil
		})
	}

	return images, eg.Wait()
}

// buildVenv runs the build container against the function source and returns
// tars of /fn_<arch> for each architecture, suitable for use as an image layer.
//
// The function source is staged at /<FunctionPath> and, if a python schemas
// tree exists, /<SchemasPath>/python/ — preserving the project's relative
// layout so that pip resolves the schemas path-dep from pyproject.toml.
func (b *pythonBuilder) buildVenv(ctx context.Context, c BuildContext) (map[string][]byte, error) {
	fnFS := c.FunctionFS()
	// Exclude any venv the user might have created in the function directory
	// for local development, since (a) we don't need it, and (b) it will
	// contain symlinks, which we can't tar up.
	fnTar, err := filesystem.FSToTar(fnFS, c.FunctionPath, filesystem.WithExcludePrefix(".venv"))
	if err != nil {
		return nil, errors.Wrap(err, "failed to tar function source")
	}

	pySchemasRel := path.Join(c.SchemasPath, "python")
	pySchemasFS := afero.NewBasePathFs(c.ProjectFS, pySchemasRel)
	hasPySchemas, err := afero.DirExists(pySchemasFS, ".")
	if err != nil {
		return nil, errors.Wrapf(err, "cannot check for python schemas at %q", pySchemasRel)
	}
	var schemasTar []byte
	if hasPySchemas {
		schemasTar, err = filesystem.FSToTar(pySchemasFS, pySchemasRel)
		if err != nil {
			return nil, errors.Wrap(err, "failed to tar python schemas")
		}
	}

	buildImage := b.buildImage
	_, rewritten, err := b.configStore.RewritePath(ctx, b.buildImage)
	if err != nil {
		return nil, errors.Wrap(err, "failed to rewrite build image")
	}
	if rewritten != "" {
		buildImage = rewritten
	}

	pyArchitectures := make([]string, len(c.Architectures))
	for i, a := range c.Architectures {
		pyArchitectures[i], err = pythonArchitecture(a)
		if err != nil {
			return nil, err
		}
	}

	opts := []docker.StartContainerOption{
		docker.StartWithCopyFiles(fnTar, "/"),
		docker.StartWithEnv(
			"ARCHS="+strings.Join(pyArchitectures, " "),
			"PY_VERSION="+pythonVersion,
		),
		docker.StartWithCommand([]string{"sh", "-c", pythonBuildScript}),
		docker.StartWithWorkingDirectory("/" + filepath.ToSlash(c.FunctionPath)),
		docker.StartWithVolumeMount(b.pipCacheVolume, pythonPipCacheDir),
	}
	if schemasTar != nil {
		opts = append(opts, docker.StartWithCopyFiles(schemasTar, "/"))
	}

	cid, err := docker.StartContainer(ctx, "", buildImage, opts...)
	if err != nil {
		return nil, errors.Wrap(err, "failed to start python build container")
	}
	defer func() {
		_ = docker.StopContainerByID(ctx, cid)
	}()

	if err := docker.WaitForContainerByID(ctx, cid); err != nil {
		return nil, errors.Wrap(err, "python build container failed")
	}

	ret := make(map[string][]byte)
	for _, arch := range c.Architectures {
		pyArch, _ := pythonArchitecture(arch) // Ignore the error since we already did this once.
		raw, err := docker.TarFromContainer(ctx, cid, fmt.Sprintf("/fn_%s", pyArch))
		if err != nil {
			return nil, errors.Wrapf(err, "failed to retrieve built function for architecture %s", arch)
		}
		// The container tar carries the build's wall-clock times; normalized,
		// the layer digest depends only on the venv's contents.
		ret[arch], err = filesystem.NormalizeTar(raw)
		if err != nil {
			return nil, errors.Wrapf(err, "failed to normalize built function for architecture %s", arch)
		}
	}

	return ret, nil
}

func pythonArchitecture(a string) (string, error) {
	switch a {
	case "amd64":
		return "x86_64", nil
	case "arm64":
		return "aarch64", nil
	default:
		return "", errors.Errorf("unable to determine python architecture for architecture %s", a)
	}
}

// configurePythonImage sets the runtime configuration on the final image to
// match function-template-python: nonroot user, the function entrypoint, and
// the gRPC port.
func configurePythonImage(img v1.Image, arch string) (v1.Image, error) {
	cfgFile, err := img.ConfigFile()
	if err != nil {
		return nil, errors.Wrap(err, "failed to get config file")
	}
	cfg := cfgFile.Config

	pyArch, err := pythonArchitecture(arch)
	if err != nil {
		return nil, err
	}
	cfg.Entrypoint = []string{fmt.Sprintf("/fn_%s/lib/python%s/site-packages/bin/function", pyArch, pythonVersion)}
	cfg.Cmd = nil
	cfg.WorkingDir = "/"
	cfg.User = "nonroot:nonroot"
	if cfg.ExposedPorts == nil {
		cfg.ExposedPorts = map[string]struct{}{}
	}
	cfg.ExposedPorts["9443/tcp"] = struct{}{}

	return mutate.Config(img, cfg)
}

func newPythonBuilder(imageConfigs []pkgv1beta1.ImageConfig) *pythonBuilder {
	return &pythonBuilder{
		buildImage:   images.Image(images.Python, images.ImageBuild),
		runtimeImage: images.Image(images.Python, images.ImageRuntime),
		transport:    registryTransport,
		keychain:     authn.DefaultKeychain,
		configStore:  clixpkg.NewStaticImageConfigStore(imageConfigs),

		pipCacheVolume: pythonPipCacheVolume,
	}
}
