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

package output

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"
	"sigs.k8s.io/yaml"

	"github.com/crossplane/cli/v2/internal/test/options"
	"github.com/crossplane/cli/v2/internal/test/results"
	"github.com/crossplane/cli/v2/pkg/load"
	"github.com/crossplane/cli/v2/pkg/validate"
	validateoutput "github.com/crossplane/cli/v2/pkg/validate/output"
)

// mixed has a test suite of each status, and a test case that is invalid.
func mixed() *results.LintResult {
	return results.NewLintResult([]*results.TestSuiteResult{
		{
			Source: "a.yaml", APIVersion: "test.crossplane.io/v1alpha1", Kind: "CompositionTest", Name: "ok",
			Status:    results.StatusValid,
			TestCases: []*results.TestCaseResult{{Position: 1, Name: "first", Status: results.StatusValid}},
		},
		{
			Source: "b.yaml", APIVersion: "test.crossplane.io/v1alpha1", Kind: "CompositionTest", Name: "bad",
			Status: results.StatusInvalid,
			Errors: []validate.FieldValidationError{{Type: "FieldValueInvalid", Field: "spec.tests", Message: "spec.tests: Invalid value: 0: too few"}},
			TestCases: []*results.TestCaseResult{
				{Position: 1, Name: "first", Status: results.StatusValid},
				{
					Position: 2, Status: results.StatusInvalid,
					Errors: []validate.FieldValidationError{{Type: "FieldValueRequired", Field: "spec.tests[1].name", Message: "spec.tests[1].name: Required value"}},
				},
			},
		},
		{
			Source: "c.yaml", Kind: "COmpositionTest", Status: results.StatusWarning,
			Reasons: []string{"wrong kind: COmpositionTest", `possible test suite: kind is "COmpositionTest"`},
		},
		{Source: "d.yaml", Status: results.StatusUnknown, Reasons: []string{"no content"}},
	})
}

func format(t *testing.T, f validateoutput.Format, r *results.LintResult) string {
	t.Helper()

	opts := options.Options{Format: f}

	formatter, err := LintFormatterFor(opts)
	if err != nil {
		t.Fatalf("LintFormatterFor(%q): unexpected error: %v", f, err)
	}

	buf := &bytes.Buffer{}
	if err := formatter.Format(r, buf); err != nil {
		t.Fatalf("Format(...): unexpected error: %v", err)
	}

	return buf.String()
}

func TestLintFormatterFor(t *testing.T) {
	type want struct {
		formatter LintFormatter
		err       error
	}

	cases := map[string]struct {
		reason string
		format validateoutput.Format
		want   want
	}{
		"Empty": {reason: "The empty format is text.", format: "", want: want{formatter: lintTextFormatter{}}},
		"Text":  {reason: "Text is a format.", format: validateoutput.FormatText, want: want{formatter: lintTextFormatter{}}},
		"JSON":  {reason: "JSON is a format.", format: validateoutput.FormatJSON, want: want{formatter: lintJSONFormatter{}}},
		"YAML":  {reason: "YAML is a format.", format: validateoutput.FormatYAML, want: want{formatter: lintYAMLFormatter{}}},
		"Other": {reason: "Any other format is an error.", format: "xml", want: want{err: cmpopts.AnyError}},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			got, err := LintFormatterFor(options.Options{Format: tc.format})
			if diff := cmp.Diff(tc.want.err, err, cmpopts.EquateErrors()); diff != "" {
				t.Errorf("%s\nLintFormatterFor(%q): -want error, +got error:\n%s", tc.reason, tc.format, diff)
			}

			if diff := cmp.Diff(tc.want.formatter, got); diff != "" {
				t.Errorf("%s\nLintFormatterFor(%q): -want, +got:\n%s", tc.reason, tc.format, diff)
			}
		})
	}
}

// structured is what JSON and YAML must say, as data.
const structured = `{
  "summary": {
    "total": 4, "valid": 1, "invalid": 1, "warnings": 1, "unknown": 1,
    "testCases": {"total": 3, "valid": 2, "invalid": 1}
  },
  "resources": [
    {
      "source": "a.yaml", "apiVersion": "test.crossplane.io/v1alpha1", "kind": "CompositionTest", "name": "ok",
      "status": "valid",
      "testCases": [{"position": 1, "name": "first", "status": "valid"}]
    },
    {
      "source": "b.yaml", "apiVersion": "test.crossplane.io/v1alpha1", "kind": "CompositionTest", "name": "bad",
      "status": "invalid",
      "errors": [{"type": "FieldValueInvalid", "field": "spec.tests", "message": "spec.tests: Invalid value: 0: too few"}],
      "testCases": [
        {"position": 1, "name": "first", "status": "valid"},
        {
          "position": 2, "status": "invalid",
          "errors": [{"type": "FieldValueRequired", "field": "spec.tests[1].name", "message": "spec.tests[1].name: Required value"}]
        }
      ]
    },
    {
      "source": "c.yaml", "apiVersion": "", "kind": "COmpositionTest", "name": "", "status": "warning",
      "reasons": ["wrong kind: COmpositionTest", "possible test suite: kind is \"COmpositionTest\""]
    },
    {"source": "d.yaml", "apiVersion": "", "kind": "", "name": "", "status": "unknown", "reasons": ["no content"]}
  ]
}`

