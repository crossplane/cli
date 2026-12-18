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

import "testing"

func TestTestCaseIndex(t *testing.T) {
	cases := map[string]struct {
		reason string
		field  string
		want   int
		wantOK bool
	}{
		"TestCase":       {reason: "The index of the test case that a field is in.", field: "spec.tests[3].inputs.xr", want: 3, wantOK: true},
		"TestCaseItself": {reason: "The field can be the test case itself.", field: "spec.tests[0]", want: 0, wantOK: true},
		"Tests":          {reason: "spec.tests is not in a test case.", field: "spec.tests"},
		"Metadata":       {reason: "Another field is not in a test case.", field: "metadata.name"},
		"Empty":          {reason: "An error with no field is not in a test case.", field: ""},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			got, ok := TestCaseIndex(tc.field)
			if got != tc.want || ok != tc.wantOK {
				t.Errorf("%s\nTestCaseIndex(%q): want %d, %v, got %d, %v", tc.reason, tc.field, tc.want, tc.wantOK, got, ok)
			}
		})
	}
}

// TestTestCaseFieldIsWhatTestCaseIndexReads keeps the two in step: the path that one
// builds is the one that the other reads, at any depth.
func TestTestCaseFieldIsWhatTestCaseIndexReads(t *testing.T) {
	for _, i := range []int{0, 1, 9, 10, 123} {
		for _, suffix := range []string{"", ".name", ".inputs.xr.path"} {
			got, ok := TestCaseIndex(TestCaseField(i) + suffix)
			if !ok || got != i {
				t.Errorf("TestCaseIndex(TestCaseField(%d) + %q): want %d, true, got %d, %v", i, suffix, i, got, ok)
			}
		}
	}
}
