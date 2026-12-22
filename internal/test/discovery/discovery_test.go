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
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/crossplane/cli/v2/cluster"
	"github.com/crossplane/cli/v2/internal/test/results"
	"github.com/crossplane/cli/v2/pkg/load"
	"github.com/crossplane/cli/v2/pkg/validate"
)

// A summary is what a test looks at in a finding.
type summary struct {
	// Suite is whether the finding has the test suite, which is what makes it one.
	Suite   bool
	Source  string
	Kind    string
	Name    string
	Status  string
	Reasons []string
	Errors  []errorSummary
	Cases   []caseSummary
}

type caseSummary struct {
	Name   string
	Status string
	Errors []errorSummary
}

// An errorSummary is the field of an error and its type, such as a schema error or
// a CEL rule, and not the message.
type errorSummary struct {
	Field string
	Type  validate.FieldErrorType
}

func summarizeErrors(errs []validate.FieldValidationError) []errorSummary {
	if len(errs) == 0 {
		return nil
	}

	out := make([]errorSummary, 0, len(errs))

	for _, e := range errs {
		out = append(out, errorSummary{Field: e.Field, Type: e.Type})
	}

	return out
}

func summarize(findings []Finding) []summary {
	out := make([]summary, 0, len(findings))

	for _, f := range findings {
		s := summary{
			Suite:   f.Suite != nil,
			Source:  f.Result.Source,
			Kind:    f.Result.Kind,
			Name:    f.Result.Name,
			Status:  string(f.Result.Status),
			Reasons: f.Result.Reasons,
		}

		s.Errors = summarizeErrors(f.Result.Errors)

		for _, c := range f.Result.TestCases {
			s.Cases = append(s.Cases, caseSummary{Name: c.Name, Status: string(c.Status), Errors: summarizeErrors(c.Errors)})
		}

		out = append(out, s)
	}

	return out
}

