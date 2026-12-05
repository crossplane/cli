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
	"path/filepath"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-containerregistry/pkg/name"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/empty"
	"github.com/google/go-containerregistry/pkg/v1/layout"
	"github.com/google/go-containerregistry/pkg/v1/mutate"
	"github.com/google/go-containerregistry/pkg/v1/random"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/mount"
	"github.com/spf13/afero"

	"github.com/crossplane/crossplane-runtime/v2/pkg/logging"

	pkgv1beta1 "github.com/crossplane/crossplane/apis/v2/pkg/v1beta1"
)

// sideloadLayout writes a multi-arch function image into dir the way the dev
// control plane's Sideload does, and returns the index digest a Function
// package would pin and the amd64 image's digest.
func sideloadLayout(t *testing.T, dir, tag string) (v1.Hash, v1.Hash) {
	t.Helper()

	amd := archImage(t, "amd64")
	arm := archImage(t, "arm64")

	idx, _, err := BuildIndex(amd, arm)
	if err != nil {
		t.Fatalf("BuildIndex(...): %v", err)
	}

	lp, err := layout.Write(dir, empty.Index)
	if err != nil {
		t.Fatalf("layout.Write(...): %v", err)
	}
	if err := lp.AppendIndex(idx, layout.WithAnnotations(map[string]string{
		refNameAnnotation: tag,
	})); err != nil {
		t.Fatalf("AppendIndex(...): %v", err)
	}

	idxDigest, err := idx.Digest()
	if err != nil {
		t.Fatalf("idx.Digest(): %v", err)
	}

	// BuildIndex annotates the images, so get the appended one's digest back
	// from the index rather than from the input image.
	mf, err := idx.IndexManifest()
	if err != nil {
		t.Fatalf("idx.IndexManifest(): %v", err)
	}
	var amdDigest v1.Hash
	for _, d := range mf.Manifests {
		if d.Platform != nil && d.Platform.Architecture == "amd64" {
			amdDigest = d.Digest
		}
	}

	return idxDigest, amdDigest
}

func archImage(t *testing.T, arch string) v1.Image {
	t.Helper()

	img, err := random.Image(256, 1)
	if err != nil {
		t.Fatalf("random.Image(...): %v", err)
	}
	img, err = mutate.ConfigFile(img, &v1.ConfigFile{Architecture: arch, OS: "linux"})
	if err != nil {
		t.Fatalf("mutate.ConfigFile(...): %v", err)
	}
	return img
}

func localRegistryIC(prefix, rewrite string) pkgv1beta1.ImageConfig {
	return pkgv1beta1.ImageConfig{
		Name: "local-registry",
		Spec: pkgv1beta1.ImageConfigSpec{
			MatchImages:  []pkgv1beta1.ImageMatch{{Type: pkgv1beta1.Prefix, Prefix: prefix}},
			RewriteImage: &pkgv1beta1.ImageRewrite{Prefix: rewrite},
		},
	}
}

