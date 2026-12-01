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

// LintResult is the result of a crossplane test lint invocation.
type LintResult struct {
	TestSuites []*TestSuiteResult
}

// NewLintResult creates a LintResult from the results of its testsuites.
func NewLintResult(testSuites []*TestSuiteResult) *LintResult {
	return &LintResult{TestSuites: testSuites}
}

// LintSummary counts the testsuites of a lint invocation by status.
type LintSummary struct {
	Total   int `json:"total"`
	Passed  int `json:"passed"`
	Failed  int `json:"failed"`
	Warned  int `json:"warned"`
	Unknown int `json:"unknown"`
}

// Summary returns the summary of the result.
func (r *LintResult) Summary() LintSummary {
	var s LintSummary

	for _, ts := range r.TestSuites {
		switch ts.Status() {
		case StatusPass():
			s.Passed++
		case StatusWarn():
			s.Warned++
		case StatusFail():
			s.Failed++
		case StatusUnknown():
			s.Unknown++
		}
	}

	s.Total = s.Passed + s.Failed + s.Warned + s.Unknown

	return s
}
