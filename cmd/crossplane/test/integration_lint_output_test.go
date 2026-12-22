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
	"encoding/json"
	"slices"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"
	"sigs.k8s.io/yaml"

	"github.com/crossplane/cli/v2/internal/testutils/integration/clitest"
	"github.com/crossplane/cli/v2/internal/testutils/integration/testharness"
)

// mixedFiles has a test suite of each kind of result: valid, invalid (with a test case
// that is unnamed), a warning, and an unknown document.
var mixedFiles = map[string]string{
	"a.yaml": testharness.CompositionTest("ok", testharness.ValidComposition),
	"b.yaml": testharness.CompositionTest("bad", testharness.ValidComposition+"  - inputs:\n      xr:\n        path: xr.yaml\n      composition:\n        path: composition.yaml\n"),
	"c.yaml": "apiVersion: tests.example.org/v1alpha1\nkind: CompositionTest\nmetadata:\n  name: group\n",
	"d.yaml": testharness.Deployment,
}

// TestLintOutputFormats is about the formats of the output (-o): the JSON, which
// is a contract with the tools that read it, and the YAML, which is the same data.
func TestLintOutputFormats(t *testing.T) {
	t.Run("JSONContract", func(t *testing.T) {
		testharness.Tree(t, mixedFiles)

		res := lint(t, "-o", "json", ".")

		var got map[string]any
		if err := json.Unmarshal([]byte(res.Stdout), &got); err != nil {
			t.Fatalf("not JSON: %v", err)
		}

		if diff := cmp.Diff([]string{"resources", "summary"}, sortedKeys(got)); diff != "" {
			t.Errorf("the top level: -want, +got:\n%s", diff)
		}

		summary, _ := got["summary"].(map[string]any)
		if diff := cmp.Diff([]string{"invalid", "testCases", "total", "unknown", "valid", "warnings"}, sortedKeys(summary)); diff != "" {
			t.Errorf("the summary: -want, +got:\n%s", diff)
		}

		testCases, _ := summary["testCases"].(map[string]any)
		if diff := cmp.Diff([]string{"invalid", "total", "valid"}, sortedKeys(testCases)); diff != "" {
			t.Errorf("the summary of the test cases: -want, +got:\n%s", diff)
		}

		resources, _ := got["resources"].([]any)
		if len(resources) != 4 {
			t.Fatalf("want 4 resources, got %d", len(resources))
		}

		// A test suite has its API, kind and name, and its test cases; a warning has its reasons;
		// what is not there is not written as null or empty.
		bad, _ := resources[1].(map[string]any)
		if diff := cmp.Diff([]string{"apiVersion", "kind", "name", "source", "status", "testCases"}, sortedKeys(bad)); diff != "" {
			t.Errorf("an invalid test suite: -want, +got:\n%s", diff)
		}

		warn, _ := resources[2].(map[string]any)
		if diff := cmp.Diff([]string{"apiVersion", "kind", "name", "reasons", "source", "status"}, sortedKeys(warn)); diff != "" {
			t.Errorf("a warning: -want, +got:\n%s", diff)
		}

		cases, _ := bad["testCases"].([]any)
		if len(cases) != 2 {
			t.Fatalf("want 2 test cases in the invalid test suite, got %d", len(cases))
		}

		unnamed, _ := cases[1].(map[string]any)
		if diff := cmp.Diff([]string{"errors", "position", "status"}, sortedKeys(unnamed)); diff != "" {
			t.Errorf("an unnamed test case has no name, and has its position: -want, +got:\n%s", diff)
		}

		errs, _ := unnamed["errors"].([]any)
		if len(errs) != 1 {
			t.Fatalf("want 1 error in the unnamed test case, got %d", len(errs))
		}

		e, _ := errs[0].(map[string]any)
		if diff := cmp.Diff([]string{"field", "message", "type", "value"}, sortedKeys(e)); diff != "" {
			t.Errorf("an error: -want, +got:\n%s", diff)
		}
	})

	t.Run("DuplicateNameIsAnErrorOfTheLaterTestCase", func(t *testing.T) {
		// The same name twice: the schema has no rule for it, so its type is the one that
		// discovery gives, which a tool that reads the JSON can filter on.
		testharness.Tree(t, map[string]string{"a.yaml": testharness.CompositionTest("a", testharness.ValidComposition+testharness.ValidComposition)})

		r := decode(t, lint(t, "-o", "json", "a.yaml"))

		if len(r.Resources) != 1 || len(r.Resources[0].TestCases) != 2 {
			t.Fatalf("want one test suite with two test cases, got %+v", r.Resources)
		}

		cases := r.Resources[0].TestCases

		if cases[0].Status != "valid" || len(cases[0].Errors) != 0 {
			t.Errorf("the first of the test cases is valid, got %+v", cases[0])
		}

		want := []fieldErr{{Type: "duplicateName", Field: "spec.tests[1].name", Message: `spec.tests[1].name: Duplicate value: "first"`}}
		if diff := cmp.Diff(want, cases[1].Errors); diff != "" {
			t.Errorf("the second test case has the name of the first: -want, +got errors:\n%s", diff)
		}
	})

	t.Run("YAMLIsTheSameData", func(t *testing.T) {
		testharness.Tree(t, mixedFiles)

		var fromJSON, fromYAML any
		if err := json.Unmarshal([]byte(lint(t, "-o", "json", ".").Stdout), &fromJSON); err != nil {
			t.Fatalf("not JSON: %v", err)
		}

		if err := yaml.Unmarshal([]byte(lint(t, "-o", "yaml", ".").Stdout), &fromYAML); err != nil {
			t.Fatalf("not YAML: %v", err)
		}

		if diff := cmp.Diff(fromJSON, fromYAML); diff != "" {
			t.Errorf("the YAML is not the data of the JSON: -json, +yaml:\n%s", diff)
		}
	})

	t.Run("NothingToReportIsAnEmptyList", func(t *testing.T) {
		testharness.Tree(t, nil)

		res := lintWithStdin(t, "", "-o", "json", "-")
		r := decode(t, res)

		if len(r.Resources) != 1 || r.Resources[0].Status != "unknown" {
			t.Errorf("empty standard input is one unknown resource, got %+v", r.Resources)
		}
	})

	t.Run("UnknownFormat", func(t *testing.T) {
		testharness.Tree(t, mixedFiles)

		clitest.AssertExit(t, "A format that is not text, json or yaml is a usage error.", lint(t, "-o", "xml", "."), 80, "--output")
	})

	t.Run("ShortFlagIsTheSame", func(t *testing.T) {
		testharness.Tree(t, mixedFiles)

		long := lint(t, "--output", "json", ".")
		short := lint(t, "-o", "json", ".")

		if diff := cmp.Diff(long, short, cmpopts.IgnoreFields(clitest.Result{}, "Err")); diff != "" {
			t.Errorf("-o and --output differ: -long, +short:\n%s", diff)
		}
	})
}

