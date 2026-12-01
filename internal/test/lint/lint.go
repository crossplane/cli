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

// Package lint checks the testsuite files that discovery found.
package lint

import (
	"fmt"

	"github.com/crossplane/cli/v2/internal/test/discovery"
	"github.com/crossplane/cli/v2/internal/test/results"
	"github.com/crossplane/cli/v2/internal/test/testsuite"
)

// Check lints a finding of discovery and returns its result.
func Check(f discovery.Finding) *results.TestSuiteResult {
	result := findingResult(f)

	if f.Status != discovery.FindingLoaded {
		return result
	}

	ts, problems := parse(f.Path, f.Data)
	for _, p := range problems {
		result.AddError(p)
	}

	if ts != nil {
		checkTestSuite(ts, result)
	}

	return result
}

// findingResult starts the result of a finding with what discovery found: a pass
// for a testsuite, and the messages for the rest.
func findingResult(f discovery.Finding) *results.TestSuiteResult {
	result := results.NewTestSuiteResult(f.Path)

	if f.Status == discovery.FindingUnknown {
		result.SetUnknown()
	}

	if f.Status != discovery.FindingLoaded {
		for _, m := range f.Messages {
			result.AddWarning(m)
		}
	}

	return result
}

// checkTestSuite records the errors and notices of a testsuite in result.
func checkTestSuite(ts *testsuite.TestSuite, result *results.TestSuiteResult) {
	errs, notices := checkStructure(ts)

	for _, e := range errs {
		result.AddError(e)
	}

	for _, n := range notices {
		result.AddNotice(n)
	}
}

// checkStructure returns the errors and notices of the names and inputs of the
// test cases of a testsuite.
func checkStructure(ts *testsuite.TestSuite) (errs, notices []string) {
	cases, ok := ts.TestCases()
	if !ok {
		return []string{fmt.Sprintf("unsupported test type %T", ts.Object)}, nil
	}

	if len(cases) == 0 {
		return nil, []string{"spec.tests is empty: no test cases defined"}
	}

	for i, tc := range cases {
		if tc.Name == "" {
			errs = append(errs, fmt.Sprintf("spec.tests[%d].name is required", i))
		}

		errs = append(errs, checkInputs(fmt.Sprintf("spec.tests[%d].inputs", i), tc.Inputs)...)
	}

	return errs, nil
}
