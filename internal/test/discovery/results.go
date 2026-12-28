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
	"encoding/json"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/crossplane/cli/v2/internal/test/discovery/notsuite"
	"github.com/crossplane/cli/v2/internal/test/results"
	"github.com/crossplane/cli/v2/pkg/load"
	"github.com/crossplane/cli/v2/pkg/load/sourced"
	"github.com/crossplane/cli/v2/pkg/validate"
)

// The builders of the results of discovery, one for each kind of finding: a test
// suite, a manifest that is not one, and a document that is not a manifest.

// unknownResult is the result for something that has nothing to lint.
func unknownResult(source string, reasons ...string) *results.TestSuiteResult {
	return &results.TestSuiteResult{Source: source, Status: results.StatusUnknown, Reasons: reasons}
}

// notSuiteResult is the result for a manifest that is not a test suite: unknown, or a
// warning if it is possibly one.
func notSuiteResult(r sourced.Resource, c notsuite.Classifier) *results.TestSuiteResult {
	cl := c.Manifest(r.GetAPIVersion(), r.GetKind())

	return &results.TestSuiteResult{
		Source:     r.Source,
		APIVersion: r.GetAPIVersion(),
		Kind:       r.GetKind(),
		Name:       r.GetName(),
		Namespace:  r.GetNamespace(),
		Status:     status(cl),
		Reasons:    cl.Reasons,
	}
}

// skippedResult is the result for a document that is not a manifest, or that cannot
// be parsed, decoded or read: unknown, or a warning if it looks like a test suite.
func skippedResult(s load.Skipped, c notsuite.Classifier) *results.TestSuiteResult {
	cl := c.Skipped(s)

	return &results.TestSuiteResult{Source: s.Document.Source, Status: status(cl), Reasons: cl.Reasons}
}

// status is the status of a classification: a warning, or unknown.
func status(cl notsuite.Classification) results.Status {
	if cl.Warning {
		return results.StatusWarning
	}

	return results.StatusUnknown
}

// testSuiteResult builds the result for a test suite from its validation, which says
// what it is, and from the errors of all the checks of it. An error whose field is in a
// test case, spec.tests[N], is an error of that test case.
func testSuiteResult(r sourced.Resource, v validate.ResourceValidationResult, errs []validate.FieldValidationError) *results.TestSuiteResult {
	ts := &results.TestSuiteResult{
		Source:     v.Source,
		APIVersion: v.APIVersion,
		Kind:       v.Kind,
		Name:       v.Name,
		Namespace:  v.Namespace,
		Status:     results.StatusValid,
	}

	names := testCaseNames(r)

	ts.TestCases = make([]*results.TestCaseResult, len(names))
	for i, name := range names {
		ts.TestCases[i] = &results.TestCaseResult{Position: i + 1, Name: name, Status: results.StatusValid}
	}

	for _, e := range errs {
		ts.Status = results.StatusInvalid

		if i, ok := results.TestCaseIndex(e.Field); ok && i < len(ts.TestCases) {
			ts.TestCases[i].Status = results.StatusInvalid
			ts.TestCases[i].Errors = append(ts.TestCases[i].Errors, e)

			continue
		}

		ts.Errors = append(ts.Errors, e)
	}

	return ts
}

// testCaseNames returns the name of each test case of a test suite, which is empty
// for a test case that has none.
func testCaseNames(r sourced.Resource) []string {
	tests, _, _ := unstructured.NestedSlice(r.Object, "spec", "tests")

	names := make([]string, len(tests))

	for i, t := range tests {
		if m, ok := t.(map[string]any); ok {
			names[i] = nameOf(m["name"])
		}
	}

	return names
}

// nameOf returns a test case name as it is: a name that is not a string, such as 5, is
// shown as the value is written, so that the error under it is about what it shows.
func nameOf(v any) string {
	switch name := v.(type) {
	case nil:
		return ""
	case string:
		return name
	default:
		b, err := json.Marshal(name)
		if err != nil {
			return ""
		}

		return string(b)
	}
}
