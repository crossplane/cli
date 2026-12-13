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
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"github.com/crossplane/cli/v2/internal/testutils/integration/clitest"
	"github.com/crossplane/cli/v2/internal/testutils/integration/testharness"
)

// The files of a directory of tests, as a user has it: test suites, and next to them,
// in a subdirectory, the fixtures that they share, which are not test suites. The files
// that the inputs refer to are not there: lint does not read them.
const (
	compositionSuite = `apiVersion: test.crossplane.io/v1alpha1
kind: CompositionTest
metadata:
  name: aws-infrastructure
spec:
  tests:
  - name: with-team
    inputs:
      xr:
        path: xr.yaml
      composition:
        path: composition.yaml
      functions:
        path: functions.yaml
  - name: without-team
    inputs:
      xr:
        path: xr_without_team.yaml
      composition:
        path: composition.yaml
      observedResources:
        path: fixtures/observed-security-group.yaml
`

	inlineSuite = `apiVersion: test.crossplane.io/v1alpha1
kind: CompositionTest
metadata:
  name: aws-infrastructure-inline
spec:
  tests:
  - name: everything-inline
    inputs:
      xr:
        raw:
          apiVersion: aws.example.com/v1
          kind: XAWSInfrastructure
          metadata:
            name: platform-aws
      composition:
        raw:
          apiVersion: apiextensions.crossplane.io/v1
          kind: Composition
          metadata:
            name: aws-infrastructure
          spec:
            compositeTypeRef:
              apiVersion: aws.example.com/v1
              kind: XAWSInfrastructure
            mode: Pipeline
      functions:
        raw:
        - apiVersion: pkg.crossplane.io/v1beta1
          kind: Function
          metadata:
            name: function-auto-ready
  - name: inline-xr-composition-by-path
    inputs:
      xr:
        raw:
          apiVersion: aws.example.com/v1
          kind: XAWSInfrastructure
          metadata:
            name: platform-aws
      composition:
        path: composition.yaml
`

	// A file can hold more than one test suite, of any kind.
	multiSuite = `apiVersion: test.crossplane.io/v1alpha1
kind: CompositionTest
metadata:
  name: multi-composition
spec:
  tests:
  - name: xr
    inputs:
      xr:
        path: xr.yaml
      composition:
        path: composition.yaml
---
apiVersion: test.crossplane.io/v1alpha1
kind: OperationTest
metadata:
  name: multi-operation
spec:
  tests:
  - name: operation
    inputs:
      operation:
        path: operation.yaml
`

	operationSuite = `apiVersion: test.crossplane.io/v1alpha1
kind: OperationTest
metadata:
  name: dummy-operation
spec:
  tests:
  - name: runs-the-pipeline
    inputs:
      operation:
        path: operation.yaml
      functions:
        path: functions.yaml
`

	// A file that is not a manifest, and a manifest of another kind.
	contextFixture  = "# Values that the test cases share. It is not a Kubernetes manifest.\nregion: us-west-2\nteam: devops\n"
	observedFixture = "apiVersion: ec2.aws.upbound.io/v1beta1\nkind: SecurityGroup\nmetadata:\n  name: platform-aws-sg\n"
)

// testsFiles are the files of a directory of tests.
func testsFiles() map[string]string {
	return map[string]string{
		"tests/composition.yaml":                      compositionSuite,
		"tests/inline.yaml":                           inlineSuite,
		"tests/multi.yaml":                            multiSuite,
		"tests/operation.yaml":                        operationSuite,
		"tests/fixtures/context.yaml":                 contextFixture,
		"tests/fixtures/observed-security-group.yaml": observedFixture,
	}
}

// The test suites of the directory, as lint finds them in tests/.
func testsSuites() []suite {
	return []suite{
		passed("tests/composition.yaml", "CompositionTest", "aws-infrastructure", "with-team", "without-team"),
		passed("tests/inline.yaml", "CompositionTest", "aws-infrastructure-inline", "everything-inline", "inline-xr-composition-by-path"),
		passed("tests/multi.yaml", "CompositionTest", "multi-composition", "xr"),
		passed("tests/multi.yaml", "OperationTest", "multi-operation", "operation"),
		passed("tests/operation.yaml", "OperationTest", "dummy-operation", "runs-the-pipeline"),
	}
}

