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

package manager

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/go-git/go-billy/v5"
	"github.com/go-git/go-billy/v5/memfs"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/transport"
	"github.com/go-git/go-git/v5/storage"
	"github.com/google/go-cmp/cmp"
	"github.com/google/go-containerregistry/pkg/name"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/empty"
	"github.com/google/go-containerregistry/pkg/v1/mutate"
	"github.com/google/go-containerregistry/pkg/v1/tarball"
	"github.com/spf13/afero"

	"github.com/crossplane/cli/v2/apis/dev/v1alpha1"
	"github.com/crossplane/cli/v2/internal/git"
)

// mockCloner is a mock implementation of git.Cloner for testing.
type mockCloner struct {
	ref        *plumbing.Reference
	cloneErr   error
	cloneCalls int
}

func (m *mockCloner) CloneRepository(_ storage.Storer, fs billy.Filesystem, _ git.AuthProvider, opts git.CloneOptions) (*plumbing.Reference, error) {
	m.cloneCalls++
	if m.cloneErr != nil {
		return nil, m.cloneErr
	}

	// Create a test file in the filesystem to simulate a successful clone.
	if opts.Path != "" {
		if err := fs.MkdirAll(opts.Path, 0o755); err != nil {
			return nil, err
		}
		file, err := fs.Create(opts.Path + "/test.yaml")
		if err != nil {
			return nil, err
		}
		_ = file.Close()
	} else {
		file, err := fs.Create("test.yaml")
		if err != nil {
			return nil, err
		}
		_ = file.Close()
	}

	return m.ref, nil
}

// mockAuthProvider is a mock implementation of git.AuthProvider.
type mockAuthProvider struct{}

func (m *mockAuthProvider) GetAuthMethod() (transport.AuthMethod, error) {
	return nil, nil
}

func TestGitSourceVersion(t *testing.T) {
	t.Parallel()

	commitHash := plumbing.NewHash("abc123def456789012345678901234567890abcd")
	mockRef := plumbing.NewHashReference("refs/heads/main", commitHash)

	tcs := map[string]struct {
		source    *gitSource
		wantSHA   string
		wantError bool
	}{
		"ReturnsCommitSHA": {
			source: &gitSource{
				gitRef: &v1alpha1.GitDependency{
					Repository: "https://github.com/example/repo.git",
					Ref:        "main",
				},
				cloner: &mockCloner{
					ref: mockRef,
				},
				authProvider: &mockAuthProvider{},
				sourceType:   SourceTypeCRD,
			},
			wantSHA:   "abc123def456789012345678901234567890abcd",
			wantError: false,
		},
		"CachedCommitSHA": {
			source: &gitSource{
				gitRef: &v1alpha1.GitDependency{
					Repository: "https://github.com/example/repo.git",
					Ref:        "main",
				},
				cloner:       &mockCloner{ref: mockRef},
				authProvider: &mockAuthProvider{},
				sourceType:   SourceTypeCRD,
				commitSHA:    "cached123def456789012345678901234567890a",
			},
			wantSHA:   "cached123def456789012345678901234567890a",
			wantError: false,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			gotVersion, err := tc.source.Version(t.Context())

			if tc.wantError {
				if err == nil {
					t.Fatal("expected error, got nil")
				}
				return
			}

			if err != nil {
				t.Fatal(err)
			}
			if diff := cmp.Diff(tc.wantSHA, gotVersion); diff != "" {
				t.Errorf("(-want +got):\n%s", diff)
			}
		})
	}
}

