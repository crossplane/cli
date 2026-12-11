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

// Package results has the results of the crossplane test commands: a test suite, its
// test cases, and the problems of each. It is apart from the package that writes them
// in text, JSON or YAML, so that its consumers do not depend on the encoding.
package results

// A Status is the outcome of a test suite, or of a test case. It is the value that
// structured output has, and the text output has a marker for each.
type Status string

// The statuses.
const (
	// StatusValid has no problems.
	StatusValid Status = "valid"

	// StatusInvalid has problems.
	StatusInvalid Status = "invalid"

	// StatusWarning could not be checked, and the reason says why.
	StatusWarning Status = "warning"

	// StatusUnknown is not a test suite, so there is nothing to check.
	StatusUnknown Status = "unknown"
)