// TestLintDirectory lints a directory of tests as a user would, and is a check of what
// the whole command does with a directory of test suites and the fixtures next to them.
func TestLintDirectory(t *testing.T) {
	cases := map[string]struct {
		reason string
		args   []string
		code   int
		want   []suite
	}{
		"TestsDirectory": {
			reason: "The test suites of the directory are valid; the fixtures in its subdirectory are not searched.",
			args:   []string{"tests"},
			want:   testsSuites(),
		},
		"TrailingSlash": {
			reason: "A slash at the end of the directory does not change the names of the files.",
			args:   []string{"tests/"},
			want:   testsSuites(),
		},
		"RecursiveFindsTheFixtures": {
			reason: "With --recursive the fixtures are found, and are unknown: they are not test suites. They are between the files of the directory, in order.",
			args:   []string{"-r", "tests"},
			want: []suite{
				testsSuites()[0],
				unknown("tests/fixtures/context.yaml", "missing apiVersion", "missing kind"),
				notASuite("tests/fixtures/observed-security-group.yaml", "SecurityGroup", "platform-aws-sg"),
				testsSuites()[1],
				testsSuites()[2],
				testsSuites()[3],
				testsSuites()[4],
			},
		},
		"EachFile": {
			reason: "The files of the directory, one by one, are the same results.",
			args:   []string{"tests/composition.yaml", "tests/inline.yaml", "tests/multi.yaml", "tests/operation.yaml"},
			want:   testsSuites(),
		},
		"AbsolutePath": {
			reason: "The files are named as they are given, and an absolute path is not made relative.",
			args:   []string{"@ROOT@/tests/operation.yaml"},
			want:   []suite{passed("@ROOT@/tests/operation.yaml", "OperationTest", "dummy-operation", "runs-the-pipeline")},
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			dir := testharness.Tree(t, testsFiles())

			args := make([]string, len(tc.args))
			for i, a := range tc.args {
				args[i] = strings.ReplaceAll(a, "@ROOT@", dir)
			}

			want := make([]suite, len(tc.want))
			for i, s := range tc.want {
				s.Source = strings.ReplaceAll(s.Source, "@ROOT@", dir)
				want[i] = s
			}

			res, r := lintJSON(t, args...)

			clitest.AssertExit(t, tc.reason, res, tc.code)
			assertSuites(t, tc.reason, r, want)
		})
	}
}

// TestLintDirectoryWithOtherManifests lints the root of a directory that has more than
// test suites: the manifests that are not test suites are unknown, and the command does
// not fail, unless it is asked to.
func TestLintDirectoryWithOtherManifests(t *testing.T) {
	files := testsFiles()
	files["manifests/deployment.yaml"] = testharness.Deployment
	files["manifests/notes.yaml"] = "just: a note\n"

	testharness.Tree(t, files)

	res, r := lintJSON(t, "-r", ".")

	clitest.AssertExit(t, "Unknown documents do not fail the command by default.", res, 0)

	// The five test suites, and four documents that are not: the two fixtures, the
	// Deployment and the note.
	want := summary{Total: 9, Valid: 5, Unknown: 4}
	want.TestCases.Total, want.TestCases.Valid = 7, 7

	if diff := cmp.Diff(want, r.Summary); diff != "" {
		t.Errorf("the summary: -want, +got:\n%s", diff)
	}

	res, _ = lintJSON(t, "-r", "--error-on-unknown", ".")
	clitest.AssertExit(t, "With --error-on-unknown the documents that are not test suites fail the command.", res, 3, "documents that are not test suites found")
}

