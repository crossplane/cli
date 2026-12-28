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
	"strings"
	"testing"

	"github.com/alecthomas/kong"
	"github.com/google/go-cmp/cmp"

	"github.com/crossplane/cli/v2/internal/test/options"
)

// parseLint parses args as the flags of test lint, running kong's validation.
func parseLint(t *testing.T, args ...string) (*LintCmd, error) {
	t.Helper()

	var cli struct {
		Lint LintCmd `cmd:""`
	}

	parser, err := kong.New(&cli, kong.Exit(func(int) {}))
	if err != nil {
		t.Fatalf("kong.New(...): %v", err)
	}

	_, err = parser.Parse(append([]string{"lint"}, args...))

	return &cli.Lint, err
}

func TestLintFlags(t *testing.T) {
	cases := map[string]struct {
		reason  string
		args    []string
		targets []string
		want    options.Options
		err     string
	}{
		"Defaults": {
			reason:  "With only a target the defaults apply: text, no recursion, and nothing but problems fails.",
			args:    []string{"suite.yaml"},
			targets: []string{"suite.yaml"},
			want:    options.Options{Format: "text"},
		},
		"EveryFlag": {
			reason:  "Each flag sets its option.",
			args:    []string{"-r", "-o", "json", "--error-on-warnings", "--error-on-unknown", "a", "-"},
			targets: []string{"a", "-"},
			want:    options.Options{Recursive: true, Format: "json", ErrorOnWarnings: true, ErrorOnUnknown: true},
		},
		"LongFlags": {
			reason:  "The short flags have long names.",
			args:    []string{"--recursive", "--output=yaml", "dir"},
			targets: []string{"dir"},
			want:    options.Options{Recursive: true, Format: "yaml"},
		},
		"TargetRequired": {
			reason: "Without a target the command fails rather than waiting on standard input.",
			err:    "targets",
		},
		"BadFormat": {
			reason: "A format that is not text, json or yaml is rejected.",
			args:   []string{"-o", "xml", "suite.yaml"},
			err:    "xml",
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			c, err := parseLint(t, tc.args...)
			if tc.err != "" {
				if err == nil || !strings.Contains(err.Error(), tc.err) {
					t.Fatalf("\n%s\nParse(%v): want error containing %q, got %v", tc.reason, tc.args, tc.err, err)
				}

				return
			}

			if err != nil {
				t.Fatalf("\n%s\nParse(%v): %v", tc.reason, tc.args, err)
			}

			if diff := cmp.Diff(tc.targets, c.Targets); diff != "" {
				t.Errorf("\n%s\nTargets: -want, +got:\n%s", tc.reason, diff)
			}

			if diff := cmp.Diff(tc.want, c.options()); diff != "" {
				t.Errorf("\n%s\noptions(): -want, +got:\n%s", tc.reason, diff)
			}
		})
	}
}

// TestLintHelp checks that the help is embedded, and has the sections that the
// documentation of the command is made of.
func TestLintHelp(t *testing.T) {
	help := (&LintCmd{}).Help()

	for _, section := range []string{"## Test suite files", "## Lint files and directories", "## Read the results", "## Warnings and unknown documents", "## Exit codes", "## Output formats", "## Examples"} {
		if !strings.Contains(help, section) {
			t.Errorf("the help does not have the section %q", section)
		}
	}
}