// TestLintText is the literal text: how a user reads the results. The layout is the
// contract, so these are written out, and there are few of them.
func TestLintText(t *testing.T) {
	t.Run("EachKindOfResult", func(t *testing.T) {
		testharness.Tree(t, mixedFiles)

		res := lint(t, ".")

		want := `[✓] a.yaml: CompositionTest/ok
  [✓] first

[x] b.yaml: CompositionTest/bad
  [✓] first
  [x] (unnamed test case 2)
    - name: Required value

[!] c.yaml: CompositionTest/group
  - wrong apiVersion: tests.example.org/v1alpha1
  - possible test suite: kind is "CompositionTest"

[?] d.yaml: Deployment/workload
  - not a test suite

Documents:  4 total, 1 passed, 1 failed, 1 warning, 1 unknown
Test cases: 3 total, 2 passed, 1 failed
`

		clitest.AssertExit(t, "A test suite with problems fails the command.", res, 2, "could not lint all test suites: some have problems")

		if diff := cmp.Diff(want, res.Stdout); diff != "" {
			t.Errorf("the text: -want, +got:\n%s", diff)
		}
	})

	t.Run("StandardInput", func(t *testing.T) {
		testharness.Tree(t, nil)

		res := lintWithStdin(t, testharness.CompositionTest("a", testharness.ValidComposition), "-")

		want := `[✓] -: CompositionTest/a
  [✓] first

Documents:  1 total, 1 passed, 0 failed
Test cases: 1 total, 1 passed, 0 failed
`

		clitest.AssertExit(t, "A valid test suite passes.", res, 0)

		if diff := cmp.Diff(want, res.Stdout); diff != "" {
			t.Errorf("the text: -want, +got:\n%s", diff)
		}
	})
}

func sortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}

	slices.Sort(keys)

	return keys
}
