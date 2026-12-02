/*
Copyright 2023 The Crossplane Authors.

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

package xpkg

import (
	"cmp"
	"context"
	"crypto/tls"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/google/go-containerregistry/pkg/name"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/empty"
	"github.com/google/go-containerregistry/pkg/v1/mutate"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/google/go-containerregistry/pkg/v1/tarball"
	"github.com/spf13/afero"
	"golang.org/x/sync/errgroup"

	"github.com/crossplane/crossplane-runtime/v2/pkg/errors"
	"github.com/crossplane/crossplane-runtime/v2/pkg/logging"
	"github.com/crossplane/crossplane-runtime/v2/pkg/xpkg"

	"github.com/crossplane/cli/v2/internal/terminal"
	clixpkg "github.com/crossplane/cli/v2/internal/xpkg"

	_ "embed"
)

//go:embed help/push.md
var helpPush string

const (
	errGetwd            = "failed to get working directory while searching for package"
	errFindPackageinWd  = "failed to find a package in current working directory"
	errAnnotateLayers   = "failed to propagate xpkg annotations from OCI image config file to image layers"
	errParseAnnotations = "failed to parse annotations"

	errFmtNewTag        = "failed to parse package tag %q"
	errFmtReadPackage   = "failed to read package file %s"
	errFmtPushPackage   = "failed to push package file %s"
	errFmtGetDigest     = "failed to get digest of package file %s"
	errFmtNewDigest     = "failed to parse digest %q for package file %s"
	errFmtGetMediaType  = "failed to get media type of package file %s"
	errFmtGetConfigFile = "failed to get OCI config file of package file %s"
	errFmtWriteIndex    = "failed to push an OCI image index of %d packages"
)

// pushCmd pushes a package.
type pushCmd struct {
	// Arguments.
	Package string `arg:"" help:"Where to push the package. Must be a fully qualified OCI tag, including the registry, repository, and tag." placeholder:"REGISTRY/REPOSITORY:TAG"`

	// Flags. Keep sorted alphabetically.
	OCIAnnotation         []string `help:"An OCI manifest annotation to add to the package in key=value format. Repeatable." name:"oci-annotation" placeholder:"KEY=VALUE" short:"a"`
	InsecureSkipTLSVerify bool     `help:"[INSECURE] Skip verifying TLS certificates."`
	PackageFiles          []string `help:"A comma-separated list of xpkg files to push."                                     placeholder:"PATH"    predictor:"xpkg_file"   short:"f" type:"existingfile"`

	// Internal state. These aren't part of the user-exposed CLI structure.
	fs afero.Fs

	// responseHeaderTimeout overrides the registry transport's response
	// header timeout when non-zero. Tests shorten it.
	responseHeaderTimeout time.Duration

	// keychain overrides authn.DefaultKeychain when non-nil. Tests set it so
	// they don't consult the host's docker config.
	keychain authn.Keychain
}

func (c *pushCmd) Help() string {
	return helpPush
}

// AfterApply sets the tag for the parent push command.
func (c *pushCmd) AfterApply() error {
	c.fs = afero.NewOsFs()
	return nil
}

// Run runs the push cmd.
func (c *pushCmd) Run(ctx context.Context, logger logging.Logger, sp terminal.SpinnerPrinter) error {
	anns, err := parseAnnotations(c.OCIAnnotation)
	if err != nil {
		return errors.Wrap(err, errParseAnnotations)
	}

	// If package is not defined, attempt to find single package in current
	// directory.
	if len(c.PackageFiles) == 0 {
		wd, err := os.Getwd()
		if err != nil {
			return errors.Wrap(err, errGetwd)
		}

		path, err := xpkg.FindXpkgInDir(c.fs, wd)
		if err != nil {
			return errors.Wrap(err, errFindPackageinWd)
		}

		c.PackageFiles = []string{path}
		logger.Debug("Found package in directory", "path", path)
	}

	// load images from all the provided package files
	images := make([]packageImage, 0, len(c.PackageFiles))
	if err := sp.WrapWithSuccessSpinner("Reading packages", func() error {
		for _, p := range c.PackageFiles {
			cleanPath := filepath.Clean(p)

			img, err := tarball.ImageFromPath(cleanPath, nil)
			if err != nil {
				return errors.Wrapf(err, errFmtReadPackage, cleanPath)
			}

			images = append(images, packageImage{Image: img, Path: cleanPath})
		}

		return nil
	}); err != nil {
		return err
	}

	t := clixpkg.NewRegistryTransport(cmp.Or(c.responseHeaderTimeout, clixpkg.RegistryResponseHeaderTimeout), clixpkg.RegistrySendPingTimeout)
	if c.InsecureSkipTLSVerify {
		t.TLSClientConfig = &tls.Config{
			InsecureSkipVerify: true, //nolint:gosec // we need to support insecure connections if requested
		}
	}

	options := []remote.Option{
		remote.WithAuthFromKeychain(cmp.Or[authn.Keychain](c.keychain, authn.DefaultKeychain)),
		remote.WithTransport(t),
	}

	return pushImages(ctx, logger, sp, images, c.Package, anns, options...)
}

// packageImage describes a package image that will be pushed.
type packageImage struct {
	// The OCI Image of the package to be pushed.
	Image v1.Image

	// optional path for the image (e.g. file path on disk) to help provide more
	// information about its source
	Path string
}

// pushSingle annotates, digests and pushes one package image by digest reference.
func pushSingle(ctx context.Context, adds *[]mutate.IndexAddendum, i int, pi packageImage, tag name.Tag, annotations map[string]string, logger logging.Logger, options ...remote.Option) error {
	img, err := xpkg.AnnotateLayers(pi.Image)
	if err != nil {
		return errors.Wrapf(err, errAnnotateLayers)
	}

	img = annotateImage(img, annotations)

	d, err := img.Digest()
	if err != nil {
		return errors.Wrapf(err, errFmtGetDigest, pi.Path)
	}

	n := fmt.Sprintf("%s@%s", tag.Repository.Name(), d.String())

	ref, err := name.NewDigest(n, name.StrictValidation)
	if err != nil {
		return errors.Wrapf(err, errFmtNewDigest, n, pi.Path)
	}

	mt, err := img.MediaType()
	if err != nil {
		return errors.Wrapf(err, errFmtGetMediaType, pi.Path)
	}

	conf, err := img.ConfigFile()
	if err != nil {
		return errors.Wrapf(err, errFmtGetConfigFile, pi.Path)
	}

	(*adds)[i] = mutate.IndexAddendum{
		Add:       img,
		MediaType: mt,
		Platform: &v1.Platform{
			Architecture: conf.Architecture,
			OS:           conf.OS,
			OSVersion:    conf.OSVersion,
		},
	}
	if err := remote.Write(ref, img, append(options, remote.WithContext(ctx))...); err != nil {
		return errors.Wrapf(err, errFmtPushPackage, pi.Path)
	}

	logger.Debug("Pushed package", "path", pi.Path, "ref", ref.String())

	return nil
}

// defaultPushTransport is the transport pushImages uses when called with no
// options (xpkg batch). It is shared so batch's per-service pushes and retries
// reuse one connection pool.
var defaultPushTransport http.RoundTripper = clixpkg.NewRegistryTransport(clixpkg.RegistryResponseHeaderTimeout, clixpkg.RegistrySendPingTimeout) //nolint:gochecknoglobals // One connection pool shared by every push, like http.DefaultTransport.

// defaultPushKeychain is the keychain pushImages uses when called with no
// options. Tests swap it so they don't consult the host's docker config.
var defaultPushKeychain authn.Keychain = authn.DefaultKeychain //nolint:gochecknoglobals // pushImages's no-option path (xpkg batch) reads it; tests swap it, like defaultPushTransport.

// pushImages pushes package images to the given URL using the provided options.
func pushImages(ctx context.Context, logger logging.Logger, sp terminal.SpinnerPrinter, images []packageImage, url string, annotations map[string]string, options ...remote.Option) error {
	if len(options) == 0 {
		options = []remote.Option{
			remote.WithAuthFromKeychain(defaultPushKeychain),
			remote.WithTransport(defaultPushTransport),
		}
	}

	tag, err := name.NewTag(url, name.StrictValidation)
	if err != nil {
		return errors.Wrapf(err, errFmtNewTag, url)
	}

	// If there's only one package file, handle the simple path.
	if len(images) == 1 {
		pi := images[0]

		img, err := xpkg.AnnotateLayers(pi.Image)
		if err != nil {
			return errors.Wrapf(err, errAnnotateLayers)
		}

		img = annotateImage(img, annotations)

		push := func() error {
			if err := remote.Write(tag, img, append(options, remote.WithContext(ctx))...); err != nil {
				return errors.Wrapf(err, errFmtPushPackage, pi.Path)
			}

			logger.Debug("Pushed package", "path", pi.Path, "ref", tag.String())

			return nil
		}

		if sp != nil {
			return sp.WrapWithSuccessSpinner("Pushing package", push)
		}
		return push()
	}

	// If there's more than one package file we'll write (push) them all by
	// their digest, and create an index with the specified tag. This pattern is
	// typically used to create a multi-platform image.
	adds := make([]mutate.IndexAddendum, len(images))

	g, gctx := errgroup.WithContext(ctx)
	for i, pi := range images {
		g.Go(func() error {
			return pushSingle(gctx, &adds, i, pi, tag, annotations, logger, options...)
		})
	}

	if sp != nil {
		if err := sp.WrapWithSuccessSpinner("Pushing packages", g.Wait); err != nil {
			return err
		}
	} else if err := g.Wait(); err != nil {
		return err
	}

	pushIndex := func() error {
		idx := annotateIndex(mutate.AppendManifests(empty.Index, adds...), annotations)
		if err := remote.WriteIndex(tag, idx, append(options, remote.WithContext(ctx))...); err != nil {
			return errors.Wrapf(err, errFmtWriteIndex, len(adds))
		}

		logger.Debug("Wrote OCI index", "ref", tag.String(), "manifests", len(adds))

		return nil
	}

	if sp != nil {
		return sp.WrapWithSuccessSpinner("Pushing package index", pushIndex)
	}
	return pushIndex()
}
