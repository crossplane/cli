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

import "github.com/crossplane/cli/v2/pkg/symbols"

// Status is the outcome of a testsuite.
type Status struct {
	Value  string // Canonical value, for comparison and structured output.
	Symbol string // Marker of text output.
}

// String implements fmt.Stringer.
func (s Status) String() string { return s.Value }

// StatusPass has no errors and no warnings.
func StatusPass() Status { return Status{Value: "pass", Symbol: symbols.MarkerSuccess} }

// StatusWarn has warnings and no errors.
func StatusWarn() Status { return Status{Value: "warn", Symbol: symbols.MarkerWarning} }

// StatusFail has errors.
func StatusFail() Status { return Status{Value: "fail", Symbol: symbols.MarkerFail} }

// StatusUnknown is not a testsuite.
func StatusUnknown() Status { return Status{Value: "unknown", Symbol: symbols.MarkerUnknown} }
