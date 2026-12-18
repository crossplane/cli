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

package results

import "github.com/crossplane/cli/v2/pkg/validate"

// A TestSuiteResult is the result for one YAML document: a test suite, or
// something that could not be checked as one.
type TestSuiteResult struct {
	// Source is the file the document was read from, as it was given.
	Source string `json:"source,omitempty"`

	// APIVersion, Kind and Name are always in the output, as in crossplane resource
	// validate: they are empty for a document that is not a manifest, or a target
	// that could not be read.
	APIVersion string `json:"apiVersion"`
	Kind       string `json:"kind"`
	Name       string `json:"name"`
	Namespace  string `json:"namespace,omitempty"`

	Status Status `json:"status"`

	// Reasons say why the document could not be checked, for a warning or an
	// unknown one. Each is a label and, when there is one, the detail: the error
	// of the source as it is, such as "invalid YAML: <the error of the parser>".
	Reasons []string `json:"reasons,omitempty"`

	// Errors are the problems of the test suite itself, such as having no test
	// cases. The problems of a test case are in it.
	Errors []validate.FieldValidationError `json:"errors,omitempty"`

	// TestCases are the results of the test cases of the test suite, in order.
	TestCases []*TestCaseResult `json:"testCases,omitempty"`
}
