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

// Package results has the results of the crossplane test commands.
package results

// TestSuiteResult is the result for a path given to a crossplane test command:
// a testsuite, or a file or directory that is not one.
type TestSuiteResult struct {
	Path     string
	Errors   []string // must be fixed before the testsuite can run
	Warnings []string // advisory

	unknown bool

	// notices is how many of the warnings are notices.
	notices int
}

// NewTestSuiteResult creates the result for the testsuite at path. It starts as
// a pass.
func NewTestSuiteResult(path string) *TestSuiteResult {
	return &TestSuiteResult{Path: path}
}

// AddError records an error.
func (r *TestSuiteResult) AddError(msg string) { r.Errors = append(r.Errors, msg) }

// AddWarning records a warning.
func (r *TestSuiteResult) AddWarning(msg string) { r.Warnings = append(r.Warnings, msg) }

// AddNotice records a warning that is not a mistake, only a note that there is
// nothing to look at, such as a testsuite without test cases.
func (r *TestSuiteResult) AddNotice(msg string) {
	r.Warnings = append(r.Warnings, msg)
	r.notices++
}

// IsNotice returns whether all the warnings are notices, and there are no
// errors.
func (r *TestSuiteResult) IsNotice() bool {
	return !r.unknown && len(r.Errors) == 0 && r.notices > 0 && r.notices == len(r.Warnings)
}

// SetUnknown marks the path as not a testsuite.
func (r *TestSuiteResult) SetUnknown() { r.unknown = true }

// Status returns the status of the result.
func (r *TestSuiteResult) Status() Status {
	switch {
	case r.unknown:
		return StatusUnknown()
	case len(r.Errors) > 0:
		return StatusFail()
	case len(r.Warnings) > 0:
		return StatusWarn()
	default:
		return StatusPass()
	}
}
