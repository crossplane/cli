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

package output

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"sigs.k8s.io/yaml"

	"github.com/crossplane/crossplane-runtime/v2/pkg/errors"

	"github.com/crossplane/cli/v2/internal/plural"
	"github.com/crossplane/cli/v2/internal/test/options"
	"github.com/crossplane/cli/v2/internal/test/results"
	"github.com/crossplane/cli/v2/pkg/symbols"
	"github.com/crossplane/cli/v2/pkg/validate"
)

// lintJSONFormatter prints JSON.
type lintJSONFormatter struct{}

// Format implements LintFormatter.
func (lintJSONFormatter) Format(result *results.LintResult, w io.Writer, _ options.Options) error {
	out, err := json.MarshalIndent(result, "", "  ")
	if err != nil {
		return errors.Wrap(err, "cannot marshal the lint result as JSON")
	}

	_, err = fmt.Fprintln(w, string(out))

	return errors.Wrap(err, "cannot write the lint result")
}

// lintYAMLFormatter prints YAML.
type lintYAMLFormatter struct{}

// Format implements LintFormatter.
func (lintYAMLFormatter) Format(result *results.LintResult, w io.Writer, _ options.Options) error {
	out, err := yaml.Marshal(result)
	if err != nil {
		return errors.Wrap(err, "cannot marshal the lint result as YAML")
	}

	_, err = fmt.Fprint(w, string(out))

	return errors.Wrap(err, "cannot write the lint result")
}

// lintTextFormatter prints text. A line is a marker and a label, and what is in it
// is one level in, 2 spaces: the test cases of a test suite, and the problems and
// reasons, which start with "- ". An empty line separates the test suites, and the
// summary from them.
type lintTextFormatter struct{}

// Format implements LintFormatter.
func (lintTextFormatter) Format(result *results.LintResult, w io.Writer, _ options.Options) error {
	var b strings.Builder

	for _, ts := range result.TestSuites {
		fmt.Fprintf(&b, "%s %s\n", marker(ts.Status), testSuiteLine(ts))

		for _, reason := range ts.Reasons {
			fmt.Fprintf(&b, "%s- %s\n", indent(1), reason)
		}

		writeErrors(&b, 1, ts.Errors, "")

		for _, tc := range ts.TestCases {
			fmt.Fprintf(&b, "%s%s %s\n", indent(1), marker(tc.Status), testCaseLabel(tc))
			writeErrors(&b, 2, tc.Errors, results.TestCaseField(tc.Position-1))
		}

		b.WriteString("\n")
	}

	s := result.Summary
	testSuites := fmt.Sprintf("%d total, %d passed, %d failed", s.Total, s.Valid, s.Invalid)

	if s.Warnings > 0 {
		testSuites += ", " + plural.Format(s.Warnings, "warning", "warnings")
	}

	if s.Unknown > 0 {
		testSuites += fmt.Sprintf(", %d unknown", s.Unknown)
	}

	fmt.Fprintf(&b, "Documents:  %s\n", testSuites)
	fmt.Fprintf(&b, "Test cases: %d total, %d passed, %d failed\n", s.TestCases.Total, s.TestCases.Valid, s.TestCases.Invalid)

	_, err := io.WriteString(w, b.String())

	return errors.Wrap(err, "cannot write the lint result")
}

// indent returns the indentation of a level, which is 2 spaces.
func indent(level int) string {
	return strings.Repeat("  ", level)
}

// marker is the symbol that the text has for a status.
func marker(s results.Status) string {
	switch s {
	case results.StatusValid:
		return symbols.MarkerSuccess
	case results.StatusInvalid:
		return symbols.MarkerFail
	case results.StatusWarning:
		return symbols.MarkerWarning
	case results.StatusUnknown:
		return symbols.MarkerUnknown
	}

	return symbols.MarkerUnknown
}

// testSuiteLine names a test suite by its file and Kind/name, which is Kind/ if it has
// no name. Something with no kind, such as a file that is not a manifest, has only its file.
func testSuiteLine(ts *results.TestSuiteResult) string {
	if ts.Kind == "" {
		return ts.Source
	}

	if ts.Source == "" {
		return ts.Kind + "/" + ts.Name
	}

	return ts.Source + ": " + ts.Kind + "/" + ts.Name
}

// testCaseLabel names a test case by its name, or by its position when it has none, or
// only spaces.
func testCaseLabel(tc *results.TestCaseResult) string {
	if strings.TrimSpace(tc.Name) == "" {
		return fmt.Sprintf("(unnamed test case %d)", tc.Position)
	}

	return tc.Name
}

// writeErrors writes the errors one level in. The message of validate starts with the
// field, which is written once, and the field in a test case is relative to it, by the
// prefix that is its path. It relies on that format of the message: the tests of
// discovery pin it, so a change of validate fails them, and not only this output.
func writeErrors(b *strings.Builder, level int, errs []validate.FieldValidationError, prefix string) {
	for _, e := range errs {
		message := strings.TrimPrefix(e.Message, e.Field+": ")
		field := strings.TrimPrefix(strings.TrimPrefix(e.Field, prefix), ".")

		if field == "" {
			fmt.Fprintf(b, "%s- %s\n", indent(level), message)
			continue
		}

		fmt.Fprintf(b, "%s- %s: %s\n", indent(level), field, message)
	}
}
