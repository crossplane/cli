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

import "github.com/crossplane/cli/v2/internal/test/options"

// The exit statuses of a test command that found something that fails it, as in the
// simulate commands, such as crossplane resource simulate: 2 is an input that fails
// its schema, and 3 is a result that the command found. It exits 0 if it found
// nothing, and 1 if it could not run.
const (
	// ExitCodeInvalid is a test suite, or a test case, that has problems.
	ExitCodeInvalid = 2

	// ExitCodeFound is a warning or an unknown document, which fails the command
	// only with the option that asks for it, or no test suite that was validated.
	ExitCodeFound = 3
)

// A Failure is why a result fails a test command.
type Failure struct {
	// Code is the exit status of the command.
	Code int

	// Reason says what fails it, to finish the message of the command.
	Reason string
}

// Failure returns why the summary fails the command, or nil. A test suite with
// problems always does. A warning or an unknown document does not, as a missing
// schema does not in crossplane resource validate, unless the options ask for it:
// but if there is nothing else, no test suite that was validated, the command has
// checked nothing, and fails, as a test runner does that finds no tests.
// With several reasons, the first is the one: it has the lowest exit status.
func (s LintSummary) Failure(opts options.Options) *Failure {
	switch {
	case s.Invalid > 0:
		return &Failure{Code: ExitCodeInvalid, Reason: "some have problems"}
	case opts.ErrorOnWarnings && s.Warnings > 0:
		return &Failure{Code: ExitCodeFound, Reason: "warnings found"}
	case opts.ErrorOnUnknown && s.Unknown > 0:
		return &Failure{Code: ExitCodeFound, Reason: "documents that are not test suites found"}
	case s.Valid == 0:
		return &Failure{Code: ExitCodeFound, Reason: "no test suite was validated"}
	default:
		return nil
	}
}
