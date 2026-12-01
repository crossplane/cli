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

package discovery

import (
	"os"
	"sort"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/spf13/afero"

	"github.com/crossplane/cli/v2/internal/test/options"
)

func TestDiscover(t *testing.T) {
	// shared seed data — written into every test fs
	seed := map[string]string{
		// wrong group, non-test kind — irrelevant
		"tests/not-a-test.yaml": validXRYAML,
		// wrong group, valid kind — warning
		"tests/wrong-group.yaml": "apiVersion: acme.example.org/v1alpha1\nkind: CompositionTest\nspec: {}\n",
		// test group, unknown kind — warning
		"tests/unknown-kind.yaml": "apiVersion: test.crossplane.io/v1alpha1\nkind: SomethingElse\nspec: {}\n",
		// unparseable — warning
		"tests/broken.yaml": "not: valid: yaml: [",
		// not YAML — ignored entirely by the walker
		"tests/README.md":               "# tests",
		"tests/composition.yaml":        validCompositionTestYAML,
		"tests/operation.yaml":          validOperationTestYAML,
		"tests/nested/composition.yaml": validCompositionTestYAML,
		"tests/nested/deeper/op.yaml":   validOperationTestYAML,
		// right group and kind, but the spec cannot be parsed — error finding
		"bad/broken-spec.yaml": "apiVersion: test.crossplane.io/v1alpha1\nkind: CompositionTest\nspec: {tests: nope}\n",
		// no YAML files — EmptyDir
		"empty-dir/.gitkeep": "",
		"misc/README.md":     "no tests",
		// names that start with a dot: skipped
		"hidden/ok.yaml":           validCompositionTestYAML,
		"hidden/.dot.yaml":         validCompositionTestYAML,
		"hidden/.dotdir/a.yaml":    validCompositionTestYAML,
		"onlydot/.git/config.yaml": validCompositionTestYAML,
		// only subdirectories: a container when they are walked
		"container/sub/composition.yaml": validCompositionTestYAML,
		"container/empty/.gitkeep":       "",
		// only YAML that is not a testsuite: no message of its own
		"others/not-a-test.yaml": validXRYAML,
	}

	cases := map[string]struct {
		paths            []string
		recursive        bool
		wantFiles        []string
		wantWarnPaths    []string // paths expected as warnings (a recognisable mistake)
		wantUnknownPaths []string // paths expected as irrelevant (different group, no GVK, broken YAML)
		wantErrMsg       string
	}{
		"SingleFile": {
			paths:     []string{"tests/composition.yaml"},
			wantFiles: []string{"tests/composition.yaml"},
		},
		"SingleFileNotATest": {
			// An explicit file arg with a different API group and non-test
			// kind is classified as Irrelevant, just like in a dir scan.
			paths:            []string{"tests/not-a-test.yaml"},
			wantUnknownPaths: []string{"tests/not-a-test.yaml"},
		},
		"SingleFileWrongGroupValidKind": {
			// Right kind, wrong group — should be a warning.
			paths:         []string{"tests/wrong-group.yaml"},
			wantWarnPaths: []string{"tests/wrong-group.yaml"},
		},
		"SingleFileWithABrokenSpec": {
			// Right group and kind: it is a testsuite, and lint judges its spec.
			paths:     []string{"bad/broken-spec.yaml"},
			wantFiles: []string{"bad/broken-spec.yaml"},
		},
		"DirWithOnlyABrokenSpec": {
			// A testsuite with a broken spec is still a testsuite: the directory is not empty.
			paths:     []string{"bad"},
			wantFiles: []string{"bad/broken-spec.yaml"},
		},
		"DirNonRecursive": {
			paths:     []string{"tests"},
			recursive: false,
			wantFiles: []string{
				"tests/composition.yaml",
				"tests/operation.yaml",
			},
			wantWarnPaths: []string{
				// test.crossplane.io group but unknown kind — warning.
				"tests/unknown-kind.yaml",
				// Right kind (CompositionTest) but wrong group — warning.
				"tests/wrong-group.yaml",
				// Unparseable YAML — a warning, with the parse error.
				"tests/broken.yaml",
			},
			wantUnknownPaths: []string{
				// Other API group with non-test kind — nothing to look at.
				"tests/not-a-test.yaml",
			},
		},
		"DirRecursive": {
			paths:     []string{"tests"},
			recursive: true,
			wantFiles: []string{
				"tests/composition.yaml",
				"tests/nested/composition.yaml",
				"tests/nested/deeper/op.yaml",
				"tests/operation.yaml",
			},
			wantWarnPaths: []string{
				"tests/broken.yaml",
				"tests/unknown-kind.yaml",
				"tests/wrong-group.yaml",
			},
			wantUnknownPaths: []string{
				"tests/not-a-test.yaml",
			},
		},
		"DirWithNoMatches": {
			// Directory with no YAML files at all — not an error, just EmptyDirs.
			paths:            []string{"misc"},
			wantUnknownPaths: []string{"misc"},
		},
		"DirEmpty": {
			// Directory with only a .gitkeep — no YAML files — EmptyDirs.
			paths:            []string{"empty-dir"},
			wantUnknownPaths: []string{"empty-dir"},
		},
		"DirWithOnlyUnknownYAMLHasNoMessageOfItsOwn": {
			paths:            []string{"others"},
			wantUnknownPaths: []string{"others/not-a-test.yaml"},
		},
		"ContainerDirRecursive": {
			// The container has no YAML of its own and its subdirectories are
			// walked: only the empty one is reported.
			paths:            []string{"container"},
			recursive:        true,
			wantFiles:        []string{"container/sub/composition.yaml"},
			wantUnknownPaths: []string{"container/empty"},
		},
		"ContainerDirNotRecursive": {
			// The subdirectories are not walked, so nothing was looked at.
			paths:            []string{"container"},
			wantUnknownPaths: []string{"container"},
		},
		"HiddenIsSkippedInAWalk": {
			paths:     []string{"hidden"},
			recursive: true,
			wantFiles: []string{"hidden/ok.yaml"},
		},
		"HiddenIsSkippedWithoutAWalkToo": {
			paths:     []string{"hidden"},
			wantFiles: []string{"hidden/ok.yaml"},
		},
		"HiddenTargetIsNotSkipped": {
			paths:     []string{"hidden/.dotdir", "hidden/.dot.yaml"},
			recursive: true,
			wantFiles: []string{"hidden/.dot.yaml", "hidden/.dotdir/a.yaml"},
		},
		"OnlyHiddenIsEmptyInAWalk": {
			paths:            []string{"onlydot"},
			recursive:        true,
			wantUnknownPaths: []string{"onlydot"},
		},
		"MultiplePaths": {
			paths: []string{"tests/composition.yaml", "tests/nested"},
			wantFiles: []string{
				"tests/composition.yaml",
				"tests/nested/composition.yaml",
				"tests/nested/deeper/op.yaml",
			},
			recursive: true,
		},
		"NonexistentPath": {
			paths:      []string{"does-not-exist"},
			wantErrMsg: `cannot stat "does-not-exist"`,
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			fs := afero.NewMemMapFs()
			for path, content := range seed {
				_ = afero.WriteFile(fs, path, []byte(content), 0o644)
			}

			got, err := Discover(fs, tc.paths, options.Options{Recursive: tc.recursive})

			if tc.wantErrMsg != "" {
				if err == nil {
					t.Fatalf("Discover(): want error containing %q, got nil", tc.wantErrMsg)
				}

				if !strings.Contains(err.Error(), tc.wantErrMsg) {
					t.Errorf("Discover(): want error containing %q, got %q", tc.wantErrMsg, err.Error())
				}

				return
			}

			if err != nil {
				t.Fatalf("Discover(): unexpected error: %v", err)
			}

			var gotFiles []string
			for _, f := range got.Findings {
				if f.Status == FindingLoaded {
					gotFiles = append(gotFiles, f.Path)
				}
			}

			byStatus := func(status FindingStatus) []string {
				var paths []string

				for _, f := range got.Findings {
					if f.Status == status {
						paths = append(paths, f.Path)
					}
				}

				sort.Strings(paths)

				return paths
			}

			sortedCopy := func(in []string) []string {
				out := append([]string(nil), in...)
				sort.Strings(out)

				return out
			}

			if diff := cmp.Diff(sortedCopy(tc.wantFiles), sortedCopy(gotFiles)); diff != "" {
				t.Errorf("Discover() testsuites: -want, +got:\n%s", diff)
			}

			if diff := cmp.Diff(sortedCopy(tc.wantWarnPaths), byStatus(FindingWarning)); diff != "" {
				t.Errorf("Discover() warnings: -want, +got:\n%s", diff)
			}

			if diff := cmp.Diff(sortedCopy(tc.wantUnknownPaths), byStatus(FindingUnknown)); diff != "" {
				t.Errorf("Discover() unknown: -want, +got:\n%s", diff)
			}
		})
	}
}

