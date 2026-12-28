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

// A LintResult is the result of a crossplane test lint invocation. It has the names
// of crossplane resource validate where the concept is the same, so that it is its
// own structured output.
type LintResult struct {
	Summary    LintSummary        `json:"summary"`
	TestSuites []*TestSuiteResult `json:"resources"`
}

// NewLintResult returns the result for the results of test suites, with their summary.
func NewLintResult(testSuites []*TestSuiteResult) *LintResult {
	// A list, and not null, when there is nothing to report.
	if testSuites == nil {
		testSuites = []*TestSuiteResult{}
	}

	return &LintResult{Summary: summarize(testSuites), TestSuites: testSuites}
}

// A LintSummary counts the test suites of a lint result, and their test cases.
type LintSummary struct {
	Total     int             `json:"total"`
	Valid     int             `json:"valid"`
	Invalid   int             `json:"invalid"`
	Warnings  int             `json:"warnings"`
	Unknown   int             `json:"unknown"`
	TestCases TestCaseSummary `json:"testCases"`
}

// A TestCaseSummary counts test cases.
type TestCaseSummary struct {
	Total   int `json:"total"`
	Valid   int `json:"valid"`
	Invalid int `json:"invalid"`
}

// summarize counts the test suites, and their test cases.
func summarize(testSuites []*TestSuiteResult) LintSummary {
	s := LintSummary{Total: len(testSuites)}

	for _, ts := range testSuites {
		switch ts.Status {
		case StatusValid:
			s.Valid++
		case StatusInvalid:
			s.Invalid++
		case StatusWarning:
			s.Warnings++
		case StatusUnknown:
			s.Unknown++
		}

		for _, tc := range ts.TestCases {
			s.TestCases.Total++

			switch tc.Status {
			case StatusValid:
				s.TestCases.Valid++
			case StatusInvalid:
				s.TestCases.Invalid++
			case StatusWarning, StatusUnknown:
				// A test case is valid or invalid: the others are of what is not a test suite.
			}
		}
	}

	return s
}
