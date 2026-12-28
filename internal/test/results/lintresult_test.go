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

import (
	"testing"

	"github.com/google/go-cmp/cmp"
)

func TestNewLintResult(t *testing.T) {
	suite := func(status Status, cases ...Status) *TestSuiteResult {
		ts := &TestSuiteResult{Status: status}
		for _, c := range cases {
			ts.TestCases = append(ts.TestCases, &TestCaseResult{Status: c})
		}

		return ts
	}

	cases := map[string]struct {
		reason string
		suites []*TestSuiteResult
		want   LintSummary
	}{
		"Empty": {
			reason: "A result with nothing in it counts nothing.",
			suites: nil,
			want:   LintSummary{},
		},
		"EachStatus": {
			reason: "A test suite is counted once, by its status.",
			suites: []*TestSuiteResult{
				suite(StatusValid),
				suite(StatusValid),
				suite(StatusInvalid),
				suite(StatusWarning),
				suite(StatusUnknown),
				suite(StatusUnknown),
				suite(StatusUnknown),
			},
			want: LintSummary{Total: 7, Valid: 2, Invalid: 1, Warnings: 1, Unknown: 3},
		},
		"TestCases": {
			reason: "The test cases are counted over all the test suites, valid or not.",
			suites: []*TestSuiteResult{
				suite(StatusValid, StatusValid, StatusValid),
				suite(StatusInvalid, StatusValid, StatusInvalid, StatusInvalid),
			},
			want: LintSummary{Total: 2, Valid: 1, Invalid: 1, TestCases: TestCaseSummary{Total: 5, Valid: 3, Invalid: 2}},
		},
		"NoTestCasesInWhatIsNotATestSuite": {
			reason: "A warning or an unknown document has no test cases to count.",
			suites: []*TestSuiteResult{suite(StatusWarning), suite(StatusUnknown)},
			want:   LintSummary{Total: 2, Warnings: 1, Unknown: 1},
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			if diff := cmp.Diff(tc.want, NewLintResult(tc.suites).Summary); diff != "" {
				t.Errorf("%s\nSummary: -want, +got:\n%s", tc.reason, diff)
			}
		})
	}
}