// unreadableFs is a filesystem that cannot open some of its paths.
type unreadableFs struct {
	afero.Fs

	unreadable map[string]bool
}

func (f unreadableFs) Open(name string) (afero.File, error) {
	if f.unreadable[name] {
		return nil, &os.PathError{Op: "open", Path: name, Err: os.ErrPermission}
	}

	return f.Fs.Open(name)
}

func TestDiscoverUnreadable(t *testing.T) {
	mem := afero.NewMemMapFs()
	_ = afero.WriteFile(mem, "tests/ok.yaml", []byte(validCompositionTestYAML), 0o644)
	_ = afero.WriteFile(mem, "tests/secret.yaml", []byte(validCompositionTestYAML), 0o644)
	_ = afero.WriteFile(mem, "tests/locked/a.yaml", []byte(validCompositionTestYAML), 0o644)
	_ = afero.WriteFile(mem, "tests/zz.yaml", []byte(validCompositionTestYAML), 0o644)

	fs := unreadableFs{Fs: mem, unreadable: map[string]bool{
		"tests/secret.yaml": true,
		"tests/locked":      true,
	}}

	got, err := Discover(fs, []string{"tests"}, options.Options{Recursive: true})
	if err != nil {
		t.Fatalf("Discover(): an unreadable file or directory must not abort the discovery, got %v", err)
	}

	type found struct {
		Path    string
		Status  FindingStatus
		Message string
	}

	gotFindings := make([]found, 0, len(got.Findings))

	for _, f := range got.Findings {
		msg := ""
		if len(f.Messages) > 0 {
			msg = f.Messages[0]
		}

		gotFindings = append(gotFindings, found{Path: f.Path, Status: f.Status, Message: msg})
	}

	want := []found{
		{Path: "tests/locked", Status: FindingWarning, Message: "cannot read directory: open tests/locked: permission denied"},
		{Path: "tests/ok.yaml", Status: FindingLoaded},
		{Path: "tests/secret.yaml", Status: FindingWarning, Message: `failed to read file "tests/secret.yaml": open tests/secret.yaml: permission denied`},
		{Path: "tests/zz.yaml", Status: FindingLoaded},
	}

	if diff := cmp.Diff(want, gotFindings); diff != "" {
		t.Errorf("Discover(): -want, +got:\n%s", diff)
	}
}