func TestLintJSON(t *testing.T) {
	cases := map[string]struct {
		reason string
		result *results.LintResult
		want   string
	}{
		"Mixed": {
			reason: "Each test suite has its status, and its errors, reasons and test cases.",
			result: mixed(),
			want:   structured,
		},
		"Empty": {
			reason: "An empty result has an empty list of resources, and not null, and a summary of zeros.",
			result: results.NewLintResult(nil),
			want: `{
  "summary": {"total": 0, "valid": 0, "invalid": 0, "warnings": 0, "unknown": 0, "testCases": {"total": 0, "valid": 0, "invalid": 0}},
  "resources": []
}`,
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			var want, got any
			if err := json.Unmarshal([]byte(tc.want), &want); err != nil {
				t.Fatal(err)
			}

			if err := json.Unmarshal([]byte(format(t, validateoutput.FormatJSON, tc.result)), &got); err != nil {
				t.Fatalf("the output is not JSON: %v", err)
			}

			if diff := cmp.Diff(want, got); diff != "" {
				t.Errorf("%s\nJSON: -want, +got:\n%s", tc.reason, diff)
			}
		})
	}
}

func TestLintYAML(t *testing.T) {
	var want, got any
	if err := json.Unmarshal([]byte(structured), &want); err != nil {
		t.Fatal(err)
	}

	if err := yaml.Unmarshal([]byte(format(t, validateoutput.FormatYAML, mixed())), &got); err != nil {
		t.Fatalf("the output is not YAML: %v", err)
	}

	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("YAML: -want, +got:\n%s", diff)
	}
}

func TestLintText(t *testing.T) {
	cases := map[string]struct {
		reason string
		result *results.LintResult
		want   string
	}{
		"Mixed": {
			reason: "Each document is a line with its marker, its file and Kind/name; its test cases, problems and reasons are one level in, and the field of a problem of a test case is relative to it.",
			result: mixed(),
			want: `[✓] a.yaml: CompositionTest/ok
  [✓] first

[x] b.yaml: CompositionTest/bad
  - spec.tests: Invalid value: 0: too few
  [✓] first
  [x] (unnamed test case 2)
    - name: Required value

[!] c.yaml: COmpositionTest/
  - wrong kind: COmpositionTest
  - possible test suite: kind is "COmpositionTest"

[?] d.yaml
  - no content

Documents:  4 total, 1 passed, 1 failed, 1 warning, 1 unknown
Test cases: 3 total, 2 passed, 1 failed
`,
		},
		"Warnings": {
			reason: "Warnings are counted in the plural, and unknown documents are not counted when there are none.",
			result: results.NewLintResult([]*results.TestSuiteResult{
				{Source: "a.yaml", Status: results.StatusWarning, Reasons: []string{"x"}},
				{Source: "b.yaml", Status: results.StatusWarning, Reasons: []string{"y"}},
			}),
			want: `[!] a.yaml
  - x

[!] b.yaml
  - y

Documents:  2 total, 0 passed, 0 failed, 2 warnings
Test cases: 0 total, 0 passed, 0 failed
`,
		},
		"BlankName": {
			reason: "A test case named with only spaces is shown as unnamed, and not with a label that is blank.",
			result: results.NewLintResult([]*results.TestSuiteResult{{
				Source: "a.yaml", Kind: "CompositionTest", Status: results.StatusInvalid,
				TestCases: []*results.TestCaseResult{{
					Position: 1, Name: "  ", Status: results.StatusInvalid,
					Errors: []validate.FieldValidationError{{Field: "spec.tests[0].name", Message: "spec.tests[0].name: Invalid value"}},
				}},
			}}),
			want: `[x] a.yaml: CompositionTest/
  [x] (unnamed test case 1)
    - name: Invalid value

Documents:  1 total, 0 passed, 1 failed
Test cases: 1 total, 0 passed, 1 failed
`,
		},
		"StandardInput": {
			reason: "A document from standard input has the source that the loader gives it.",
			result: results.NewLintResult([]*results.TestSuiteResult{
				{Source: load.StdinSource, Kind: "CompositionTest", Name: "x", Status: results.StatusValid},
			}),
			want: `[✓] -: CompositionTest/x

Documents:  1 total, 1 passed, 0 failed
Test cases: 0 total, 0 passed, 0 failed
`,
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			if diff := cmp.Diff(tc.want, format(t, validateoutput.FormatText, tc.result)); diff != "" {
				t.Errorf("%s\nFormat(...): -want, +got:\n%s", tc.reason, diff)
			}
		})
	}
}
