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
	"archive/tar"
	"bytes"
	"context"
	"io"
	"os"
	"path"
	"path/filepath"
	"testing"

	"github.com/google/go-cmp/cmp"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/empty"
	"github.com/google/go-containerregistry/pkg/v1/layout"
	"github.com/google/go-containerregistry/pkg/v1/mutate"
	"github.com/google/go-containerregistry/pkg/v1/random"
	"github.com/google/go-containerregistry/pkg/v1/tarball"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/mount"
	"github.com/moby/moby/client"

	"github.com/crossplane/crossplane-runtime/v2/pkg/errors"
	"github.com/crossplane/crossplane-runtime/v2/pkg/logging"

	pkgv1beta1 "github.com/crossplane/crossplane/apis/v2/pkg/v1beta1"

	"github.com/crossplane/cli/v2/internal/containerruntime/fake"
)

var _ DockerClient = &fake.Client{}

// sideloadLayout writes a multi-arch function image into dir the way the dev
// control plane's Sideload does, and returns the index digest a Function
// package would pin and the amd64 image's ID. The ID, the config digest, is
// what `docker load` preserves, so it identifies the image written to the
// daemon.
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

	amdID, err := amd.ConfigName()
	if err != nil {
		t.Fatalf("amd.ConfigName(): %v", err)
	}

	return idxDigest, amdID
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

// loadedImageID returns a MockImageLoad recording the ID of the image loaded
// into the daemon, by reading the `docker save` stream back as an image.
func loadedImageID(t *testing.T, id *string) func(ctx context.Context, input io.Reader, options ...client.ImageLoadOption) (client.ImageLoadResult, error) {
	t.Helper()

	return func(_ context.Context, input io.Reader, _ ...client.ImageLoadOption) (client.ImageLoadResult, error) {
		b, err := io.ReadAll(input)
		if err != nil {
			return nil, err
		}
		img, err := tarball.Image(func() (io.ReadCloser, error) {
			return io.NopCloser(bytes.NewReader(b)), nil
		}, nil)
		if err != nil {
			return nil, err
		}
		cn, err := img.ConfigName()
		if err != nil {
			return nil, err
		}
		*id = cn.String()
		return io.NopCloser(bytes.NewReader(nil)), nil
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
	idxDigest, amdID := sideloadLayout(t, filepath.Join(root, "acme", "net_compose"), tagStr)
	pkg := "xpkg.example.org/acme/net_compose@" + idxDigest.String()

	bindMounts := []container.MountPoint{{Type: mount.TypeBind, Source: root, Destination: LocalRegistryDataDir}}

	type testHooks struct {
		containerFound bool
		mounts         []container.MountPoint
		hasImage       bool
	}

	type want struct {
		ref    string
		loaded string // ID of the image loaded into the daemon, "" for none
		err    bool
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
			want:   want{ref: "xpkg.example.org/acme/net_compose:" + tagStr, loaded: amdID.String()},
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
		"RegistryNameIsOnlyASubstring": {
			reason: "A container whose name merely contains the registry hostname is not the local registry; the daemon's name filter matches substrings, but the rewrite keeps its normal pull path.",
			ics:    []pkgv1beta1.ImageConfig{localRegistryIC(prefix, "registry:5000/acme/net")},
			pkg:    pkg,
			hooks:  testHooks{containerFound: true, mounts: bindMounts},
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
			var loaded string

			cli := &fake.Client{
				MockContainerList: func(_ context.Context, _ client.ContainerListOptions) (client.ContainerListResult, error) {
					if !tc.hooks.containerFound {
						return client.ContainerListResult{}, nil
					}
					// The name filter the daemon runs matches substrings, so
					// the local registry is listed with the other containers
					// its name is a substring of.
					return client.ContainerListResult{Items: []container.Summary{
						{ID: "other", Names: []string{"/test-registry-2"}},
						{ID: "cid", Names: []string{"/test-registry"}, Mounts: tc.hooks.mounts},
					}}, nil
				},
				MockImageInspect: func(_ context.Context, _ string, _ ...client.ImageInspectOption) (client.ImageInspectResult, error) {
					if tc.hooks.hasImage {
						return client.ImageInspectResult{}, nil
					}
					return client.ImageInspectResult{}, errors.New("no such image")
				},
				MockImageLoad: loadedImageID(t, &loaded),
				MockServerVersion: func(_ context.Context, _ client.ServerVersionOptions) (client.ServerVersionResult, error) {
					// Docker reports x86_64; the materializer must match it
					// to the layout's amd64 image.
					return client.ServerVersionResult{Arch: "x86_64"}, nil
				},
			}

			m := NewLocalRegistryMaterializer(tc.ics, logging.NewNopLogger(), WithDockerClient(cli))

			got, err := m.Materialize(t.Context(), tc.pkg)
			if tc.want.err != (err != nil) {
				t.Fatalf("\n%s\nMaterialize(%q): want error %v, got %v", tc.reason, tc.pkg, tc.want.err, err)
			}

			if diff := cmp.Diff(tc.want.ref, got); diff != "" {
				t.Errorf("\n%s\nMaterialize(%q): -want, +got:\n%s", tc.reason, tc.pkg, diff)
			}
			if diff := cmp.Diff(tc.want.loaded, loaded); diff != "" {
				t.Errorf("\n%s\nMaterialize(%q) daemon load: -want, +got:\n%s", tc.reason, tc.pkg, diff)
			}
		})
	}
}

