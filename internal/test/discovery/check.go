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

package discovery

import (
	"fmt"
	"strings"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/crossplane/cli/v2/pkg/load/sourced"
	"github.com/crossplane/cli/v2/pkg/validate"
)

// FieldErrorTypeDuplicateName is the type of the error of a test case that has the name
// of an earlier one.
const FieldErrorTypeDuplicateName validate.FieldErrorType = "duplicateName"

// extraChecks returns the errors of the checks of the manifest of a test suite that the
// schema validation does not make. The checks that need a valid test suite are the strict
// ones.
func extraChecks(r sourced.Resource) []validate.FieldValidationError {
	return duplicateNames(r)
}

// duplicateNames returns an error for each test case that has the name of an earlier
// one, so that a failure names its test case. The rule is here, and not in the CRDs, as
// a rule of a CRD that compares each name with the others costs too much for a test
// suite of some hundreds of test cases. A test case with no name, a blank one, or one
// that is not a string has its own error, and is not a repeat.
func duplicateNames(r sourced.Resource) []validate.FieldValidationError {
	tests, _, _ := unstructured.NestedSlice(r.Object, "spec", "tests")

	var errs []validate.FieldValidationError

	seen := map[string]bool{}

	for i, t := range tests {
		m, ok := t.(map[string]any)
		if !ok {
			continue
		}

		name, ok := m["name"].(string)
		if !ok || strings.TrimSpace(name) == "" {
			continue
		}

		if seen[name] {
			field := fmt.Sprintf("spec.tests[%d].name", i)

			errs = append(errs, validate.FieldValidationError{
				Type:    FieldErrorTypeDuplicateName,
				Field:   field,
				Message: fmt.Sprintf("%s: Duplicate value: %q", field, name),
			})
		}

		seen[name] = true
	}

	return errs
}
