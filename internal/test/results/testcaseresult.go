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
	"fmt"
	"regexp"
	"strconv"

	"github.com/crossplane/cli/v2/pkg/validate"
)

// A TestCaseResult is the result for one element of spec.tests.
type TestCaseResult struct {
	// Position is the place of the test case in the list, starting from 1.
	Position int `json:"position"`

	// Name is the name of the test case, which is empty if it has none.
	Name string `json:"name,omitempty"`

	Status Status                          `json:"status"`
	Errors []validate.FieldValidationError `json:"errors,omitempty"`
}

// TestCaseField returns the path of the test case that is at the index in the list of
// the test cases of a test suite, which is the start of the field of each of its errors.
func TestCaseField(index int) string {
	return fmt.Sprintf("spec.tests[%d]", index)
}

var testCaseField = regexp.MustCompile(`^spec\.tests\[(\d+)\]`)

// TestCaseIndex returns the index of the test case that a field is in, which is its
// path (see TestCaseField) or one below it, or false for any other field.
func TestCaseIndex(field string) (int, bool) {
	m := testCaseField.FindStringSubmatch(field)
	if m == nil {
		return 0, false
	}

	i, err := strconv.Atoi(m[1])

	return i, err == nil
}
