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
	"slices"

	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/google/go-containerregistry/pkg/name"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/cache"
	"github.com/google/go-containerregistry/pkg/v1/empty"
	"github.com/google/go-containerregistry/pkg/v1/mutate"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/google/go-containerregistry/pkg/v1/tarball"
	"github.com/spf13/afero"
	"golang.org/x/sync/errgroup"

	"github.com/crossplane/crossplane-runtime/v2/pkg/errors"
	"github.com/crossplane/crossplane-runtime/v2/pkg/xpkg"

	"github.com/crossplane/crossplane/apis/v2/pkg/v1beta1"

	"github.com/crossplane/cli/v2/internal/filesystem"
	clixpkg "github.com/crossplane/cli/v2/internal/xpkg"
	"github.com/crossplane/cli/v2/pkg/images"
)

const (
	crossplaneFunctionRunnerUID = 2000
	crossplaneFunctionRunnerGID = 2000
)

// kclBuilder builds functions written in KCL by injecting their code into a
// function-kcl base image.
type kclBuilder struct {
	baseImage   string
	transport   http.RoundTripper
	keychain    authn.Keychain
	configStore xpkg.ConfigStore
}

func (b *kclBuilder) Name() string {
	return "kcl"
}

func (b *kclBuilder) match(fromFS afero.Fs) (bool, error) {
	return afero.Exists(fromFS, "kcl.mod")
}

func (b *kclBuilder) Build(ctx context.Context, c BuildContext) ([]v1.Image, error) {
	baseImage := b.baseImage
	_, rewritten, err := b.configStore.RewritePath(ctx, b.baseImage)
	if err != nil {
		return nil, errors.Wrap(err, "failed to rewrite KCL base image")
	}
	if rewritten != "" {
		baseImage = rewritten
	}

	baseRef, err := name.ParseReference(baseImage, name.StrictValidation)
	if err != nil {
		return nil, errors.Wrap(err, "failed to parse KCL base image tag")
	}

	fnFS := c.FunctionFS()

	images := make([]v1.Image, len(c.Architectures))
	eg, _ := errgroup.WithContext(ctx)
	for i, arch := range c.Architectures {
		eg.Go(func() error {
			baseImg, err := baseImageForArch(ctx, baseRef, arch, b.transport, b.keychain, c.BaseImageCacheDir)
			if err != nil {
				return errors.Wrap(err, "failed to fetch KCL base image")
			}

			src, err := filesystem.FSToTar(fnFS, "/src",
				filesystem.WithSymlinkBasePath(c.OSBasePath),
				filesystem.WithUIDOverride(crossplaneFunctionRunnerUID),
				filesystem.WithGIDOverride(crossplaneFunctionRunnerGID),
			)
			if err != nil {
				return errors.Wrap(err, "failed to tar layer contents")
			}

			codeLayer, err := tarball.LayerFromOpener(func() (io.ReadCloser, error) {
				return io.NopCloser(bytes.NewReader(src)), nil
			})
			if err != nil {
				return errors.Wrap(err, "failed to create code layer")
			}

			img, err := mutate.AppendLayers(baseImg, codeLayer)
			if err != nil {
				return errors.Wrap(err, "failed to add code to image")
			}

			img, err = setImageEnvvars(img, map[string]string{
				"FUNCTION_KCL_DEFAULT_SOURCE": "/src",
				"KCL_PKG_PATH":                "/src",
			})
			if err != nil {
				return errors.Wrap(err, "failed to configure KCL source path")
			}

			images[i] = img
			return nil
		})
	}

	return images, eg.Wait()
}

// baseImageForArch pulls the image with the given ref, and returns a version of
// it suitable for use as a function base image. Package and examples layers
// will be removed if present.
// baseImageForArch fetches the runtime base image for one architecture and
// strips the layers that belong to the package rather than the runtime.
//
// The layers it returns are lazy: their bytes are not read until the built
// image is written out. Left unwrapped that means re-fetching the whole base
// image from the registry on every build, which for a two-architecture
// distroless base is over a hundred megabytes spread across dozens of small
// requests. cacheDir, when set, backs those layers with a content-addressed
// on-disk cache so a repeat build reads them locally instead.
func baseImageForArch(ctx context.Context, ref name.Reference, arch string, transport http.RoundTripper, keychain authn.Keychain, cacheDir string) (v1.Image, error) {
	ctx, detach := fetchContext(ctx)
	defer detach()

	img, err := remote.Image(ref, remote.WithPlatform(v1.Platform{
		OS:           "linux",
		Architecture: arch,
	}), remote.WithContext(ctx), remote.WithTransport(transport), remote.WithAuthFromKeychain(keychain))
	if err = fetchError(ctx, err); err != nil {
		return nil, errors.Wrap(err, "failed to pull image")
	}

	if cacheDir != "" {
		// Layers are addressed by digest, so a cache hit cannot be stale.
		// tolerantCache keeps a cache that cannot be read or written from
		// failing the build; see its doc comment for the one case it cannot
		// recover from.
		img = cache.Image(img, tolerantCache{newAtomicCache(cacheDir)})
	}

	// The config blob is fetched here, still under ctx.
	cfg, err := img.ConfigFile()
	if err = fetchError(ctx, err); err != nil {
		return nil, errors.Wrap(err, "failed to get config from image")
	}
	if cfg.Architecture != arch {
		return nil, errors.Errorf("image not available for architecture %q", arch)
	}

	mfst, err := img.Manifest()
	if err != nil {
		return nil, errors.Wrap(err, "failed to get manifest from image")
	}
	baseImage := empty.Image
	cfg.RootFS = v1.RootFS{}
	cfg.History = nil
	baseImage, err = mutate.ConfigFile(baseImage, cfg)
	if err != nil {
		return nil, errors.Wrap(err, "failed to add configuration to base image")
	}
	for _, desc := range mfst.Layers {
		if isNonBaseLayer(desc) {
			continue
		}
		l, err := img.LayerByDigest(desc.Digest)
		if err != nil {
			return nil, errors.Wrap(err, "failed to get layer from image")
		}
		baseImage, err = mutate.AppendLayers(baseImage, l)
		if err != nil {
			return nil, errors.Wrap(err, "failed to add layer to base image")
		}
	}

	return baseImage, nil
}

func isNonBaseLayer(desc v1.Descriptor) bool {
	nonBaseLayerAnns := []string{
		xpkg.PackageAnnotation,
		xpkg.ExamplesAnnotation,
	}

	ann := desc.Annotations[xpkg.AnnotationKey]
	return slices.Contains(nonBaseLayerAnns, ann)
}

func setImageEnvvars(image v1.Image, envVars map[string]string) (v1.Image, error) {
	cfgFile, err := image.ConfigFile()
	if err != nil {
		return nil, errors.Wrap(err, "failed to get config file")
	}
	cfg := cfgFile.Config

	for k, v := range envVars {
		cfg.Env = append(cfg.Env, fmt.Sprintf("%s=%s", k, v))
	}

	image, err = mutate.Config(image, cfg)
	if err != nil {
		return nil, errors.Wrap(err, "failed to set config")
	}

	return image, nil
}

func newKCLBuilder(imageConfigs []v1beta1.ImageConfig) *kclBuilder {
	return &kclBuilder{
		baseImage:   images.Image(images.KCL, images.ImageBase),
		transport:   registryTransport,
		keychain:    authn.DefaultKeychain,
		configStore: clixpkg.NewStaticImageConfigStore(imageConfigs),
	}
}