func TestGitSourceResources(t *testing.T) {
	t.Parallel()

	commitHash := plumbing.NewHash("abc123def456789012345678901234567890abcd")
	mockRef := plumbing.NewHashReference("refs/heads/main", commitHash)

	tcs := map[string]struct {
		source        *gitSource
		wantCommitSHA string
		wantError     bool
	}{
		"StoresCommitSHA": {
			source: &gitSource{
				gitRef: &v1alpha1.GitDependency{
					Repository: "https://github.com/example/repo.git",
					Ref:        "main",
				},
				cloner: &mockCloner{
					ref: mockRef,
				},
				authProvider: &mockAuthProvider{},
				sourceType:   SourceTypeCRD,
			},
			wantCommitSHA: "abc123def456789012345678901234567890abcd",
			wantError:     false,
		},
		"WithPath": {
			source: &gitSource{
				gitRef: &v1alpha1.GitDependency{
					Repository: "https://github.com/example/repo.git",
					Ref:        "main",
					Path:       "apis",
				},
				cloner: &mockCloner{
					ref: mockRef,
				},
				authProvider: &mockAuthProvider{},
				sourceType:   SourceTypeCRD,
			},
			wantCommitSHA: "abc123def456789012345678901234567890abcd",
			wantError:     false,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			gotFS, err := tc.source.Resources(t.Context())

			if tc.wantError {
				if err == nil {
					t.Fatal("expected error, got nil")
				}
				return
			}

			if err != nil {
				t.Fatal(err)
			}
			if gotFS == nil {
				t.Fatal("expected non-nil filesystem")
			}
			if diff := cmp.Diff(tc.wantCommitSHA, tc.source.commitSHA); diff != "" {
				t.Errorf("(-want +got):\n%s", diff)
			}

			// Verify filesystem is cached
			if tc.source.fs == nil {
				t.Fatal("expected cached filesystem")
			}

			// Verify that calling Resources again returns cached filesystem.
			gotFS2, err := tc.source.Resources(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if gotFS != gotFS2 {
				t.Errorf("expected cached filesystem to be returned")
			}
		})
	}
}

func TestGitSourceID(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		source *gitSource
		wantID string
	}{
		"BasicRepository": {
			source: &gitSource{
				gitRef: &v1alpha1.GitDependency{
					Repository: "https://github.com/example/repo.git",
				},
			},
			wantID: "git://https://github.com/example/repo.git",
		},
		"RepositoryWithPath": {
			source: &gitSource{
				gitRef: &v1alpha1.GitDependency{
					Repository: "https://github.com/example/repo.git",
					Path:       "apis/crds",
				},
			},
			wantID: "git://https://github.com/example/repo.git/apis/crds",
		},
		"EmptyRepository": {
			source: &gitSource{
				gitRef: &v1alpha1.GitDependency{
					Repository: "",
				},
			},
			wantID: "git://",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			gotID := tc.source.ID()
			if diff := cmp.Diff(tc.wantID, gotID); diff != "" {
				t.Errorf("(-want +got):\n%s", diff)
			}
		})
	}
}

func TestGitSourceType(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		source   *gitSource
		wantType SourceType
	}{
		"CRDType": {
			source: &gitSource{
				sourceType: SourceTypeCRD,
			},
			wantType: SourceTypeCRD,
		},
		"OpenAPIType": {
			source: &gitSource{
				sourceType: SourceTypeOpenAPI,
			},
			wantType: SourceTypeOpenAPI,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			gotType := tc.source.Type()
			if diff := cmp.Diff(tc.wantType, gotType); diff != "" {
				t.Errorf("(-want +got):\n%s", diff)
			}
		})
	}
}

func TestGitSourceNormalizeRef(t *testing.T) {
	t.Parallel()

	g := &gitSource{}

	tcs := map[string]struct {
		input string
		want  string
	}{
		"EmptyRef": {
			input: "",
			want:  "refs/heads/main",
		},
		"BranchName": {
			input: "develop",
			want:  "refs/heads/develop",
		},
		"VersionTag": {
			input: "v1.2.3",
			want:  "refs/tags/v1.2.3",
		},
		"NumericVersionTag": {
			input: "1.2.3",
			want:  "refs/tags/1.2.3",
		},
		"FullRef": {
			input: "refs/heads/feature",
			want:  "refs/heads/feature",
		},
		"FullTagRef": {
			input: "refs/tags/v1.0.0",
			want:  "refs/tags/v1.0.0",
		},
		"SHA256Hash": {
			input: "abc123def456789012345678901234567890abcd",
			want:  "abc123def456789012345678901234567890abcd",
		},
		"SHA256HashUppercase": {
			input: "ABC123DEF456789012345678901234567890ABCD",
			want:  "ABC123DEF456789012345678901234567890ABCD",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got := g.normalizeRef(tc.input)
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("(-want +got):\n%s", diff)
			}
		})
	}
}

