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

package test

import (
	"github.com/alecthomas/kong"
	"github.com/spf13/afero"

	"github.com/crossplane/crossplane-runtime/v2/pkg/errors"

	"github.com/crossplane/cli/v2/internal/test/discovery"
	"github.com/crossplane/cli/v2/internal/test/lint"
	"github.com/crossplane/cli/v2/internal/test/options"
	"github.com/crossplane/cli/v2/internal/test/results"
	"github.com/crossplane/cli/v2/internal/test/results/output"

	_ "embed"
)

//go:embed help/lint.md
var lintHelp string

// LintCmd is the test lint command.
type LintCmd struct {
	// Arguments.
	Targets []string `arg:"" help:"One or more Crossplane testsuite files or directories of testsuites to lint." name:"targets" predictor:"yaml_file_or_directory" type:"path"`

	// Flags.
	Recursive       bool           `help:"When an argument is a directory, walk subdirectories as well."                                                                                                                                                       short:"r"`
	ErrorOnWarnings bool           `help:"Exit non-zero when any warnings are emitted (in addition to the usual lint failures). Useful in CI to fail the build on warning-state test files."`
	ErrorOnUnknown  bool           `help:"Exit non-zero when any files are unknown (different API group, or no apiVersion/kind) or are directories without YAML files. Useful in CI when a directory is expected to contain only Crossplane test suite files."`
	Quiet           bool           `help:"Hide notices: unknown files, directories without YAML files, and testsuites without test cases."                                                                                                                     short:"q"`
	Sort            options.Sort   `default:"status"                                                                                                                                                                                                           enum:"status,discovery" help:"Order of the results: status (unknown, warnings, failures, passes) or discovery (as they were discovered)."`
	Output          options.Format `default:"text"                                                                                                                                                                                                             enum:"text,json,yaml"   help:"Output format for lint results (text, json, or yaml)."                                                      short:"o"`

	fs afero.Fs
}

// Help returns the long help text for the lint command.
func (c *LintCmd) Help() string {
	return lintHelp
}

// AfterApply implements kong.AfterApply.
func (c *LintCmd) AfterApply() error {
	c.fs = afero.NewOsFs()
	return nil
}

// options returns the options that the flags of the command set.
func (c *LintCmd) options() options.Options {
	return options.Options{
		Recursive:       c.Recursive,
		Quiet:           c.Quiet,
		Sort:            c.Sort,
		Format:          c.Output,
		ErrorOnWarnings: c.ErrorOnWarnings,
		ErrorOnUnknown:  c.ErrorOnUnknown,
	}
}

// Run runs the lint command.
func (c *LintCmd) Run(k *kong.Context) error {
	opts := c.options()

	renderer, err := output.LintFormatterFor(opts)
	if err != nil {
		return err
	}

	discovered, err := discovery.Discover(c.fs, c.Targets, opts)
	if err != nil {
		return err
	}

	testSuiteResults := make([]*results.TestSuiteResult, 0, len(discovered.Findings))

	for _, f := range discovered.Findings {
		testSuiteResults = append(testSuiteResults, lint.Check(f))
	}

	result := results.NewLintResult(testSuiteResults)

	if err := renderer.Format(result, k.Stdout, opts); err != nil {
		return err
	}

	summary := result.Summary()

	switch {
	case summary.Failed > 0:
		return errors.Errorf("%d of %d files failed lint", summary.Failed, summary.Total)
	case c.ErrorOnWarnings && summary.Warned > 0:
		return errors.Errorf("%d warning(s) emitted and --error-on-warnings is set", summary.Warned)
	case c.ErrorOnUnknown && summary.Unknown > 0:
		return errors.Errorf("%d file(s) unknown and --error-on-unknown is set", summary.Unknown)
	}

	return nil
}
