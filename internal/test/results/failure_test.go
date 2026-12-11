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
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/crossplane/cli/v2/internal/test/options"
)

func TestLintSummaryFailure(t *testing.T) {
	type args struct {
		summary LintSummary
		opts    options.Options
	}

	both := options.Options{ErrorOnWarnings: true, ErrorOnUnknown: true}

	// What fails the command, by the status that it exits with: 2 is an input that is
	// invalid, as in crossplane simulate, and 3 is something that was found.
	invalid := &Failure{Code: 2, Reason: "some have problems"}
	warnings := &Failure{Code: 3, Reason: "warnings found"}
	unknown := &Failure{Code: 3, Reason: "documents that are not test suites found"}

	cases := map[string]struct {
		reason string
		args   args
		want   *Failure
	}{
		"Nothing": {
			reason: "An empty result does not fail the command.",
		},
		"AllValid": {
			reason: "Test suites that are all valid do not fail it, whatever the options.",
			args:   args{summary: LintSummary{Total: 2, Valid: 2}, opts: both},
		},
		"Invalid": {
			reason: "A test suite with problems always fails it.",
			args:   args{summary: LintSummary{Total: 2, Valid: 1, Invalid: 1}},
			want:   invalid,
		},
		"WarningByDefault": {
			reason: "A warning does not fail it, unless it is asked to.",
			args:   args{summary: LintSummary{Total: 1, Warnings: 1}},
		},
		"WarningAsked": {
			reason: "With ErrorOnWarnings, a warning fails it.",
			args:   args{summary: LintSummary{Total: 1, Warnings: 1}, opts: options.Options{ErrorOnWarnings: true}},
			want:   warnings,
		},
		"UnknownByDefault": {
			reason: "An unknown document does not fail it, unless it is asked to.",
			args:   args{summary: LintSummary{Total: 1, Unknown: 1}},
		},
		"UnknownAsked": {
			reason: "With ErrorOnUnknown, an unknown document fails it.",
			args:   args{summary: LintSummary{Total: 1, Unknown: 1}, opts: options.Options{ErrorOnUnknown: true}},
			want:   unknown,
		},
		"WarningOptionDoesNotCountUnknown": {
			reason: "ErrorOnWarnings is not about unknown documents, and ErrorOnUnknown is not about warnings.",
			args: args{
				summary: LintSummary{Total: 2, Warnings: 1, Unknown: 1},
				opts:    options.Options{ErrorOnUnknown: true},
			},
			want: unknown,
		},
		"InvalidBeforeWarnings": {
			reason: "A test suite with problems is the reason, even if there are warnings and both options.",
			args:   args{summary: LintSummary{Total: 3, Invalid: 1, Warnings: 1, Unknown: 1}, opts: both},
			want:   invalid,
		},
		"WarningsBeforeUnknown": {
			reason: "With both options, a warning is the reason before an unknown document.",
			args:   args{summary: LintSummary{Total: 2, Warnings: 1, Unknown: 1}, opts: both},
			want:   warnings,
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			if diff := cmp.Diff(tc.want, tc.args.summary.Failure(tc.args.opts)); diff != "" {
				t.Errorf("%s\nFailure(...): -want, +got:\n%s", tc.reason, diff)
			}
		})
	}
}
