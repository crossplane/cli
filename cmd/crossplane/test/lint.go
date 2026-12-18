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
	"context"

	"github.com/alecthomas/kong"

	"github.com/crossplane/crossplane-runtime/v2/pkg/errors"

	"github.com/crossplane/cli/v2/cluster"
	"github.com/crossplane/cli/v2/internal/exitcode"
	"github.com/crossplane/cli/v2/internal/test/lint"
	"github.com/crossplane/cli/v2/internal/test/options"
	"github.com/crossplane/cli/v2/internal/test/results/output"
	"github.com/crossplane/cli/v2/pkg/load"
	validateoutput "github.com/crossplane/cli/v2/pkg/validate/output"

	_ "embed"
)

//go:embed help/lint.md
var lintHelp string

// LintCmd is the test lint command.
type LintCmd struct {
	// Arguments.
	Targets []string `arg:"" help:"One or more Crossplane test suite files or directories of test suites to lint, or '-' for standard input." name:"targets" predictor:"yaml_file_or_directory"`

	// Flags. Keep them in alphabetical order.
	ErrorOnUnknown  bool                  `help:"Return non zero exit code if there are documents that aren't test suites."`
	ErrorOnWarnings bool                  `help:"Return non zero exit code if there are documents that look like test suites but lint can't validate, or files in a directory that lint can't read."`
	Output          validateoutput.Format `default:"text"                                                                                                                                            enum:"text,json,yaml" help:"Output format for lint results (text, json, or yaml)." short:"o"`
	Recursive       bool                  `help:"When an argument is a directory, search its subdirectories as well."                                                                                short:"r"`
}

// Help returns the long help text for the lint command.
func (c *LintCmd) Help() string {
	return lintHelp
}

// options returns the options that the flags say.
func (c *LintCmd) options() options.Options {
	return options.Options{
		Recursive:       c.Recursive,
		Format:          c.Output,
		ErrorOnWarnings: c.ErrorOnWarnings,
		ErrorOnUnknown:  c.ErrorOnUnknown,
	}
}

// Run runs the lint command. A test suite is a resource of the test.crossplane.io
// API, so linting it is validating it against the CRDs of the API.
func (c *LintCmd) Run(ctx context.Context, k *kong.Context) error {
	opts := c.options()

	formatter, err := output.LintFormatterFor(opts)
	if err != nil {
		return err
	}

	extensions, err := cluster.TestCRDs()
	if err != nil {
		return err
	}

	// A target that was named must exist and be readable: if it is not, it is a
	// mistake of the command line and nothing is linted. What cannot be read inside
	// a directory is data, as a file with invalid YAML is, and is a result of its own.
	//
	// A directory of test suites usually has the fixtures next to them, so unlike
	// crossplane validate, its subdirectories are searched only on request.
	loadOpts := []load.DocumentLoaderOption{load.ReportUnreadable(), load.RequireSources()}
	if !opts.Recursive {
		loadOpts = append(loadOpts, load.WithoutRecursion())
	}

	l, err := load.NewExactDocumentLoader(c.Targets, loadOpts...)
	if err != nil {
		return errors.Wrap(err, "cannot load the test suites")
	}

	docs, err := l.Load()
	if err != nil {
		return errors.Wrap(err, "cannot load the test suites")
	}

	result, err := lint.Lint(ctx, docs, extensions)
	if err != nil {
		return errors.Wrap(err, "cannot lint the test suites")
	}

	if err := formatter.Format(result, k.Stdout); err != nil {
		return err
	}

	// What fails the command is for the results to say, so that the test commands
	// agree. This one says it in its own words.
	if f := result.Summary.Failure(opts); f != nil {
		return exitcode.ExitError{Err: errors.Errorf("could not lint all test suites: %s", f.Reason), Code: f.Code}
	}

	return nil
}