func TestGitSourceVerifyClone(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		setupFS   func() billy.Filesystem
		path      string
		wantError bool
	}{
		"ValidClone": {
			setupFS: func() billy.Filesystem {
				fs := memfs.New()
				file, _ := fs.Create("test.yaml")
				_ = file.Close()
				return fs
			},
			path:      ".",
			wantError: false,
		},
		"ValidCloneWithPath": {
			setupFS: func() billy.Filesystem {
				fs := memfs.New()
				_ = fs.MkdirAll("apis", 0o755)
				file, _ := fs.Create("apis/test.yaml")
				_ = file.Close()
				return fs
			},
			path:      "apis",
			wantError: false,
		},
		"EmptyDirectory": {
			setupFS: func() billy.Filesystem {
				fs := memfs.New()
				_ = fs.MkdirAll("empty", 0o755)
				return fs
			},
			path:      "empty",
			wantError: true,
		},
		"NonExistentPath": {
			setupFS:   memfs.New,
			path:      "does-not-exist",
			wantError: true,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			g := &gitSource{}
			fs := tc.setupFS()

			err := g.verifyClone(fs, tc.path)

			if tc.wantError {
				if err == nil {
					t.Fatal("expected error, got nil")
				}
			} else {
				if err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

func TestIsSHA256Hash(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		input string
		want  bool
	}{
		"ValidSHA": {
			input: "abc123def456789012345678901234567890abcd",
			want:  true,
		},
		"ValidSHAUppercase": {
			input: "ABC123DEF456789012345678901234567890ABCD",
			want:  true,
		},
		"ValidSHAMixed": {
			input: "AbC123DeF456789012345678901234567890aBcD",
			want:  true,
		},
		"TooShort": {
			input: "abc123",
			want:  false,
		},
		"TooLong": {
			input: "abc123def456789012345678901234567890abcde",
			want:  false,
		},
		"InvalidCharacters": {
			input: "xyz123def456789012345678901234567890abcd",
			want:  false,
		},
		"EmptyString": {
			input: "",
			want:  false,
		},
		"BranchName": {
			input: "main",
			want:  false,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got := git.CheckSHA1Hash(tc.input)
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("(-want +got):\n%s", diff)
			}
		})
	}
}