func TestDiscover(t *testing.T) {
	const (
		valid = `apiVersion: test.crossplane.io/v1alpha1
kind: CompositionTest
metadata:
  name: ok
spec:
  tests:
  - name: first
    inputs:
      xr: {path: xr.yaml}
      composition: {path: composition.yaml}
`
		noName = `apiVersion: test.crossplane.io/v1alpha1
kind: CompositionTest
metadata:
  name: bad
spec:
  tests:
  - name: first
    inputs:
      xr: {path: xr.yaml}
      composition: {path: composition.yaml}
  - inputs:
      xr: {path: xr.yaml}
      composition: {path: composition.yaml}
`
		noTests = `apiVersion: test.crossplane.io/v1alpha1
kind: CompositionTest
metadata:
  name: empty
spec:
  tests: []
`
		deployment = `apiVersion: apps/v1
kind: Deployment
metadata:
  name: workload
`
		typo = `apiVersion: test.crossplane.io/v1alpha1
kind: COmpositionTest
metadata:
  name: typo
`
		unknownField = `apiVersion: test.crossplane.io/v1alpha1
kind: CompositionTest
metadata:
  name: typo
spec:
  testz: []
  tests:
  - name: first
    inputs:
      xr: {path: xr.yaml}
      composition: {path: composition.yaml}
`
		noKind         = "apiVersion: v1\nname: x\n"
		undecodable    = "apiVersion: v1\nkind: 5\nmetadata:\n  name: x\n"
		validOperation = `apiVersion: test.crossplane.io/v1alpha1
kind: OperationTest
metadata:
  name: op
spec:
  tests:
  - name: first
    inputs:
      operation: {path: operation.yaml}
`
		noOperation = `apiVersion: test.crossplane.io/v1alpha1
kind: OperationTest
metadata:
  name: op
spec:
  tests:
  - name: first
    inputs:
      functions: {path: functions.yaml}
`
		noOperationTests = `apiVersion: test.crossplane.io/v1alpha1
kind: OperationTest
metadata:
  name: op
spec:
  tests: []
`
		blankOperationName = `apiVersion: test.crossplane.io/v1alpha1
kind: OperationTest
metadata:
  name: op
spec:
  tests:
  - name: "  "
    inputs:
      operation: {path: operation.yaml}
  - inputs:
      operation: {path: operation.yaml}
`
		brokenSuite = "apiVersion: test.crossplane.io/v1alpha1\nkind: CompositionTest\nspec: [\n"
		helm        = "name: {{ .Release.Name }}\n"
		list        = "- a\n- b\n"
		composition = `apiVersion: apiextensions.crossplane.io/v1
kind: Composition
metadata:
  name: comp
spec:
  compositeTypeRef:
    apiVersion: example.org/v1
    kind: XExample
  mode: Pipeline
  pipeline:
  - step: one
    functionRef:
      name: function-one
    input:
      apiVersion: example.org/v1
      kind: Input
      metadata:
        name: input
`
	)

	doc := func(source, raw string) load.Document {
		return load.Document{Source: source, StartLine: 1, Raw: []byte(raw)}
	}

	cases := map[string]struct {
		reason string
		docs   []load.Document
		want   []summary
	}{
		"ValidTestSuite": {
			reason: "A valid test suite is a finding with the test suite, and valid test cases.",
			docs:   []load.Document{doc("a.yaml", valid)},
			want: []summary{{
				Suite: true, Source: "a.yaml", Kind: "CompositionTest", Name: "ok", Status: "valid",
				Cases: []caseSummary{{Name: "first", Status: "valid"}},
			}},
		},
		"ErrorOfATestCase": {
			reason: "An error in spec.tests[N] is an error of that test case, and only that test case is invalid.",
			docs:   []load.Document{doc("a.yaml", noName)},
			want: []summary{{
				Suite: true, Source: "a.yaml", Kind: "CompositionTest", Name: "bad", Status: "invalid",
				Cases: []caseSummary{
					{Name: "first", Status: "valid"},
					{Name: "", Status: "invalid", Errors: []errorSummary{{Field: "spec.tests[1].name", Type: validate.FieldErrorTypeSchema}}},
				},
			}},
		},
		"NameThatIsNotAString": {
			reason: "A name that is not a string is shown as it is written, and not as a test case with no name.",
			docs: []load.Document{doc("a.yaml", `apiVersion: test.crossplane.io/v1alpha1
kind: CompositionTest
metadata:
  name: bad
spec:
  tests:
  - name: 5
    inputs:
      xr: {path: a}
      composition: {path: b}
`)},
			want: []summary{{
				Suite: true, Source: "a.yaml", Kind: "CompositionTest", Name: "bad", Status: "invalid",
				Cases: []caseSummary{{Name: "5", Status: "invalid", Errors: []errorSummary{{Field: "spec.tests[0].name", Type: validate.FieldErrorTypeSchema}, {Field: "spec.tests[0].name", Type: validate.FieldErrorTypeCEL}}}},
			}},
		},
		"UnknownField": {
			reason: "A field that the test suite does not have is an error of the type unknownField.",
			docs:   []load.Document{doc("a.yaml", unknownField)},
			want: []summary{{
				Suite: true, Source: "a.yaml", Kind: "CompositionTest", Name: "typo", Status: "invalid",
				Errors: []errorSummary{{Field: "spec.testz", Type: validate.FieldErrorTypeUnknownField}},
				Cases:  []caseSummary{{Name: "first", Status: "valid"}},
			}},
		},
		"DuplicateTestCaseNames": {
			reason: "A test case with the name of an earlier one is an error of that test case, and the first is valid, so that a failure names its test case.",
			docs: []load.Document{doc("a.yaml", `apiVersion: test.crossplane.io/v1alpha1
kind: CompositionTest
metadata:
  name: dup
spec:
  tests:
  - name: same
    inputs: {xr: {path: a}, composition: {path: b}}
  - name: other
    inputs: {xr: {path: a}, composition: {path: b}}
  - name: same
    inputs: {xr: {path: a}, composition: {path: b}}
`)},
			want: []summary{{
				Suite: true, Source: "a.yaml", Kind: "CompositionTest", Name: "dup", Status: "invalid",
				Cases: []caseSummary{
					{Name: "same", Status: "valid"},
					{Name: "other", Status: "valid"},
					{Name: "same", Status: "invalid", Errors: []errorSummary{{Field: "spec.tests[2].name", Type: FieldErrorTypeDuplicateName}}},
				},
			}},
		},
		"DuplicateOperationTestCaseNames": {
			reason: "The same is an error of an OperationTest.",
			docs: []load.Document{doc("op.yaml", `apiVersion: test.crossplane.io/v1alpha1
kind: OperationTest
metadata:
  name: dup
spec:
  tests:
  - name: same
    inputs: {operation: {path: o}}
  - name: same
    inputs: {operation: {path: o}}
`)},
			want: []summary{{
				Suite: true, Source: "op.yaml", Kind: "OperationTest", Name: "dup", Status: "invalid",
				Cases: []caseSummary{
					{Name: "same", Status: "valid"},
					{Name: "same", Status: "invalid", Errors: []errorSummary{{Field: "spec.tests[1].name", Type: FieldErrorTypeDuplicateName}}},
				},
			}},
		},
		"UnnamedTestCasesAreNotDuplicates": {
			reason: "Test cases with no name, or a blank name, or one that is not a string, are each an error of their own, and are not the same name twice.",
			docs: []load.Document{doc("a.yaml", `apiVersion: test.crossplane.io/v1alpha1
kind: CompositionTest
metadata:
  name: unnamed
spec:
  tests:
  - inputs: {xr: {path: a}, composition: {path: b}}
  - inputs: {xr: {path: a}, composition: {path: b}}
  - name: " "
    inputs: {xr: {path: a}, composition: {path: b}}
  - name: " "
    inputs: {xr: {path: a}, composition: {path: b}}
`)},
			want: []summary{{
				Suite: true, Source: "a.yaml", Kind: "CompositionTest", Name: "unnamed", Status: "invalid",
				Cases: []caseSummary{
					{Name: "", Status: "invalid", Errors: []errorSummary{{Field: "spec.tests[0].name", Type: validate.FieldErrorTypeSchema}}},
					{Name: "", Status: "invalid", Errors: []errorSummary{{Field: "spec.tests[1].name", Type: validate.FieldErrorTypeSchema}}},
					{Name: " ", Status: "invalid", Errors: []errorSummary{{Field: "spec.tests[2].name", Type: validate.FieldErrorTypeCEL}}},
					{Name: " ", Status: "invalid", Errors: []errorSummary{{Field: "spec.tests[3].name", Type: validate.FieldErrorTypeCEL}}},
				},
			}},
		},
		"ValidOperationTest": {
			reason: "A valid OperationTest is a finding with the test suite, as a CompositionTest is.",
			docs:   []load.Document{doc("op.yaml", validOperation)},
			want: []summary{{
				Suite: true, Source: "op.yaml", Kind: "OperationTest", Name: "op", Status: "valid",
				Cases: []caseSummary{{Name: "first", Status: "valid"}},
			}},
		},
		"OperationTestWithoutAnOperation": {
			reason: "The operation is the one input that an OperationTest requires, and its absence is an error of the test case.",
			docs:   []load.Document{doc("op.yaml", noOperation)},
			want: []summary{{
				Suite: true, Source: "op.yaml", Kind: "OperationTest", Name: "op", Status: "invalid",
				Cases: []caseSummary{{Name: "first", Status: "invalid", Errors: []errorSummary{{Field: "spec.tests[0].inputs.operation", Type: validate.FieldErrorTypeSchema}}}},
			}},
		},
		"OperationTestWithoutTests": {
			reason: "An OperationTest with no test cases is an error of the test suite.",
			docs:   []load.Document{doc("op.yaml", noOperationTests)},
			want: []summary{{
				Suite: true, Source: "op.yaml", Kind: "OperationTest", Name: "op", Status: "invalid",
				Errors: []errorSummary{{Field: "spec.tests", Type: validate.FieldErrorTypeSchema}},
			}},
		},
		"OperationTestBlankAndMissingNames": {
			reason: "A blank name and a missing name are errors of their test cases, and not of the other.",
			docs:   []load.Document{doc("op.yaml", blankOperationName)},
			want: []summary{{
				Suite: true, Source: "op.yaml", Kind: "OperationTest", Name: "op", Status: "invalid",
				Cases: []caseSummary{
					{Name: "  ", Status: "invalid", Errors: []errorSummary{{Field: "spec.tests[0].name", Type: validate.FieldErrorTypeCEL}}},
					{Name: "", Status: "invalid", Errors: []errorSummary{{Field: "spec.tests[1].name", Type: validate.FieldErrorTypeSchema}}},
				},
			}},
		},
		"EmptyMapping": {
			reason: "A file of {} has no content, as an empty one.",
			docs:   []load.Document{doc("a.yaml", "{}\n")},
			want: []summary{{
				Source: "a.yaml", Status: "unknown", Reasons: []string{"no content"},
			}},
		},
		"ErrorOfTheTestSuite": {
			reason: "An error that is not in a test case is an error of the test suite.",
			docs:   []load.Document{doc("a.yaml", noTests)},
			want: []summary{{
				Suite: true, Source: "a.yaml", Kind: "CompositionTest", Name: "empty", Status: "invalid",
				Errors: []errorSummary{{Field: "spec.tests", Type: validate.FieldErrorTypeSchema}},
			}},
		},
		"NotATestSuite": {
			reason: "A manifest of another type is unknown, and is not a test suite to run.",
			docs:   []load.Document{doc("a.yaml", deployment)},
			want: []summary{{
				Source: "a.yaml", Kind: "Deployment", Name: "workload", Status: "unknown",
				Reasons: []string{"not a test suite"},
			}},
		},
		"TypoInTheKind": {
			reason: "A manifest with the apiVersion of a test suite and a typo in the kind is a warning, and not a test suite.",
			docs:   []load.Document{doc("a.yaml", typo)},
			want: []summary{{
				Source: "a.yaml", Kind: "COmpositionTest", Name: "typo", Status: "warning",
				Reasons: []string{
					"wrong kind: COmpositionTest",
					`possible test suite: apiVersion is "test.crossplane.io/v1alpha1"`,
					`possible test suite: kind is "COmpositionTest"`,
				},
			}},
		},
		"BrokenYAMLThatDeclaresASuite": {
			reason: "YAML that cannot be parsed and declares a test suite is a warning.",
			docs:   []load.Document{doc("a.yaml", brokenSuite)},
			want: []summary{{
				Source: "a.yaml", Status: "warning",
				Reasons: []string{
					"invalid YAML: yaml: line 3: did not find expected node content",
					`possible test suite: apiVersion is "test.crossplane.io/v1alpha1"`,
					`possible test suite: kind is "CompositionTest"`,
				},
			}},
		},
		"BrokenYAML": {
			reason: "YAML that cannot be parsed and declares nothing, such as a Helm template, is unknown.",
			docs:   []load.Document{doc("a.yaml", helm)},
			want: []summary{{
				Source: "a.yaml", Status: "unknown",
				Reasons: []string{`invalid YAML: yaml: invalid map key: map[interface {}]interface {}{".Release.Name":interface {}(nil)}`},
			}},
		},
		"ListIsNotAManifest": {
			reason: "A list is unknown.",
			docs:   []load.Document{doc("a.yaml", list)},
			want: []summary{{
				Source: "a.yaml", Status: "unknown",
				Reasons: []string{"not a Kubernetes manifest: a list or a single value"},
			}},
		},
		"CompositionIsNotATestSuite": {
			reason: "A Composition is one unknown document: the inputs of its pipeline are not manifests of their own.",
			docs:   []load.Document{doc("a.yaml", composition)},
			want: []summary{{
				Source: "a.yaml", Kind: "Composition", Name: "comp", Status: "unknown",
				Reasons: []string{"not a test suite"},
			}},
		},
		"FileOfOnlyEmptyDocuments": {
			reason: "A file with only empty documents is said to be empty, once.",
			docs:   []load.Document{doc("a.yaml", "# nothing\n"), doc("a.yaml", "\n")},
			want: []summary{{
				Source: "a.yaml", Status: "unknown", Reasons: []string{"no content"},
			}},
		},
		"EmptyFileInOrder": {
			reason: "A file that is empty is said where it is among the documents, and not at the end.",
			docs:   []load.Document{doc("a.yaml", "# nothing\n"), doc("b.yaml", deployment), doc("c.yaml", valid)},
			want: []summary{
				{Source: "a.yaml", Status: "unknown", Reasons: []string{"no content"}},
				{Source: "b.yaml", Kind: "Deployment", Name: "workload", Status: "unknown", Reasons: []string{"not a test suite"}},
				{
					Suite: true, Source: "c.yaml", Kind: "CompositionTest", Name: "ok", Status: "valid",
					Cases: []caseSummary{{Name: "first", Status: "valid"}},
				},
			},
		},
		"EmptyStandardInput": {
			reason: "Empty standard input says so.",
			docs:   []load.Document{doc(load.StdinSource, "")},
			want: []summary{{
				Source: load.StdinSource, Status: "unknown", Reasons: []string{"no content"},
			}},
		},
		"EmptyDocumentNextToADocument": {
			reason: "An empty document in a file that has another one is not said, since the file is not empty.",
			docs:   []load.Document{doc("a.yaml", "# nothing\n"), doc("a.yaml", deployment)},
			want: []summary{{
				Source: "a.yaml", Kind: "Deployment", Name: "workload", Status: "unknown",
				Reasons: []string{"not a test suite"},
			}},
		},
		"MappingWithoutAKind": {
			reason: "A mapping with no kind is unknown, and says what is missing.",
			docs:   []load.Document{doc("a.yaml", noKind)},
			want: []summary{{
				Source: "a.yaml", Status: "unknown", Reasons: []string{"missing kind"},
			}},
		},
		"Undecodable": {
			reason: "A manifest that cannot be decoded is unknown, with the error of the decoder.",
			docs:   []load.Document{doc("a.yaml", undecodable)},
			want: []summary{{
				Source: "a.yaml", Status: "unknown", Reasons: []string{`invalid manifest: cannot parse YAML manifest: error unmarshaling JSON: while decoding JSON: Object 'Kind' is missing in '{"apiVersion":"v1","kind":5,"metadata":{"name":"x"}}'`},
			}},
		},
		"TwoSuitesInAFile": {
			reason: "Each of the suites of a file is a finding of its own, with its own result, and the one that is wrong does not change the other.",
			docs:   []load.Document{doc("a.yaml", valid), {Source: "a.yaml", StartLine: 12, Raw: []byte(noTests)}},
			want: []summary{
				{
					Suite: true, Source: "a.yaml", Kind: "CompositionTest", Name: "ok", Status: "valid",
					Cases: []caseSummary{{Name: "first", Status: "valid"}},
				},
				{
					Suite: true, Source: "a.yaml", Kind: "CompositionTest", Name: "empty", Status: "invalid",
					Errors: []errorSummary{{Field: "spec.tests", Type: validate.FieldErrorTypeSchema}},
				},
			},
		},
		"SuiteThenBrokenDocument": {
			reason: "A suite followed by a document that cannot be parsed in the same file: the suite is valid, and the document is a warning.",
			docs:   []load.Document{doc("a.yaml", valid), {Source: "a.yaml", StartLine: 12, Raw: []byte(brokenSuite)}},
			want: []summary{
				{
					Suite: true, Source: "a.yaml", Kind: "CompositionTest", Name: "ok", Status: "valid",
					Cases: []caseSummary{{Name: "first", Status: "valid"}},
				},
				{
					Source: "a.yaml", Status: "warning",
					Reasons: []string{
						"invalid YAML: yaml: line 14: did not find expected node content",
						`possible test suite: apiVersion is "test.crossplane.io/v1alpha1"`,
						`possible test suite: kind is "CompositionTest"`,
					},
				},
			},
		},
		"SuiteThenNotASuite": {
			reason: "A suite followed by a manifest that is not a suite in the same file: the suite is valid, and the manifest is unknown.",
			docs:   []load.Document{doc("a.yaml", valid), {Source: "a.yaml", StartLine: 12, Raw: []byte(deployment)}},
			want: []summary{
				{
					Suite: true, Source: "a.yaml", Kind: "CompositionTest", Name: "ok", Status: "valid",
					Cases: []caseSummary{{Name: "first", Status: "valid"}},
				},
				{Source: "a.yaml", Kind: "Deployment", Name: "workload", Status: "unknown", Reasons: []string{"not a test suite"}},
			},
		},
		"SourceRepeated": {
			reason: "A source that is given twice is two findings: the results of one do not replace those of the other.",
			docs:   []load.Document{doc("a.yaml", valid), doc("b.yaml", noTests), doc("a.yaml", valid)},
			want: []summary{
				{
					Suite: true, Source: "a.yaml", Kind: "CompositionTest", Name: "ok", Status: "valid",
					Cases: []caseSummary{{Name: "first", Status: "valid"}},
				},
				{
					Suite: true, Source: "b.yaml", Kind: "CompositionTest", Name: "empty", Status: "invalid",
					Errors: []errorSummary{{Field: "spec.tests", Type: validate.FieldErrorTypeSchema}},
				},
				{
					Suite: true, Source: "a.yaml", Kind: "CompositionTest", Name: "ok", Status: "valid",
					Cases: []caseSummary{{Name: "first", Status: "valid"}},
				},
			},
		},
		"UnreadableSource": {
			reason: "A source that could not be read is a warning, with the error.",
			docs:   []load.Document{{Source: "missing.yaml", Err: notFoundError{}}},
			want: []summary{{
				Source: "missing.yaml", Status: "warning", Reasons: []string{"cannot read: no such file"},
			}},
		},
		"InOrder": {
			reason: "The findings are in the order of the documents, whatever each is.",
			docs: []load.Document{
				doc("a.yaml", valid), doc("b.yaml", deployment), doc("c.yaml", noTests), doc("d.yaml", list),
			},
			want: []summary{
				{
					Suite: true, Source: "a.yaml", Kind: "CompositionTest", Name: "ok", Status: "valid",
					Cases: []caseSummary{{Name: "first", Status: "valid"}},
				},
				{Source: "b.yaml", Kind: "Deployment", Name: "workload", Status: "unknown", Reasons: []string{"not a test suite"}},
				{
					Suite: true, Source: "c.yaml", Kind: "CompositionTest", Name: "empty", Status: "invalid",
					Errors: []errorSummary{{Field: "spec.tests", Type: validate.FieldErrorTypeSchema}},
				},
				{Source: "d.yaml", Status: "unknown", Reasons: []string{"not a Kubernetes manifest: a list or a single value"}},
			},
		},
	}

	crds, err := cluster.TestCRDs()
	if err != nil {
		t.Fatalf("cannot get the CRDs of the test API: %v", err)
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			got, err := Discover(t.Context(), tc.docs, crds)
			if err != nil {
				t.Fatalf("%s\nDiscover(...): unexpected error: %v", tc.reason, err)
			}

			for _, f := range got {
				switch f.Result.Status {
				case results.StatusValid, results.StatusInvalid, results.StatusWarning, results.StatusUnknown:
				default:
					t.Errorf("%s\nDiscover(...): a result of %s has the status %q, which is not one of the four, and would be counted nowhere", tc.reason, f.Result.Source, f.Result.Status)
				}
			}

			if diff := cmp.Diff(tc.want, summarize(got)); diff != "" {
				t.Errorf("%s\nDiscover(...): -want, +got:\n%s", tc.reason, diff)
			}
		})
	}
}

