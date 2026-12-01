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
)

func TestTestSuiteResultStatus(t *testing.T) {
	withErr := NewTestSuiteResult("fail.yaml")
	withErr.AddWarning("a warning")
	withErr.AddError("an error")

	withWarn := NewTestSuiteResult("warn.yaml")
	withWarn.AddWarning("a warning")

	unknown := NewTestSuiteResult("unknown.yaml")
	unknown.SetUnknown()

	cases := map[string]struct {
		result *TestSuiteResult
		want   Status
	}{
		"Pass":    {NewTestSuiteResult("pass.yaml"), StatusPass()},
		"Warn":    {withWarn, StatusWarn()},
		"Fail":    {withErr, StatusFail()}, // errors win over warnings
		"Unknown": {unknown, StatusUnknown()},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			if got := tc.result.Status(); got != tc.want {
				t.Errorf("Status(): want %v, got %v", tc.want, got)
			}
		})
	}
}

func TestIsNotice(t *testing.T) {
	notice := NewTestSuiteResult("a")
	notice.AddNotice("nothing here")

	mixed := NewTestSuiteResult("b")
	mixed.AddNotice("nothing here")
	mixed.AddWarning("a mistake")

	failed := NewTestSuiteResult("c")
	failed.AddNotice("nothing here")
	failed.AddError("bad")

	unknown := NewTestSuiteResult("d")
	unknown.SetUnknown()

	cases := map[string]struct {
		result *TestSuiteResult
		want   bool
		status Status
	}{
		"OnlyNotices":  {result: notice, want: true, status: StatusWarn()},
		"WithAWarning": {result: mixed, want: false, status: StatusWarn()},
		"WithAnError":  {result: failed, want: false, status: StatusFail()},
		"Unknown":      {result: unknown, want: false, status: StatusUnknown()},
		"Pass":         {result: NewTestSuiteResult("e"), want: false, status: StatusPass()},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			if got := tc.result.IsNotice(); got != tc.want {
				t.Errorf("IsNotice() = %t, want %t", got, tc.want)
			}

			if got := tc.result.Status(); got != tc.status {
				t.Errorf("Status() = %v, want %v", got, tc.status)
			}
		})
	}
}