func TestCalculateFilesystemHash(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		setupFS    func() afero.Fs
		sourceType SourceType
		wantError  bool
		wantSame   bool // whether two identical setups should produce the same hash.
	}{
		"CRDSourceWithYAMLFiles": {
			setupFS: func() afero.Fs {
				fs := afero.NewMemMapFs()
				_ = afero.WriteFile(fs, "test1.yaml", []byte("apiVersion: v1\nkind: Test"), 0o644)
				_ = afero.WriteFile(fs, "test2.yml", []byte("apiVersion: v1\nkind: Test2"), 0o644)
				return fs
			},
			sourceType: SourceTypeCRD,
			wantError:  false,
		},
		"OpenAPISourceWithJSONFiles": {
			setupFS: func() afero.Fs {
				fs := afero.NewMemMapFs()
				_ = afero.WriteFile(fs, "openapi.json", []byte(`{"openapi": "3.0.0"}`), 0o644)
				return fs
			},
			sourceType: SourceTypeCRD,
			wantError:  false,
		},
		"CRDSourceIgnoresNonYAMLFiles": {
			setupFS: func() afero.Fs {
				fs := afero.NewMemMapFs()
				_ = afero.WriteFile(fs, "test.yaml", []byte("apiVersion: v1\nkind: Test"), 0o644)
				_ = afero.WriteFile(fs, "readme.txt", []byte("This should be ignored"), 0o644)
				_ = afero.WriteFile(fs, "script.sh", []byte("#!/bin/bash"), 0o644)
				return fs
			},
			sourceType: SourceTypeCRD,
			wantError:  false,
		},
		"OpenAPISourceIgnoresNonJSONFiles": {
			setupFS: func() afero.Fs {
				fs := afero.NewMemMapFs()
				_ = afero.WriteFile(fs, "openapi.json", []byte(`{"openapi": "3.0.0"}`), 0o644)
				_ = afero.WriteFile(fs, "test.yaml", []byte("apiVersion: v1\nkind: Test"), 0o644)
				return fs
			},
			sourceType: SourceTypeOpenAPI,
			wantError:  false,
		},
		"EmptyFilesystem": {
			setupFS:    afero.NewMemMapFs,
			sourceType: SourceTypeCRD,
			wantError:  false,
		},
		"DirectoriesIgnored": {
			setupFS: func() afero.Fs {
				fs := afero.NewMemMapFs()
				_ = fs.MkdirAll("subdir", 0o755)
				_ = afero.WriteFile(fs, "subdir/test.yaml", []byte("apiVersion: v1\nkind: Test"), 0o644)
				return fs
			},
			sourceType: SourceTypeCRD,
			wantError:  false,
		},
		"IdenticalContentSameHash": {
			setupFS: func() afero.Fs {
				fs := afero.NewMemMapFs()
				_ = afero.WriteFile(fs, "test.yaml", []byte("apiVersion: v1\nkind: Test"), 0o644)
				return fs
			},
			sourceType: SourceTypeCRD,
			wantError:  false,
		},
		"DifferentSourceTypeDifferentHash": {
			setupFS: func() afero.Fs {
				fs := afero.NewMemMapFs()
				_ = afero.WriteFile(fs, "test.yaml", []byte("apiVersion: v1\nkind: Test"), 0o644)
				_ = afero.WriteFile(fs, "openapi.json", []byte(`{"openapi": "3.0.0"}`), 0o644)
				return fs
			},
			sourceType: SourceTypeCRD,
			wantError:  false,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			fs := tc.setupFS()
			hash, err := calculateFilesystemHash(fs, tc.sourceType)

			if tc.wantError {
				if err == nil {
					t.Fatal("expected error, got nil")
				}
				return
			}

			if err != nil {
				t.Fatal(err)
			}
			if len(hash) == 0 {
				t.Error("hash should not be empty")
			}
			if len(hash) != 64 {
				t.Errorf("SHA256 hash should be 64 hex characters, got %d", len(hash))
			}

			// Verify hash is deterministic.
			hash2, err := calculateFilesystemHash(fs, tc.sourceType)
			if err != nil {
				t.Fatal(err)
			}
			if hash != hash2 {
				t.Errorf("hash should be deterministic: %q vs %q", hash, hash2)
			}

			// Special case tests for specific scenarios.
			switch name {
			case "IdenticalContentSameHash":
				// Test that identical content in different filesystem instances produces identical hashes.
				fs2 := tc.setupFS()
				hash3, err := calculateFilesystemHash(fs2, tc.sourceType)
				if err != nil {
					t.Fatal(err)
				}
				if hash != hash3 {
					t.Errorf("identical content should produce identical hashes: %q vs %q", hash, hash3)
				}

			case "DifferentSourceTypeDifferentHash":
				// Test that same filesystem with different source type produces different hash.
				hashOpenAPI, err := calculateFilesystemHash(fs, SourceTypeOpenAPI)
				if err != nil {
					t.Fatal(err)
				}
				if hash == hashOpenAPI {
					t.Errorf("different source types should produce different hashes")
				}
			}
		})
	}
}

func TestCalculateFilesystemHashDifferentContent(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		setupFS1   func() afero.Fs
		setupFS2   func() afero.Fs
		sourceType SourceType
	}{
		"DifferentFileContent": {
			setupFS1: func() afero.Fs {
				fs := afero.NewMemMapFs()
				_ = afero.WriteFile(fs, "test.yaml", []byte("apiVersion: v1\nkind: Test1"), 0o644)
				return fs
			},
			setupFS2: func() afero.Fs {
				fs := afero.NewMemMapFs()
				_ = afero.WriteFile(fs, "test.yaml", []byte("apiVersion: v1\nkind: Test2"), 0o644)
				return fs
			},
			sourceType: SourceTypeCRD,
		},
		"DifferentNumberOfFiles": {
			setupFS1: func() afero.Fs {
				fs := afero.NewMemMapFs()
				_ = afero.WriteFile(fs, "test.yaml", []byte("apiVersion: v1\nkind: Test"), 0o644)
				return fs
			},
			setupFS2: func() afero.Fs {
				fs := afero.NewMemMapFs()
				_ = afero.WriteFile(fs, "test1.yaml", []byte("apiVersion: v1\nkind: Test"), 0o644)
				_ = afero.WriteFile(fs, "test2.yaml", []byte("apiVersion: v1\nkind: Test2"), 0o644)
				return fs
			},
			sourceType: SourceTypeCRD,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			fs1 := tc.setupFS1()
			fs2 := tc.setupFS2()

			hash1, err := calculateFilesystemHash(fs1, tc.sourceType)
			if err != nil {
				t.Fatal(err)
			}

			hash2, err := calculateFilesystemHash(fs2, tc.sourceType)
			if err != nil {
				t.Fatal(err)
			}

			if hash1 == hash2 {
				t.Errorf("different content should produce different hashes")
			}
		})
	}
}

