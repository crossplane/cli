//go:build integration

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

package test_test

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/crossplane/cli/v2/internal/testutils/integration/clitest"
	"github.com/crossplane/cli/v2/internal/testutils/integration/testharness"
)

// TestLintTargets is about how the targets are found and read: files, directories,
// standard input, and what is not there, or cannot be read.
func TestLintTargets(t *testing.T) {
	type want struct {
		code   int
		stderr []string
		suites []suite
	}

	cases := map[string]struct {
		reason string
		files  map[string]string
		args   []string
		want   want
	}{
		"File": {
			reason: "A file with a test suite is linted, and is valid.",
			files:  map[string]string{"a.yaml": testharness.CompositionTest("a", testharness.ValidComposition)},
			args:   []string{"a.yaml"},
			want:   want{suites: []suite{passed("a.yaml", "CompositionTest", "a", "first")}},
		},
		"YmlExtension": {
			reason: "A file with the extension .yml is found in a directory, as .yaml is.",
			files:  map[string]string{"tests/a.yml": testharness.CompositionTest("a", testharness.ValidComposition)},
			args:   []string{"tests"},
			want:   want{suites: []suite{passed("tests/a.yml", "CompositionTest", "a", "first")}},
		},
		"UppercaseExtensionIsNotFound": {
			reason: "The extension is case sensitive, as in crossplane resource validate: A.YAML is not found in a directory.",
			files:  map[string]string{"tests/A.YAML": testharness.CompositionTest("a", testharness.ValidComposition)},
			args:   []string{"tests"},
			want:   want{code: 3, stderr: []string{"no test suite was validated"}, suites: []suite{unknown("tests", "no YAML files found")}},
		},
		"FilesOfADirectoryInOrder": {
			reason: "The files of a directory are linted in the order of their names, and other files are not.",
			files: map[string]string{
				"tests/b.yaml":   testharness.CompositionTest("b", testharness.ValidComposition),
				"tests/a.yaml":   testharness.CompositionTest("a", testharness.ValidComposition),
				"tests/notes.md": "not YAML",
			},
			args: []string{"tests"},
			want: want{suites: []suite{
				passed("tests/a.yaml", "CompositionTest", "a", "first"),
				passed("tests/b.yaml", "CompositionTest", "b", "first"),
			}},
		},
		"SubdirectoriesAreNotSearched": {
			reason: "A directory is not searched recursively: the fixtures of the tests are usually in its subdirectories.",
			files: map[string]string{
				"tests/a.yaml":          testharness.CompositionTest("a", testharness.ValidComposition),
				"tests/fixtures/b.yaml": testharness.Deployment,
			},
			args: []string{"tests"},
			want: want{suites: []suite{passed("tests/a.yaml", "CompositionTest", "a", "first")}},
		},
		"SubdirectoriesAreSearchedWithRecursive": {
			reason: "With --recursive its subdirectories are searched, and what is in them that is not a test suite is unknown.",
			files: map[string]string{
				"tests/a.yaml":          testharness.CompositionTest("a", testharness.ValidComposition),
				"tests/fixtures/b.yaml": testharness.Deployment,
			},
			args: []string{"-r", "tests"},
			want: want{suites: []suite{
				passed("tests/a.yaml", "CompositionTest", "a", "first"),
				notASuite("tests/fixtures/b.yaml", "Deployment", "workload"),
			}},
		},
		"DirectoryWithoutYAMLFiles": {
			reason: "A directory with no YAML files is unknown, and says so.",
			files:  map[string]string{"tests/notes.md": "text"},
			args:   []string{"tests"},
			want:   want{code: 3, stderr: []string{"no test suite was validated"}, suites: []suite{unknown("tests", "no YAML files found")}},
		},
		"DirectoryWhoseYAMLFilesAreInSubdirectories": {
			reason: "A directory whose YAML files are in its subdirectories says that they are searched only with --recursive.",
			files:  map[string]string{"tests/sub/a.yaml": testharness.CompositionTest("a", testharness.ValidComposition)},
			args:   []string{"tests"},
			want: want{code: 3, stderr: []string{"no test suite was validated"}, suites: []suite{
				unknown("tests", "no YAML files found", "subdirectories are searched only with --recursive"),
			}},
		},
		"EmptyFile": {
			reason: "A file with no content is unknown, and says that it is empty.",
			files:  map[string]string{"a.yaml": ""},
			args:   []string{"a.yaml"},
			want:   want{code: 3, stderr: []string{"no test suite was validated"}, suites: []suite{unknown("a.yaml", "no content")}},
		},
		"MissingTarget": {
			reason: "A target that does not exist is a mistake of the command line: the command fails with the error of the system, and lints nothing.",
			args:   []string{"missing.yaml"},
			want:   want{code: 1, stderr: []string{"cannot access input source", "stat missing.yaml: no such file or directory"}},
		},
		"MissingTargetStopsTheRun": {
			reason: "A target that does not exist stops the run before the targets that come before it are linted too.",
			files:  map[string]string{"a.yaml": testharness.CompositionTest("a", testharness.ValidComposition), "b.yaml": testharness.CompositionTest("b", testharness.ValidComposition)},
			args:   []string{"a.yaml", "missing.yaml", "b.yaml"},
			want:   want{code: 1, stderr: []string{"stat missing.yaml: no such file or directory"}},
		},
		"TargetsInTheOrderGiven": {
			reason: "The results are in the order of the targets, and not of their names.",
			files:  map[string]string{"a.yaml": testharness.CompositionTest("a", testharness.ValidComposition), "b.yaml": testharness.CompositionTest("b", testharness.ValidComposition)},
			args:   []string{"b.yaml", "a.yaml"},
			want: want{suites: []suite{
				passed("b.yaml", "CompositionTest", "b", "first"),
				passed("a.yaml", "CompositionTest", "a", "first"),
			}},
		},
		"SameFileTwice": {
			reason: "A file given twice is linted twice: it is allowed, and each time is a result.",
			files:  map[string]string{"a.yaml": testharness.CompositionTest("a", testharness.ValidComposition)},
			args:   []string{"a.yaml", "a.yaml"},
			want: want{suites: []suite{
				passed("a.yaml", "CompositionTest", "a", "first"),
				passed("a.yaml", "CompositionTest", "a", "first"),
			}},
		},
		"SeveralDocumentsInAFile": {
			reason: "Each document of a file has its result, in order, whatever it is.",
			files: map[string]string{
				"a.yaml": testharness.CompositionTest("a", testharness.ValidComposition) + "---\n" + testharness.Deployment + "---\n" + testharness.OperationTest("b", testharness.ValidOperation),
			},
			args: []string{"a.yaml"},
			want: want{suites: []suite{
				passed("a.yaml", "CompositionTest", "a", "first"),
				notASuite("a.yaml", "Deployment", "workload"),
				passed("a.yaml", "OperationTest", "b", "first"),
			}},
		},
		"NoTargets": {
			reason: "Without a target the command line is wrong, and the exit status is the usage error.",
			want:   want{code: 80, stderr: []string{"<targets>"}},
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			testharness.Tree(t, tc.files)

			if len(tc.want.suites) == 0 && tc.want.code != 0 {
				res := lint(t, tc.args...)
				clitest.AssertExit(t, tc.reason, res, tc.want.code, tc.want.stderr...)

				// A fatal target stops the run before any report: nothing is written to standard
				// output, not even for the targets that come before it.
				if res.Stdout != "" {
					t.Errorf("%s\nstandard output is expected to be empty, got:\n%s", tc.reason, res.Stdout)
				}

				return
			}

			res, r := lintJSON(t, tc.args...)
			clitest.AssertExit(t, tc.reason, res, tc.want.code, tc.want.stderr...)
			assertSuites(t, tc.reason, r, tc.want.suites)
		})
	}
}