func TestLocalRegistryMaterializerMaterialize(t *testing.T) {
	const (
		prefix  = "xpkg.example.org/acme/net"
		rewrite = "test-registry:5000/acme/net"
		tagStr  = "v0.0.0-1700000000"
	)

	// The layout a `project run` sideloaded for the embedded function.
	root := t.TempDir()
	idxDigest, amdDigest := sideloadLayout(t, filepath.Join(root, "acme", "net_compose"), tagStr)
	pkg := "xpkg.example.org/acme/net_compose@" + idxDigest.String()

	bindMounts := []container.MountPoint{{Type: mount.TypeBind, Source: root, Destination: LocalRegistryDataDir}}

	type testHooks struct {
		containerFound bool
		mounts         []container.MountPoint
		hasImage       bool
	}

	type want struct {
		ref     string
		written string // digest of the image written to the daemon, "" for none
		err     bool
	}

	cases := map[string]struct {
		reason string
		ics    []pkgv1beta1.ImageConfig
		pkg    string
		hooks  testHooks
		want   want
	}{
		"MaterializesDigestPinnedPackage": {
			reason: "A digest-pinned package an ImageConfig rewrites to a local registry container should load the daemon-arch image under the sideloaded tag.",
			ics:    []pkgv1beta1.ImageConfig{localRegistryIC(prefix, rewrite)},
			pkg:    pkg,
			hooks:  testHooks{containerFound: true, mounts: bindMounts},
			want:   want{ref: "xpkg.example.org/acme/net_compose:" + tagStr, written: amdDigest.String()},
		},
		"NoMatchingImageConfig": {
			reason: "A package no ImageConfig rewrites keeps its normal pull path.",
			ics:    []pkgv1beta1.ImageConfig{localRegistryIC("xpkg.example.org/other", "test-registry:5000/other")},
			pkg:    pkg,
			hooks:  testHooks{containerFound: true, mounts: bindMounts},
			want:   want{ref: ""},
		},
		"RegistryIsNotALocalContainer": {
			reason: "A rewrite to a registry that is no container on the local daemon is a mirror, which keeps the normal pull path.",
			ics:    []pkgv1beta1.ImageConfig{localRegistryIC(prefix, rewrite)},
			pkg:    pkg,
			hooks:  testHooks{containerFound: false},
			want:   want{ref: ""},
		},
		"AlreadyInDaemon": {
			reason: "An image the daemon already has under the tag is not loaded again.",
			ics:    []pkgv1beta1.ImageConfig{localRegistryIC(prefix, rewrite)},
			pkg:    pkg,
			hooks:  testHooks{containerFound: true, mounts: bindMounts, hasImage: true},
			want:   want{ref: "xpkg.example.org/acme/net_compose:" + tagStr},
		},
		"NotInLayout": {
			reason: "A recognized package whose digest the layout does not have is an error, not a silent fall-through to a pull that cannot work.",
			ics:    []pkgv1beta1.ImageConfig{localRegistryIC(prefix, rewrite)},
			pkg:    "xpkg.example.org/acme/net_compose@sha256:1111111111111111111111111111111111111111111111111111111111111111",
			hooks:  testHooks{containerFound: true, mounts: bindMounts},
			want:   want{err: true},
		},
		"NoRegistryDataMount": {
			reason: "A registry container without the storage mount is an error carrying what is wrong.",
			ics:    []pkgv1beta1.ImageConfig{localRegistryIC(prefix, rewrite)},
			pkg:    pkg,
			hooks:  testHooks{containerFound: true},
			want:   want{err: true},
		},
	}

	for tname, tc := range cases {
		t.Run(tname, func(t *testing.T) {
			var written string

			m := NewLocalRegistryMaterializer(tc.ics, logging.NewNopLogger())
			m.findContainer = func(_ context.Context, _ string) (*container.Summary, bool, error) {
				return &container.Summary{ID: "cid", Mounts: tc.hooks.mounts}, tc.hooks.containerFound, nil
			}
			m.hasImage = func(_ context.Context, _ string) (bool, error) {
				return tc.hooks.hasImage, nil
			}
			m.writeDaemon = func(_ context.Context, _ name.Tag, img v1.Image) error {
				d, err := img.Digest()
				if err != nil {
					return err
				}
				written = d.String()
				return nil
			}
			m.daemonArch = func(_ context.Context) string { return "amd64" }

			got, err := m.Materialize(t.Context(), tc.pkg)
			if tc.want.err != (err != nil) {
				t.Fatalf("\n%s\nMaterialize(%q): want error %v, got %v", tc.reason, tc.pkg, tc.want.err, err)
			}

			if diff := cmp.Diff(tc.want.ref, got); diff != "" {
				t.Errorf("\n%s\nMaterialize(%q): -want, +got:\n%s", tc.reason, tc.pkg, diff)
			}
			if diff := cmp.Diff(tc.want.written, written); diff != "" {
				t.Errorf("\n%s\nMaterialize(%q) daemon write: -want, +got:\n%s", tc.reason, tc.pkg, diff)
			}
		})
	}
}

// TestLocalRegistryMaterializerVolumeStorage ensures a registry whose storage
// is a Docker volume is read through a copy out of the container.
func TestLocalRegistryMaterializerVolumeStorage(t *testing.T) {
	const tagStr = "v0.0.0-1700000000"

	// The layout lives in the container; the test's copyFrom hook copies it
	// out, as docker.CopyFromContainer would.
	inContainer := t.TempDir()
	idxDigest, _ := sideloadLayout(t, filepath.Join(inContainer, "acme", "net_compose"), tagStr)
	pkg := "xpkg.example.org/acme/net_compose@" + idxDigest.String()

	m := NewLocalRegistryMaterializer([]pkgv1beta1.ImageConfig{
		localRegistryIC("xpkg.example.org/acme/net", "test-registry:5000/acme/net"),
	}, logging.NewNopLogger())
	m.findContainer = func(_ context.Context, _ string) (*container.Summary, bool, error) {
		return &container.Summary{ID: "cid", Mounts: []container.MountPoint{
			{Type: mount.TypeVolume, Name: "reg-data", Destination: LocalRegistryDataDir},
		}}, true, nil
	}
	m.copyFrom = func(_ context.Context, cid, basePath string, fs afero.Fs) error {
		if cid != "cid" {
			t.Errorf("copyFrom container: want cid, got %s", cid)
		}
		if want := LocalRegistryDataDir + "/acme/net_compose"; basePath != want {
			t.Errorf("copyFrom path: want %s, got %s", want, basePath)
		}
		// Replay the layout into the target fs, as the tar copy would.
		src := filepath.Join(inContainer, "acme", "net_compose")
		return filepath.Walk(src, func(path string, info os.FileInfo, err error) error {
			if err != nil {
				return err
			}
			rel, err := filepath.Rel(src, path)
			if err != nil {
				return err
			}
			if info.IsDir() {
				return fs.MkdirAll(rel, 0o750)
			}
			b, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			return afero.WriteFile(fs, rel, b, 0o600)
		})
	}
	m.hasImage = func(_ context.Context, _ string) (bool, error) { return false, nil }

	var wrote bool
	m.writeDaemon = func(_ context.Context, _ name.Tag, _ v1.Image) error {
		wrote = true
		return nil
	}
	m.daemonArch = func(_ context.Context) string { return "arm64" }

	got, err := m.Materialize(t.Context(), pkg)
	if err != nil {
		t.Fatalf("Materialize(%q): %v", pkg, err)
	}
	if want := "xpkg.example.org/acme/net_compose:" + tagStr; got != want {
		t.Errorf("Materialize(%q): want %q, got %q", pkg, want, got)
	}
	if !wrote {
		t.Error("Materialize(...): the image was not written to the daemon")
	}
}
