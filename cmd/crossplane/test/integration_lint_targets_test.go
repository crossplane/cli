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
			want:   want{suites: []suite{unknown("tests", "no YAML files found")}},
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
			want:   want{suites: []suite{unknown("tests", "no YAML files found")}},
		},
		"DirectoryWhoseYAMLFilesAreInSubdirectories": {
			reason: "A directory whose YAML files are in its subdirectories says that they are searched only with --recursive.",
			files:  map[string]string{"tests/sub/a.yaml": testharness.CompositionTest("a", testharness.ValidComposition)},
			args:   []string{"tests"},
			want: want{suites: []suite{
				unknown("tests", "no YAML files found", "subdirectories are searched only with --recursive"),
			}},
		},
		"EmptyFile": {
			reason: "A file with no content is unknown, and says that it is empty.",
			files:  map[string]string{"a.yaml": ""},
			args:   []string{"a.yaml"},
			want:   want{suites: []suite{unknown("a.yaml", "empty file")}},
		},
		"MissingTarget": {
			reason: "A target that does not exist is a warning with the error of the system, and does not fail the command.",
			args:   []string{"missing.yaml"},
			want: want{suites: []suite{
				warning("missing.yaml", "", "", "cannot read: stat missing.yaml: no such file or directory"),
			}},
		},
		"MissingTargetDoesNotStopTheOthers": {
			reason: "A target that cannot be read does not stop the targets after it, or before it.",
			files:  map[string]string{"a.yaml": testharness.CompositionTest("a", testharness.ValidComposition), "b.yaml": testharness.CompositionTest("b", testharness.ValidComposition)},
			args:   []string{"a.yaml", "missing.yaml", "b.yaml"},
			want: want{suites: []suite{
				passed("a.yaml", "CompositionTest", "a", "first"),
				warning("missing.yaml", "", "", "cannot read: stat missing.yaml: no such file or directory"),
				passed("b.yaml", "CompositionTest", "b", "first"),
			}},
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

			if len(tc.want.suites) == 0 && tc.want.code == 80 {
				res := lint(t, tc.args...)
				clitest.AssertExit(t, tc.reason, res, tc.want.code, tc.want.stderr...)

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

		res, r := lintJSON(t, "link.yaml", "a.yaml")

		clitest.AssertExit(t, "A symbolic link that points nowhere is a target that cannot be read.", res, 0)
		assertSuites(t, "The target after it is still linted.", r, []suite{
			warning("link.yaml", "", "", "cannot read: stat link.yaml: no such file or directory"),
			passed("a.yaml", "CompositionTest", "a", "first"),
		})
	})

	t.Run("UnreadableFile", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("env: root reads a file whatever its permissions are")
		}

		dir := testharness.Tree(t, map[string]string{"a.yaml": testharness.CompositionTest("a", testharness.ValidComposition), "b.yaml": testharness.CompositionTest("b", testharness.ValidComposition)})

		if err := os.Chmod(filepath.Join(dir, "a.yaml"), 0); err != nil {
			t.Fatalf("cannot remove the permissions of the file: %v", err)
		}

		res, r := lintJSON(t, "a.yaml", "b.yaml")

		clitest.AssertExit(t, "A file that cannot be opened is a warning, and does not fail the command.", res, 0)
		assertSuites(t, "The file is a warning with the error of the system, and the other is linted.", r, []suite{
			warning("a.yaml", "", "", "cannot read: open a.yaml: permission denied"),
			passed("b.yaml", "CompositionTest", "b", "first"),
		})
	})
}

// TestLintStandardInput is about the target -, which is the standard input.
func TestLintStandardInput(t *testing.T) {
	cases := map[string]struct {
		reason string
		stdin  string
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
			reason: "Empty standard input is unknown, and says that it is the input and not a file.",
			stdin:  "",
			want:   []suite{unknown("-", "empty input")},
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			testharness.Tree(t, nil)

			res := lintWithStdin(t, tc.stdin, "-o", "json", "-")
			clitest.AssertExit(t, tc.reason, res, 0)
			assertSuites(t, tc.reason, decode(t, res), tc.want)
		})
	}
}