// TestLintTargetsOfTheSystem is about the targets that the file system makes
// unreadable, which not every system can make.
func TestLintTargetsOfTheSystem(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("env: symbolic links and permissions need a system that has them")
	}

	t.Run("DanglingSymlink", func(t *testing.T) {
		dir := testharness.Tree(t, map[string]string{"a.yaml": testharness.CompositionTest("a", testharness.ValidComposition)})

		if err := os.Symlink(filepath.Join(dir, "nothing.yaml"), filepath.Join(dir, "link.yaml")); err != nil {
			t.Fatalf("cannot create the symbolic link: %v", err)
		}

		res := lint(t, "link.yaml", "a.yaml")

		clitest.AssertExit(t, "A symbolic link that points nowhere is a target that does not exist: the command fails.", res, 1,
			"stat link.yaml: no such file or directory")
	})

	t.Run("UnreadableFile", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("env: root reads a file whatever its permissions are")
		}

		dir := testharness.Tree(t, map[string]string{"a.yaml": testharness.CompositionTest("a", testharness.ValidComposition), "b.yaml": testharness.CompositionTest("b", testharness.ValidComposition)})

		if err := os.Chmod(filepath.Join(dir, "a.yaml"), 0); err != nil {
			t.Fatalf("cannot remove the permissions of the file: %v", err)
		}

		res := lint(t, "a.yaml", "b.yaml")

		clitest.AssertExit(t, "A target that cannot be opened is a mistake of the command line: the command fails, and lints nothing.", res, 1,
			"open a.yaml: permission denied")
	})

	t.Run("UnreadableFileInADirectory", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("env: root reads a file whatever its permissions are")
		}

		dir := testharness.Tree(t, map[string]string{
			"tests/a.yaml": testharness.CompositionTest("a", testharness.ValidComposition),
			"tests/b.yaml": testharness.CompositionTest("b", testharness.ValidComposition),
		})

		if err := os.Chmod(filepath.Join(dir, "tests", "a.yaml"), 0); err != nil {
			t.Fatalf("cannot remove the permissions of the file: %v", err)
		}

		res, r := lintJSON(t, "tests")

		clitest.AssertExit(t, "A file that cannot be opened inside a directory is data: a warning, and does not fail the command.", res, 0)
		assertSuites(t, "The file is a warning with the error of the system, and the other is linted.", r, []suite{
			warning("tests/a.yaml", "", "", "cannot read: open tests/a.yaml: permission denied"),
			passed("tests/b.yaml", "CompositionTest", "b", "first"),
		})
	})
}