func TestLocalSource(t *testing.T) {
	t.Parallel()

	projFS := afero.NewMemMapFs()
	_ = afero.WriteFile(projFS, "crds/a.yaml", []byte("kind: A"), 0o644)
	_ = afero.WriteFile(projFS, "crds/nested/b.yaml", []byte("kind: B"), 0o644)
	_ = afero.WriteFile(projFS, "crds/c.json", []byte("{}"), 0o644)

	tcs := map[string]struct {
		path      string
		wantID    string
		wantFiles []string
		wantErr   bool
	}{
		"Directory": {
			path:      "crds",
			wantID:    "fs://crds",
			wantFiles: []string{"a.yaml", "c.json", "nested/b.yaml"},
		},
		"DirectoryUncleanPath": {
			path:      "./crds/",
			wantID:    "fs://crds",
			wantFiles: []string{"a.yaml", "c.json", "nested/b.yaml"},
		},
		"SingleFileExcludesSiblings": {
			path:      "crds/a.yaml",
			wantID:    "fs://crds/a.yaml",
			wantFiles: []string{"a.yaml"},
		},
		"Missing": {
			path:    "nope",
			wantErr: true,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			src := NewLocalSource(v1alpha1.Dependency{
				Type:  v1alpha1.DependencyTypeCRD,
				Local: &v1alpha1.LocalDependency{Path: tc.path},
			}, projFS)

			fs, err := src.Resources(t.Context())
			if tc.wantErr {
				if err == nil {
					t.Fatal("expected an error")
				}
				if _, err := src.Version(t.Context()); err == nil {
					t.Fatal("expected an error from Version")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}

			if diff := cmp.Diff(tc.wantID, src.ID()); diff != "" {
				t.Errorf("ID (-want +got):\n%s", diff)
			}
			if src.Type() != SourceTypeCRD {
				t.Errorf("Type() = %q, want %q", src.Type(), SourceTypeCRD)
			}

			var got []string
			_ = afero.Walk(fs, ".", func(path string, info os.FileInfo, err error) error {
				if err == nil && !info.IsDir() {
					got = append(got, filepath.ToSlash(path))
				}
				return nil
			})
			if diff := cmp.Diff(tc.wantFiles, got); diff != "" {
				t.Errorf("files (-want +got):\n%s", diff)
			}

			if _, err := src.Version(t.Context()); err != nil {
				t.Errorf("Version: %v", err)
			}
		})
	}
}

// TestK8sSource pins the k8s source's contract: the git checkout backing
// Resources is an implementation detail, so the source's identity and
// version — what the schema lock records and what lock comparison reads —
// stay those of the k8s dependency and need no network access.
func TestK8sSource(t *testing.T) {
	t.Parallel()

	dep := v1alpha1.Dependency{
		Type: v1alpha1.DependencyTypeK8s,
		K8s:  &v1alpha1.K8sDependency{Version: "1.34.0"},
	}

	t.Run("LockIdentityWithoutNetwork", func(t *testing.T) {
		t.Parallel()

		// The cloner must stay untouched: Version runs before the lock
		// comparison, so a clone here would fetch kubernetes/kubernetes
		// even when the recorded revision already matches.
		cloner := &mockCloner{}
		src := &k8sOpenAPISource{
			k8sRef: dep.K8s,
			git:    NewGitSource(k8sAsGitDependency(dep), cloner, &mockAuthProvider{}),
		}

		if got, want := src.ID(), "k8s://1.34.0"; got != want {
			t.Errorf("ID() = %q, want %q", got, want)
		}
		version, err := src.Version(t.Context())
		if err != nil {
			t.Fatalf("Version() failed: %v", err)
		}
		if got, want := version, "1.34.0"; got != want {
			t.Errorf("Version() = %q, want %q", got, want)
		}
		if got := src.Type(); got != SourceTypeOpenAPI {
			t.Errorf("Type() = %q, want %q", got, SourceTypeOpenAPI)
		}
		if cloner.cloneCalls != 0 {
			t.Errorf("ID/Version/Type cloned %d times, want no clones", cloner.cloneCalls)
		}
	})

	t.Run("ResourcesDelegateToGit", func(t *testing.T) {
		t.Parallel()

		cloner := &mockCloner{ref: plumbing.NewHashReference("refs/tags/v1.34.0", plumbing.NewHash("abc123def456789012345678901234567890abcd"))}
		src := &k8sOpenAPISource{
			k8sRef: dep.K8s,
			git:    NewGitSource(k8sAsGitDependency(dep), cloner, &mockAuthProvider{}),
		}

		fs, err := src.Resources(t.Context())
		if err != nil {
			t.Fatalf("Resources() failed: %v", err)
		}
		if fs == nil {
			t.Fatal("Resources() returned no filesystem")
		}
		if cloner.cloneCalls != 1 {
			t.Errorf("Resources() cloned %d times, want 1", cloner.cloneCalls)
		}
	})

	t.Run("GitDependencyShape", func(t *testing.T) {
		t.Parallel()

		gitDep := k8sAsGitDependency(dep)
		if got, want := gitDep.Git.Repository, "https://github.com/kubernetes/kubernetes"; got != want {
			t.Errorf("Repository = %q, want %q", got, want)
		}
		if got, want := gitDep.Git.Ref, "v1.34.0"; got != want {
			t.Errorf("Ref = %q, want %q (the configured version always gains a v prefix)", got, want)
		}
		if got, want := gitDep.Git.Path, "api/openapi-spec"; got != want {
			t.Errorf("Path = %q, want %q", got, want)
		}
	})
}