// layoutTar tars dir the way `docker cp` would, with each entry under the
// directory's base name.
func layoutTar(t *testing.T, dir string) io.ReadCloser {
	t.Helper()

	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	base := filepath.Base(dir)

	err := filepath.Walk(dir, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		name := path.Join(base, filepath.ToSlash(rel))
		if info.IsDir() {
			return tw.WriteHeader(&tar.Header{Name: name + "/", Typeflag: tar.TypeDir, Mode: 0o755})
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		if err := tw.WriteHeader(&tar.Header{Name: name, Typeflag: tar.TypeReg, Mode: 0o644, Size: int64(len(b))}); err != nil {
			return err
		}
		_, err = tw.Write(b)
		return err
	})
	if err != nil {
		t.Fatalf("layoutTar(%q): %v", dir, err)
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("layoutTar(%q): close: %v", dir, err)
	}

	return io.NopCloser(&buf)
}

// TestLocalRegistryMaterializerVolumeStorage ensures a registry whose storage
// is a Docker volume is read through a copy out of the container.
func TestLocalRegistryMaterializerVolumeStorage(t *testing.T) {
	const tagStr = "v0.0.0-1700000000"

	// The layout lives in the container; CopyFromContainer streams it out as
	// a tarball, the way the real daemon would.
	inContainer := t.TempDir()
	idxDigest, _ := sideloadLayout(t, filepath.Join(inContainer, "acme", "net_compose"), tagStr)
	pkg := "xpkg.example.org/acme/net_compose@" + idxDigest.String()

	var loaded string
	cli := &fake.Client{
		MockContainerList: func(_ context.Context, _ client.ContainerListOptions) (client.ContainerListResult, error) {
			return client.ContainerListResult{Items: []container.Summary{
				{ID: "cid", Names: []string{"/test-registry"}, Mounts: []container.MountPoint{
					{Type: mount.TypeVolume, Name: "reg-data", Destination: LocalRegistryDataDir},
				}},
			}}, nil
		},
		MockCopyFromContainer: func(_ context.Context, cid string, options client.CopyFromContainerOptions) (client.CopyFromContainerResult, error) {
			if cid != "cid" {
				t.Errorf("CopyFromContainer container: want cid, got %s", cid)
			}
			if want := LocalRegistryDataDir + "/acme/net_compose"; options.SourcePath != want {
				t.Errorf("CopyFromContainer path: want %s, got %s", want, options.SourcePath)
			}
			return client.CopyFromContainerResult{
				Content: layoutTar(t, filepath.Join(inContainer, "acme", "net_compose")),
			}, nil
		},
		MockImageInspect: func(_ context.Context, _ string, _ ...client.ImageInspectOption) (client.ImageInspectResult, error) {
			return client.ImageInspectResult{}, errors.New("no such image")
		},
		MockImageLoad: loadedImageID(t, &loaded),
		MockServerVersion: func(_ context.Context, _ client.ServerVersionOptions) (client.ServerVersionResult, error) {
			return client.ServerVersionResult{Arch: "aarch64"}, nil
		},
	}

	m := NewLocalRegistryMaterializer([]pkgv1beta1.ImageConfig{
		localRegistryIC("xpkg.example.org/acme/net", "test-registry:5000/acme/net"),
	}, logging.NewNopLogger(), WithDockerClient(cli))

	got, err := m.Materialize(t.Context(), pkg)
	if err != nil {
		t.Fatalf("Materialize(%q): %v", pkg, err)
	}
	if want := "xpkg.example.org/acme/net_compose:" + tagStr; got != want {
		t.Errorf("Materialize(%q): want %q, got %q", pkg, want, got)
	}
	if loaded == "" {
		t.Error("Materialize(...): no image was loaded into the daemon")
	}
}