// TestLintStandardInput is about the target -, which is the standard input.
func TestLintStandardInput(t *testing.T) {
	cases := map[string]struct {
		reason string
		stdin  string
		code   int
		want   []suite
	}{
		"TestSuite": {
			reason: "A test suite on the standard input is linted, and is named by -.",
			stdin:  testharness.CompositionTest("a", testharness.ValidComposition),
			want:   []suite{passed("-", "CompositionTest", "a", "first")},
		},
		"SeveralDocuments": {
			reason: "Each document on the standard input has its result, as in a file.",
			stdin:  testharness.CompositionTest("a", testharness.ValidComposition) + "---\n" + testharness.Deployment,
			want: []suite{
				passed("-", "CompositionTest", "a", "first"),
				notASuite("-", "Deployment", "workload"),
			},
		},
		"Empty": {
			reason: "Empty standard input has no content, and is unknown.",
			stdin:  "",
			code:   3,
			want:   []suite{unknown("-", "no content")},
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			testharness.Tree(t, nil)

			res := lintWithStdin(t, tc.stdin, "-o", "json", "-")
			if tc.code == 0 {
				clitest.AssertExit(t, tc.reason, res, 0)
			} else {
				clitest.AssertExit(t, tc.reason, res, tc.code, "no test suite was validated")
			}
			assertSuites(t, tc.reason, decode(t, res), tc.want)
		})
	}
}