// TestGitSourceResourcesCancelled verifies a cancelled context stops the
// clone retry loop: when fetching several dependencies, another one failing
// cancels the group's context, and a doomed fetch must not keep retrying.
func TestGitSourceResourcesCancelled(t *testing.T) {
	t.Parallel()

	cloner := &mockCloner{cloneErr: errors.New("network down")}
	src := NewGitSource(v1alpha1.Dependency{
		Type: v1alpha1.DependencyTypeCRD,
		Git:  &v1alpha1.GitDependency{Repository: "https://example.org/repo", Ref: "main"},
	}, cloner, &mockAuthProvider{})

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	_, err := src.Resources(ctx)
	if err == nil || !strings.Contains(err.Error(), "clone cancelled") {
		t.Fatalf("Resources() with cancelled context: want clone cancelled error, got %v", err)
	}
	if cloner.cloneCalls != 0 {
		t.Errorf("Resources() cloned %d times after cancellation, want none", cloner.cloneCalls)
	}
}

// crdsImage returns an image whose flattened filesystem contains the given
// files, mirroring the /crds layout of the Crossplane image.
func crdsImage(t *testing.T, files map[string]string) v1.Image {
	t.Helper()

	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for name, content := range files {
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(content))}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}

	layer, err := tarball.LayerFromOpener(func() (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader(buf.Bytes())), nil
	})
	if err != nil {
		t.Fatal(err)
	}
	img, err := mutate.AppendLayers(empty.Image, layer)
	if err != nil {
		t.Fatal(err)
	}
	return img
}