// notFoundError is the error of a source that could not be read.
type notFoundError struct{}

func (notFoundError) Error() string { return "no such file" }

// TestErrorMessagesStartWithTheirField pins the format of the messages of validate that
// the text output relies on: the message of an error starts with its field, and the text
// writes the field once. If validate changes it, this fails here, and not as a repeated
// field in the output.
func TestErrorMessagesStartWithTheirField(t *testing.T) {
	const (
		head = "apiVersion: test.crossplane.io/v1alpha1\nkind: CompositionTest\nmetadata:\n  name: a\n"

		// One problem of each place that an error can be in: the test suite, a test case, an input.
		noTests    = head + "spec:\n  tests: []\n"
		noName     = head + "spec:\n  tests:\n  - inputs:\n      xr: {path: a}\n      composition: {path: b}\n"
		noInputs   = head + "spec:\n  tests:\n  - name: a\n"
		bothFields = head + "spec:\n  tests:\n  - name: a\n    inputs:\n      xr: {path: a, raw: {apiVersion: v1, kind: X}}\n      composition: {path: b}\n"
		unknown    = head + "spec:\n  tests:\n  - name: a\n    inputs:\n      xr: {path: a}\n      composition: {path: b}\n      xrdz: {path: c}\n"
	)

	doc := func(raw string) load.Document { return load.Document{Source: "a.yaml", StartLine: 1, Raw: []byte(raw)} }

	crds, err := cluster.TestCRDs()
	if err != nil {
		t.Fatalf("cannot get the CRDs of the test API: %v", err)
	}

	got, err := Discover(t.Context(), []load.Document{doc(noTests), doc(noName), doc(noInputs), doc(bothFields), doc(unknown)}, crds)
	if err != nil {
		t.Fatalf("Discover(...): unexpected error: %v", err)
	}

	var checked int

	for _, f := range got {
		errs := slices.Clone(f.Result.Errors)
		for _, tc := range f.Result.TestCases {
			errs = append(errs, tc.Errors...)
		}

		for _, e := range errs {
			checked++

			if !strings.HasPrefix(e.Message, e.Field+": ") {
				t.Errorf("the message of an error does not start with its field and a colon:\nfield:   %q\nmessage: %q", e.Field, e.Message)
			}
		}
	}

	if checked != 5 {
		t.Errorf("want 5 errors checked, one for each of the cases, got %d", checked)
	}
}
