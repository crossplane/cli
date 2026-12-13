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
	"testing"

	"github.com/crossplane/cli/v2/internal/testutils/integration/clitest"
	"github.com/crossplane/cli/v2/internal/testutils/integration/testharness"
)

// TestLintSchema has a case for each check of the help, in `What it checks`: a test
// suite that fails only that check, and the problem that is reported, in the words of
// the validation. A problem of a test case is in the test case, and the others are in
// the test suite.
func TestLintSchema(t *testing.T) {
	// Two test cases, so that a problem of the second is shown to be the second's
	// only. The first is valid.
	second := func(inputs string) string {
		return testharness.ValidComposition + "  - name: second\n    inputs:\n" + inputs
	}

	const (
		xrAndComposition = "      xr:\n        path: xr.yaml\n      composition:\n        path: composition.yaml\n"
	)

	cases := map[string]struct {
		reason string
		suite  string
		want   suite
	}{
		"NoSpec": {
			reason: "A test suite has a spec.",
			suite:  "apiVersion: test.crossplane.io/v1alpha1\nkind: CompositionTest\nmetadata:\n  name: a\n",
			want: suite{
				Kind: "CompositionTest", Name: "a", Status: "invalid",
				Errors: []string{"spec: Required value"},
			},
		},
		"NoTests": {
			reason: "spec.tests is there.",
			suite:  "apiVersion: test.crossplane.io/v1alpha1\nkind: CompositionTest\nmetadata:\n  name: a\nspec: {}\n",
			want: suite{
				Kind: "CompositionTest", Name: "a", Status: "invalid",
				Errors: []string{"spec.tests: Required value"},
			},
		},
		"TestsIsNotAList": {
			reason: "spec.tests is a list.",
			suite:  "apiVersion: test.crossplane.io/v1alpha1\nkind: CompositionTest\nmetadata:\n  name: a\nspec:\n  tests: string\n",
			want: suite{
				Kind: "CompositionTest", Name: "a", Status: "invalid",
				Errors: []string{`spec.tests: Invalid value: "string": spec.tests in body must be of type array: "string"`},
			},
		},
		"EmptyTests": {
			reason: "There is at least one test case, so an empty suite is invalid, and not a warning: it is a test suite.",
			suite:  "apiVersion: test.crossplane.io/v1alpha1\nkind: CompositionTest\nmetadata:\n  name: a\nspec:\n  tests: []\n",
			want: suite{
				Kind: "CompositionTest", Name: "a", Status: "invalid",
				Errors: []string{"spec.tests: Invalid value: 0: spec.tests in body should have at least 1 items"},
			},
		},
		"NoName": {
			reason: "A test case has a name, and a test case without one is unnamed in the results.",
			suite:  testharness.CompositionTest("a", testharness.ValidComposition+"  - inputs:\n"+xrAndComposition),
			want: suite{
				Kind: "CompositionTest", Name: "a", Status: "invalid",
				Cases: []caseView{
					{Name: "first", Status: "valid"},
					{Name: "", Status: "invalid", Errors: []string{"spec.tests[1].name: Required value"}},
				},
			},
		},
		"BlankName": {
			reason: "The name of a test case is not blank.",
			suite:  testharness.CompositionTest("a", "  - name: '  '\n    inputs:\n"+xrAndComposition),
			want: suite{
				Kind: "CompositionTest", Name: "a", Status: "invalid",
				Cases: []caseView{{Name: "  ", Status: "invalid", Errors: []string{`spec.tests[0].name: Invalid value: "  ": must not be blank`}}},
			},
		},
		"NoInputs": {
			reason: "A test case has inputs.",
			suite:  testharness.CompositionTest("a", testharness.ValidComposition+"  - name: second\n"),
			want: suite{
				Kind: "CompositionTest", Name: "a", Status: "invalid",
				Cases: []caseView{
					{Name: "first", Status: "valid"},
					{Name: "second", Status: "invalid", Errors: []string{"spec.tests[1].inputs: Required value"}},
				},
			},
		},
		"NoXR": {
			reason: "The xr of a CompositionTest is mandatory.",
			suite:  testharness.CompositionTest("a", testharness.ValidComposition+"  - name: second\n    inputs:\n      composition:\n        path: composition.yaml\n"),
			want: suite{
				Kind: "CompositionTest", Name: "a", Status: "invalid",
				Cases: []caseView{
					{Name: "first", Status: "valid"},
					{Name: "second", Status: "invalid", Errors: []string{"spec.tests[1].inputs.xr: Required value"}},
				},
			},
		},
		"NoComposition": {
			reason: "The composition of a CompositionTest is mandatory.",
			suite:  testharness.CompositionTest("a", testharness.ValidComposition+"  - name: second\n    inputs:\n      xr:\n        path: xr.yaml\n"),
			want: suite{
				Kind: "CompositionTest", Name: "a", Status: "invalid",
				Cases: []caseView{
					{Name: "first", Status: "valid"},
					{Name: "second", Status: "invalid", Errors: []string{"spec.tests[1].inputs.composition: Required value"}},
				},
			},
		},
		"FunctionsAreOptional": {
			reason: "The functions are not mandatory, as they are not for crossplane composition render.",
			suite:  testharness.CompositionTest("a", testharness.ValidComposition),
			want:   passed("", "CompositionTest", "a", "first"),
		},
		"NoOperation": {
			reason: "The operation of an OperationTest is mandatory.",
			suite:  testharness.OperationTest("b", testharness.ValidOperation+"  - name: second\n    inputs:\n      functions:\n        path: functions.yaml\n"),
			want: suite{
				Kind: "OperationTest", Name: "b", Status: "invalid",
				Cases: []caseView{
					{Name: "first", Status: "valid"},
					{Name: "second", Status: "invalid", Errors: []string{"spec.tests[1].inputs.operation: Required value"}},
				},
			},
		},
		"RawAndPath": {
			reason: "An input is given by its raw content or by its path, and not by both.",
			suite: testharness.CompositionTest("a", second("      xr:\n        path: xr.yaml\n        raw:\n          apiVersion: example.org/v1\n          kind: X\n"+
				"      composition:\n        path: composition.yaml\n")),
			want: suite{
				Kind: "CompositionTest", Name: "a", Status: "invalid",
				Cases: []caseView{
					{Name: "first", Status: "valid"},
					{Name: "second", Status: "invalid", Errors: []string{"spec.tests[1].inputs.xr: Invalid value: exactly one of raw or path must be set"}},
				},
			},
		},
		"NeitherRawNorPath": {
			reason: "An input with neither raw nor path is not an input.",
			suite:  testharness.CompositionTest("a", second("      xr: {}\n      composition:\n        path: composition.yaml\n")),
			want: suite{
				Kind: "CompositionTest", Name: "a", Status: "invalid",
				Cases: []caseView{
					{Name: "first", Status: "valid"},
					{Name: "second", Status: "invalid", Errors: []string{"spec.tests[1].inputs.xr: Invalid value: exactly one of raw or path must be set"}},
				},
			},
		},
		"BlankPath": {
			reason: "A path is not blank.",
			suite:  testharness.CompositionTest("a", second("      xr:\n        path: '  '\n      composition:\n        path: composition.yaml\n")),
			want: suite{
				Kind: "CompositionTest", Name: "a", Status: "invalid",
				Cases: []caseView{
					{Name: "first", Status: "valid"},
					{Name: "second", Status: "invalid", Errors: []string{`spec.tests[1].inputs.xr.path: Invalid value: "  ": must not be blank`}},
				},
			},
		},
		"RawWithoutKind": {
			reason: "The raw content of a resource is a Kubernetes object, with an apiVersion and a kind.",
			suite: testharness.CompositionTest("a", second("      xr:\n        raw:\n          apiVersion: example.org/v1\n"+
				"      composition:\n        path: composition.yaml\n")),
			want: suite{
				Kind: "CompositionTest", Name: "a", Status: "invalid",
				Cases: []caseView{
					{Name: "first", Status: "valid"},
					{Name: "second", Status: "invalid", Errors: []string{"spec.tests[1].inputs.xr.raw: Invalid value: must be a Kubernetes object with an apiVersion and a kind"}},
				},
			},
		},
		"RawWithoutAPIVersion": {
			reason: "The raw content of a resource needs an apiVersion, as well as a kind.",
			suite: testharness.CompositionTest("a", second("      xr:\n        raw:\n          kind: X\n"+
				"      composition:\n        path: composition.yaml\n")),
			want: suite{
				Kind: "CompositionTest", Name: "a", Status: "invalid",
				Cases: []caseView{
					{Name: "first", Status: "valid"},
					{Name: "second", Status: "invalid", Errors: []string{"spec.tests[1].inputs.xr.raw: Invalid value: must be a Kubernetes object with an apiVersion and a kind"}},
				},
			},
		},
		"RawWithEmptyAPIVersion": {
			reason: "An apiVersion that is empty is not one.",
			suite: testharness.CompositionTest("a", second("      xr:\n        raw:\n          apiVersion: \"\"\n          kind: X\n"+
				"      composition:\n        path: composition.yaml\n")),
			want: suite{
				Kind: "CompositionTest", Name: "a", Status: "invalid",
				Cases: []caseView{
					{Name: "first", Status: "valid"},
					{Name: "second", Status: "invalid", Errors: []string{"spec.tests[1].inputs.xr.raw: Invalid value: must be a Kubernetes object with an apiVersion and a kind"}},
				},
			},
		},
		"RawWithEmptyKind": {
			reason: "A kind that is empty is not one.",
			suite: testharness.CompositionTest("a", second("      xr:\n        raw:\n          apiVersion: example.org/v1\n          kind: \"\"\n"+
				"      composition:\n        path: composition.yaml\n")),
			want: suite{
				Kind: "CompositionTest", Name: "a", Status: "invalid",
				Cases: []caseView{
					{Name: "first", Status: "valid"},
					{Name: "second", Status: "invalid", Errors: []string{"spec.tests[1].inputs.xr.raw: Invalid value: must be a Kubernetes object with an apiVersion and a kind"}},
				},
			},
		},
		"EmptyListOfRaw": {
			reason: "A list in raw is not empty.",
			suite:  testharness.CompositionTest("a", second(xrAndComposition+"      functions:\n        raw: []\n")),
			want: suite{
				Kind: "CompositionTest", Name: "a", Status: "invalid",
				Cases: []caseView{
					{Name: "first", Status: "valid"},
					{Name: "second", Status: "invalid", Errors: []string{"spec.tests[1].inputs.functions.raw: Invalid value: 0: spec.tests[1].inputs.functions.raw in body should have at least 1 items"}},
				},
			},
		},
		"EntryOfRawIsNotAnObject": {
			reason: "Each entry of a list in raw is an object.",
			suite:  testharness.CompositionTest("a", second(xrAndComposition+"      functions:\n        raw:\n        - null\n")),
			want: suite{
				Kind: "CompositionTest", Name: "a", Status: "invalid",
				Cases: []caseView{
					{Name: "first", Status: "valid"},
					{Name: "second", Status: "invalid", Errors: []string{`spec.tests[1].inputs.functions.raw[0]: Invalid value: "null": spec.tests[1].inputs.functions.raw[0] in body must be of type object: "null"`}},
				},
			},
		},
		"UnknownField": {
			reason: "A field that the type does not define is a problem, as a typo in a name would not be noticed otherwise.",
			suite:  testharness.CompositionTest("a", second(xrAndComposition+"      xrdz:\n        path: xrd.yaml\n")),
			want: suite{
				Kind: "CompositionTest", Name: "a", Status: "invalid",
				Cases: []caseView{
					{Name: "first", Status: "valid"},
					{Name: "second", Status: "invalid", Errors: []string{`spec.tests[1].inputs.xrdz: Invalid value: "xrdz": unknown field: "xrdz"`}},
				},
			},
		},
		"NoMetadataName": {
			reason: "A test suite does not need a metadata.name: it is not deployed.",
			suite:  "apiVersion: test.crossplane.io/v1alpha1\nkind: CompositionTest\nspec:\n  tests:\n" + testharness.ValidComposition,
			want:   passed("", "CompositionTest", "", "first"),
		},
		"PathsAreNotChecked": {
			reason: "The files that the inputs refer to are not checked to be there, so a test suite can be linted before them.",
			suite:  testharness.CompositionTest("a", "  - name: first\n    inputs:\n      xr:\n        path: nowhere/xr.yaml\n      composition:\n        path: nowhere/composition.yaml\n"),
			want:   passed("", "CompositionTest", "a", "first"),
		},
		"RawOnlyWithAnySpec": {
			reason: "The raw content of a resource is any Kubernetes object, so its spec and status can have any fields: they are those of the fixture, not of the test API.",
			suite: testharness.CompositionTest("a", "  - name: first\n    inputs:\n      xr:\n        raw:\n          apiVersion: example.org/v1\n          kind: X\n"+
				"          spec:\n            anything: [1, {a: b}]\n          status:\n            ready: true\n"+
				"      composition:\n        path: composition.yaml\n"),
			want: passed("", "CompositionTest", "a", "first"),
		},
		"ValidOperationWithEverything": {
			reason: "An OperationTest with its optional inputs is valid.",
			suite: testharness.OperationTest("b", "  - name: first\n    inputs:\n      operation:\n        path: operation.yaml\n"+
				"      functions:\n        path: functions.yaml\n      requiredResources:\n        path: required.yaml\n"+
				"      functionCredentials:\n        path: credentials.yaml\n"),
			want: passed("", "OperationTest", "b", "first"),
		},
		"ValidCompositionWithEverything": {
			reason: "A CompositionTest with its optional inputs is valid, by path and by raw.",
			suite: testharness.CompositionTest("a", "  - name: first\n    inputs:\n"+xrAndComposition+
				"      functions:\n        path: functions.yaml\n      xrd:\n        path: xrd.yaml\n"+
				"      observedResources:\n        path: observed.yaml\n      requiredResources:\n"+
				"        raw:\n        - apiVersion: v1\n          kind: ConfigMap\n          metadata:\n            name: c\n"+
				"      functionCredentials:\n        path: credentials.yaml\n"),
			want: passed("", "CompositionTest", "a", "first"),
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			testharness.Tree(t, map[string]string{"suite.yaml": tc.suite})

			tc.want.Source = "suite.yaml"

			code := 0
			if tc.want.Status == "invalid" {
				code = 2
			}

			res, r := lintJSON(t, "suite.yaml")

			if code == 0 {
				clitest.AssertExit(t, tc.reason, res, code)
			} else {
				clitest.AssertExit(t, tc.reason, res, code, "could not lint all test suites: some have problems")
			}

			assertSuites(t, tc.reason, r, []suite{tc.want})
		})
	}
}
