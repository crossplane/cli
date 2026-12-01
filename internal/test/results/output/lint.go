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
	"os"
	"slices"

	"sigs.k8s.io/yaml"

	"github.com/crossplane/crossplane-runtime/v2/pkg/errors"

	"github.com/crossplane/cli/v2/internal/test/options"
	"github.com/crossplane/cli/v2/internal/test/results"
)

// LintFormatter formats a LintResult to an io.Writer.
type LintFormatter interface {
	Format(result *results.LintResult, w io.Writer, opts options.Options) error
}

// lintReport is the structured output of lint.
type lintReport struct {
	Summary    results.LintSummary `json:"summary"`
	TestSuites []lintTestSuite     `json:"testSuites"`
}

// lintTestSuite is a testsuite in the structured output.
type lintTestSuite struct {
	Path     string   `json:"path"`
	Status   string   `json:"status"`
	Errors   []string `json:"errors,omitempty"`
	Warnings []string `json:"warnings,omitempty"`
}

// sorted returns the testsuites of the result in the order of the options: by
// status (unknown, warned, failed, passed), or as discovery found them.
func sorted(result *results.LintResult, opts options.Options) []*results.TestSuiteResult {
	testSuites := slices.Clone(result.TestSuites)

	if opts.Sort == options.SortDiscovery {
		return testSuites
	}

	rank := map[string]int{
		results.StatusUnknown().Value: 0,
		results.StatusWarn().Value:    1,
		results.StatusFail().Value:    2,
		results.StatusPass().Value:    3,
	}

	slices.SortStableFunc(testSuites, func(a, b *results.TestSuiteResult) int {
		return rank[a.Status().Value] - rank[b.Status().Value]
	})

	return testSuites
}

// newLintReport returns the structured output of the result.
func newLintReport(result *results.LintResult, opts options.Options) lintReport {
	report := lintReport{Summary: result.Summary(), TestSuites: []lintTestSuite{}}

	for _, ts := range sorted(result, opts) {
		report.TestSuites = append(report.TestSuites, lintTestSuite{
			Path:     ts.Path,
			Status:   ts.Status().Value,
			Errors:   ts.Errors,
			Warnings: ts.Warnings,
		})
	}

	return report
}

// LintFormatterFor returns the formatter for the format of the options.
func LintFormatterFor(opts options.Options) (LintFormatter, error) {
	switch opts.Format {
	case options.FormatText, "":
		return lintTextFormatter{}, nil
	case options.FormatJSON:
		return lintJSONFormatter{}, nil
	case options.FormatYAML:
		return lintYAMLFormatter{}, nil
	default:
		return nil, errors.Errorf("unknown output format: %q", opts.Format)
	}
}

// lintTextFormatter prints text.
type lintTextFormatter struct{}

// Format implements LintFormatter.
func (lintTextFormatter) Format(result *results.LintResult, w io.Writer, opts options.Options) error {
	wd, _ := os.Getwd()

	for _, ts := range sorted(result, opts) {
		if opts.Quiet && (ts.Status() == results.StatusUnknown() || ts.IsNotice()) {
			continue
		}

		messages := append(slices.Clone(ts.Errors), ts.Warnings...)
		if err := writeTestSuite(w, ts.Status().Symbol, DisplayPath(wd, ts.Path), messages); err != nil {
			return err
		}
	}

	return writeLintSummary(w, result.Summary(), opts.Quiet, countNotices(result))
}

// countNotices returns how many testsuites of the result are notices.
func countNotices(result *results.LintResult) int {
	n := 0

	for _, ts := range result.TestSuites {
		if ts.IsNotice() {
			n++
		}
	}

	return n
}

// writeTestSuite writes a testsuite and its messages.
func writeTestSuite(w io.Writer, marker, path string, messages []string) error {
	if _, err := fmt.Fprintf(w, "%s %s\n", marker, path); err != nil {
		return errors.Wrap(err, "cannot write output")
	}

	for _, m := range messages {
		if _, err := fmt.Fprintf(w, "    - %s\n", m); err != nil {
			return errors.Wrap(err, "cannot write output")
		}
	}

	return nil
}

// writeLintSummary writes the totals line, with the hidden counts when quiet.
func writeLintSummary(w io.Writer, s results.LintSummary, quiet bool, notices int) error {
	warnedStr := pluralize(s.Warned, "warning")
	if quiet && notices > 0 {
		warnedStr = fmt.Sprintf("%s (%d hidden)", warnedStr, notices)
	}

	unknownStr := fmt.Sprintf("%d unknown", s.Unknown)
	if quiet && s.Unknown > 0 {
		unknownStr = fmt.Sprintf("%d unknown (hidden)", s.Unknown)
	}

	_, err := fmt.Fprintf(w, "Total: %s, %d passed, %d failed, %s, %s\n",
		pluralize(s.Total, "file"), s.Passed, s.Failed, warnedStr, unknownStr)

	return errors.Wrap(err, "cannot write output")
}

// lintJSONFormatter prints JSON.
type lintJSONFormatter struct{}

// Format implements LintFormatter. It ignores Quiet.
func (lintJSONFormatter) Format(result *results.LintResult, w io.Writer, opts options.Options) error {
	out, err := json.MarshalIndent(newLintReport(result, opts), "", "  ")
	if err != nil {
		return errors.Wrap(err, "cannot marshal lint result as JSON")
	}

	_, err = fmt.Fprintln(w, string(out))

	return errors.Wrap(err, "cannot write lint result")
}

// lintYAMLFormatter prints YAML.
type lintYAMLFormatter struct{}

// Format implements LintFormatter. It ignores Quiet.
func (lintYAMLFormatter) Format(result *results.LintResult, w io.Writer, opts options.Options) error {
	out, err := yaml.Marshal(newLintReport(result, opts))
	if err != nil {
		return errors.Wrap(err, "cannot marshal lint result as YAML")
	}

	_, err = fmt.Fprint(w, string(out))

	return errors.Wrap(err, "cannot write lint result")
}
