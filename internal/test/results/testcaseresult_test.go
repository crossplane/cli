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

func TestTestCaseIndex(t *testing.T) {
	type want struct {
		index int
		ok    bool
	}

	cases := map[string]struct {
		reason string
		field  string
		want   want
	}{
		"TestCase":       {reason: "The index of the test case that a field is in.", field: "spec.tests[3].inputs.xr", want: want{index: 3, ok: true}},
		"TestCaseItself": {reason: "The field can be the test case itself.", field: "spec.tests[0]", want: want{index: 0, ok: true}},
		"Tests":          {reason: "spec.tests is not in a test case.", field: "spec.tests"},
		"Metadata":       {reason: "Another field is not in a test case.", field: "metadata.name"},
		"Empty":          {reason: "An error with no field is not in a test case.", field: ""},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			index, ok := TestCaseIndex(tc.field)
			if diff := cmp.Diff(tc.want, want{index: index, ok: ok}, cmp.AllowUnexported(want{})); diff != "" {
				t.Errorf("%s\nTestCaseIndex(%q): -want, +got:\n%s", tc.reason, tc.field, diff)
			}
		})
	}
}

// TestTestCaseFieldIsWhatTestCaseIndexReads keeps the two in step: the path that one
// builds is the one that the other reads, at any depth.
func TestTestCaseFieldIsWhatTestCaseIndexReads(t *testing.T) {
	cases := map[string]struct {
		reason string
		index  int
		suffix string
	}{
		"First":           {reason: "The first test case, as itself.", index: 0},
		"OneDigit":        {reason: "A test case of one digit, with a field.", index: 9, suffix: ".name"},
		"TwoDigits":       {reason: "A test case of two digits, the first that has them.", index: 10, suffix: ".inputs.xr.path"},
		"ThreeDigits":     {reason: "A test case of three digits, deep in the test case.", index: 123, suffix: ".inputs.xr.path"},
		"SecondWithField": {reason: "The second test case, with a field.", index: 1, suffix: ".name"},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			field := TestCaseField(tc.index) + tc.suffix

			index, ok := TestCaseIndex(field)
			if !ok || index != tc.index {
				t.Errorf("%s\nTestCaseIndex(%q): want %d, true, got %d, %v", tc.reason, field, tc.index, index, ok)
			}
		})
	}
}
