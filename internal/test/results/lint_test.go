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

func TestLintResultSummary(t *testing.T) {
	warn := NewTestSuiteResult("warn.yaml")
	warn.AddWarning("empty")

	fail := NewTestSuiteResult("fail.yaml")
	fail.AddError("bad")

	unknown := NewTestSuiteResult("other.yaml")
	unknown.SetUnknown()

	r := NewLintResult([]*TestSuiteResult{NewTestSuiteResult("pass.yaml"), warn, fail, unknown})

	want := LintSummary{Total: 4, Passed: 1, Failed: 1, Warned: 1, Unknown: 1}
	if diff := cmp.Diff(want, r.Summary()); diff != "" {
		t.Errorf("Summary(): -want, +got:\n%s", diff)
	}
}