// TestLintBrokenDirectory breaks one file of the directory at a time, as its user would by
// mistake, and checks that lint reports that file and nothing else.
func TestLintBrokenDirectory(t *testing.T) {
	cases := map[string]struct {
		reason string
		file   string
		from   string
		to     string
		code   int
		want   []suite // what the file becomes, in the place of its own results
	}{
		"CompositionRemovedFromACase": {
			reason: "A test case that lost its composition is invalid, and the other test case of the file is not.",
			file:   "tests/composition.yaml",
			from:   "      xr:\n        path: xr_without_team.yaml\n      composition:\n        path: composition.yaml\n",
			to:     "      xr:\n        path: xr_without_team.yaml\n",
			code:   2,
			want: []suite{{
				Source: "tests/composition.yaml", Kind: "CompositionTest", Name: "aws-infrastructure", Status: "invalid",
				Cases: []caseView{
					{Name: "with-team", Status: "valid"},
					{Name: "without-team", Status: "invalid", Errors: []string{"spec.tests[1].inputs.composition: Required value"}},
				},
			}},
		},
		"TypoInAnInput": {
			reason: "A typo in the name of an input is an unknown field, and the input that it should be is missing.",
			file:   "tests/operation.yaml",
			from:   "      operation:\n",
			to:     "      operations:\n",
			code:   2,
			want: []suite{{
				Source: "tests/operation.yaml", Kind: "OperationTest", Name: "dummy-operation", Status: "invalid",
				Cases: []caseView{{
					Name: "runs-the-pipeline", Status: "invalid",
					Errors: []string{
						"spec.tests[0].inputs.operation: Required value",
						`spec.tests[0].inputs.operations: Invalid value: "operations": unknown field: "operations"`,
					},
				}},
			}},
		},
		"TypoInTheKindOfADocument": {
			reason: "A typo in the kind of the second document of a file is a warning for it, and the first is valid. A kind that is not the same in any case is not recognized: only the apiVersion tells that it is meant to be a test suite.",
			file:   "tests/multi.yaml",
			from:   "kind: OperationTest\n",
			to:     "kind: OperationTests\n",
			want: []suite{
				passed("tests/multi.yaml", "CompositionTest", "multi-composition", "xr"),
				warning("tests/multi.yaml", "OperationTests", "multi-operation",
					"wrong kind: OperationTests",
					`possible test suite: has the line "apiVersion: test.crossplane.io/v1alpha1"`),
			},
		},
		"RawResourceWithoutKind": {
			reason: "The raw XR of the first test case lost its kind: that test case is invalid, and the second is not.",
			file:   "tests/inline.yaml",
			from:   "          kind: XAWSInfrastructure\n",
			to:     "",
			code:   2,
			want: []suite{{
				Source: "tests/inline.yaml", Kind: "CompositionTest", Name: "aws-infrastructure-inline", Status: "invalid",
				Cases: []caseView{
					{Name: "everything-inline", Status: "invalid", Errors: []string{"spec.tests[0].inputs.xr.raw: Invalid value: must be a Kubernetes object with an apiVersion and a kind"}},
					{Name: "inline-xr-composition-by-path", Status: "valid"},
				},
			}},
		},
		"SameNameTwice": {
			reason: "Two test cases with the same name are allowed: lint does not check the names against each other.",
			file:   "tests/composition.yaml",
			from:   "  - name: without-team\n",
			to:     "  - name: with-team\n",
			want: []suite{
				passed("tests/composition.yaml", "CompositionTest", "aws-infrastructure", "with-team", "with-team"),
			},
		},
		"FileOfAnInputIsGone": {
			reason: "The files of the inputs are not checked, so a path that leads nowhere is not a problem for lint.",
			file:   "tests/composition.yaml",
			from:   "path: xr.yaml\n",
			to:     "path: gone.yaml\n",
			want: []suite{
				passed("tests/composition.yaml", "CompositionTest", "aws-infrastructure", "with-team", "without-team"),
			},
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			testharness.Tree(t, testsFiles())

			baseline, _ := lintJSON(t, "-r", "tests")
			before := view(baselineReport(t, baseline.Stdout))

			files := testsFiles()

			if !strings.Contains(files[tc.file], tc.from) {
				t.Fatalf("the test is wrong: %s does not have the text to replace:\n%s", tc.file, tc.from)
			}

			files[tc.file] = strings.Replace(files[tc.file], tc.from, tc.to, 1)
			testharness.Tree(t, files)

			res, r := lintJSON(t, "-r", "tests")
			clitest.AssertExit(t, tc.reason, res, tc.code, failureMessage(tc.code)...)

			// The file that was broken has what is wanted, and every other file has what it had.
			var mine, others []suite

			for _, s := range view(r) {
				if s.Source == filepath.ToSlash(tc.file) {
					mine = append(mine, s)
				} else {
					others = append(others, s)
				}
			}

			var othersBefore []suite

			for _, s := range before {
				if s.Source != tc.file {
					othersBefore = append(othersBefore, s)
				}
			}

			if diff := cmp.Diff(tc.want, mine, cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("%s\nthe results of %s: -want, +got:\n%s", tc.reason, tc.file, diff)
			}

			if diff := cmp.Diff(othersBefore, others, cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("%s\nthe results of the other files changed: -before, +after:\n%s", tc.reason, diff)
			}
		})
	}
}

// TestLintIsRepeatable runs the same lint again: the output is the same, byte for byte,
// as a tool that compares runs, or a CI that caches, needs.
func TestLintIsRepeatable(t *testing.T) {
	testharness.Tree(t, testsFiles())

	first := lint(t, "-r", ".")

	for range 4 {
		if again := lint(t, "-r", "."); again != first {
			t.Fatalf("two runs of the same command differ:\n-first:\n%s\n+again:\n%s", first.Stdout, again.Stdout)
		}
	}
}

func failureMessage(code int) []string {
	if code == 2 {
		return []string{"could not lint all test suites: some have problems"}
	}

	return nil
}