// TestCrossplaneSource pins the crossplane source's contract: the image
// fetch backing Resources is an implementation detail, so the source's
// identity and version - what the schema lock records and what lock
// comparison reads - stay those of the dependency and need no network
// access, and Resources collects exactly the yaml files directly under the
// image's /crds directory.
func TestCrossplaneSource(t *testing.T) {
	t.Parallel()

	dep := v1alpha1.Dependency{
		Type:       v1alpha1.DependencyTypeCrossplane,
		Crossplane: &v1alpha1.CrossplaneDependency{Version: "v2.1.4"},
	}

	t.Run("LockIdentityWithoutNetwork", func(t *testing.T) {
		t.Parallel()

		src := &crossplaneSource{version: dep.Crossplane.Version, fetch: func(_ context.Context, ref name.Reference) (v1.Image, error) {
			t.Fatalf("ID/Version fetched image %s; the lock comparison must not touch the network", ref)
			return nil, nil
		}}

		if got, want := src.ID(), "crossplane://v2.1.4"; got != want {
			t.Errorf("ID() = %q, want %q", got, want)
		}
		version, err := src.Version(t.Context())
		if err != nil {
			t.Fatalf("Version() failed: %v", err)
		}
		if got, want := version, "v2.1.4"; got != want {
			t.Errorf("Version() = %q, want %q", got, want)
		}
		if got := src.Type(); got != SourceTypeCRD {
			t.Errorf("Type() = %q, want %q", got, SourceTypeCRD)
		}
	})

	t.Run("ResourcesExtractsCRDs", func(t *testing.T) {
		t.Parallel()

		img := crdsImage(t, map[string]string{
			"crds/compositions.yaml": "kind: CustomResourceDefinition",
			"crds/xrds.yml":          "kind: CustomResourceDefinition",
			"crds/README.txt":        "not a crd",
			"crds/nested/skip.yaml":  "nested files are not CRDs",
			"other/elsewhere.yaml":   "outside the crds directory",
			"crossplane":             "the binary",
		})

		var gotRef string
		src := &crossplaneSource{version: dep.Crossplane.Version, fetch: func(_ context.Context, ref name.Reference) (v1.Image, error) {
			gotRef = ref.String()
			return img, nil
		}}

		fs, err := src.Resources(t.Context())
		if err != nil {
			t.Fatalf("Resources() failed: %v", err)
		}
		if want := "xpkg.crossplane.io/crossplane/crossplane:v2.1.4"; gotRef != want {
			t.Errorf("Resources() fetched %q, want %q", gotRef, want)
		}

		var got []string
		if err := afero.Walk(fs, ".", func(path string, info os.FileInfo, err error) error {
			if err != nil || info.IsDir() {
				return err
			}
			got = append(got, path)
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		sort.Strings(got)
		if diff := cmp.Diff([]string{"compositions.yaml", "xrds.yml"}, got); diff != "" {
			t.Errorf("Resources() files: -want, +got:\n%s", diff)
		}
	})
}

func TestHTTPSourceResources(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		contentType string
		body        string
		wantErr     string
	}{
		"YAML": {
			contentType: "text/plain; charset=utf-8",
			body:        "apiVersion: apiextensions.k8s.io/v1\nkind: CustomResourceDefinition\n",
		},
		"HTMLPage": {
			contentType: "text/html; charset=utf-8",
			body:        "<!DOCTYPE html>\n<html lang=\"en\">\n",
			wantErr:     "returned an HTML page instead of a YAML or JSON file",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", tc.contentType)
				_, _ = w.Write([]byte(tc.body))
			}))
			t.Cleanup(srv.Close)

			src := &httpSource{
				httpRef:    &v1alpha1.HTTPDependency{URL: srv.URL + "/crds/crd.yaml"},
				client:     srv.Client(),
				sourceType: SourceTypeCRD,
			}

			gotFS, err := src.Resources(t.Context())

			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("want error containing %q, got %v", tc.wantErr, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			got, err := afero.ReadFile(gotFS, "crd.yaml")
			if err != nil {
				t.Fatal(err)
			}
			if diff := cmp.Diff(tc.body, string(got)); diff != "" {
				t.Errorf("(-want +got):\n%s", diff)
			}
		})
	}
}

func TestGitHubRawURL(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		url    string
		want   string
		wantOK bool
	}{
		"FileView": {
			url:    "https://github.com/kubernetes/autoscaler/blob/vertical-pod-autoscaler-1.6.0/vertical-pod-autoscaler/deploy/vpa-v1-crd-gen.yaml",
			want:   "https://raw.githubusercontent.com/kubernetes/autoscaler/vertical-pod-autoscaler-1.6.0/vertical-pod-autoscaler/deploy/vpa-v1-crd-gen.yaml",
			wantOK: true,
		},
		"BranchWithSlash": {
			url:    "https://github.com/example/repo/blob/release/v1/crds/crd.yaml",
			want:   "https://raw.githubusercontent.com/example/repo/release/v1/crds/crd.yaml",
			wantOK: true,
		},
		"RepoRoot": {
			url: "https://github.com/example/repo",
		},
		"TreeView": {
			url: "https://github.com/example/repo/tree/main/crds",
		},
		"OtherHost": {
			url: "https://gitlab.com/example/repo/blob/main/crd.yaml",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			u, err := url.Parse(tc.url)
			if err != nil {
				t.Fatal(err)
			}
			got, ok := githubRawURL(u)
			if ok != tc.wantOK {
				t.Fatalf("ok: want %v, got %v", tc.wantOK, ok)
			}
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("(-want +got):\n%s", diff)
			}
		})
	}
}
