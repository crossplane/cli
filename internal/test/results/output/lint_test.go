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
	"bytes"
	"encoding/json"
	"testing"

	"github.com/google/go-cmp/cmp"
	"sigs.k8s.io/yaml"

	"github.com/crossplane/cli/v2/internal/test/options"
	"github.com/crossplane/cli/v2/internal/test/results"
)

func lintResult() *results.LintResult {
	ok := results.NewTestSuiteResult("/t/ok.yaml")

	bad := results.NewTestSuiteResult("/t/bad.yaml")
	bad.AddError("first error")
	bad.AddError("second error")

	warn := results.NewTestSuiteResult("/t/warn.yaml")
	warn.AddWarning("a warning")

	other := results.NewTestSuiteResult("/t/other.yaml")
	other.SetUnknown()

	return results.NewLintResult([]*results.TestSuiteResult{ok, bad, warn, other})
}

// lintResultWithNotice is lintResult with a testsuite that has no test cases.
func lintResultWithNotice() *results.LintResult {
	r := lintResult()

	empty := results.NewTestSuiteResult("/t/empty.yaml")
	empty.AddNotice("spec.tests is empty: no test cases defined")

	r.TestSuites = append(r.TestSuites, empty)

	return r
}

// unknownDirectory is a result with a directory that has no YAML file.
func unknownDirectory() *results.LintResult {
	d := results.NewTestSuiteResult("/t/empty")
	d.SetUnknown()
	d.AddWarning("directory contains no YAML files")

	return results.NewLintResult([]*results.TestSuiteResult{d})
}

func singleWarning() *results.LintResult {
	w := results.NewTestSuiteResult("/t/w.yaml")
	w.AddWarning("m")

	return results.NewLintResult([]*results.TestSuiteResult{w})
}

func formatLint(t *testing.T, format options.Format, report *results.LintResult, opts options.Options) string {
	t.Helper()

	opts.Format = format

	f, err := LintFormatterFor(opts)
	if err != nil {
		t.Fatalf("LintFormatterFor(%q): %v", format, err)
	}

	var b bytes.Buffer
	if err := f.Format(report, &b, opts); err != nil {
		t.Fatalf("Format(...): %v", err)
	}

	return b.String()
}

func TestLintText(t *testing.T) {
	cases := map[string]struct {
		reason string
		report *results.LintResult
		opts   options.Options
		want   string
	}{
		"AllCategories": {
			reason: "Unknown, warned, failed, then passed, then the summary, each with its symbol.",
			report: lintResult(),
			want: "[?] /t/other.yaml\n" +
				"[!] /t/warn.yaml\n    - a warning\n" +
				"[x] /t/bad.yaml\n    - first error\n    - second error\n" +
				"[✓] /t/ok.yaml\n" +
				"Total: 4 files, 1 passed, 1 failed, 1 warning, 1 unknown\n",
		},
		"Quiet": {
			reason: "Quiet hides the unknown files, and says so in the summary.",
			report: lintResult(),
			opts:   options.Options{Quiet: true},
			want: "[!] /t/warn.yaml\n    - a warning\n" +
				"[x] /t/bad.yaml\n    - first error\n    - second error\n" +
				"[✓] /t/ok.yaml\n" +
				"Total: 4 files, 1 passed, 1 failed, 1 warning, 1 unknown (hidden)\n",
		},
		"NoticeIsShown": {
			reason: "A notice is a warning, so it is shown and counted by default.",
			report: lintResultWithNotice(),
			want: "[?] /t/other.yaml\n" +
				"[!] /t/warn.yaml\n    - a warning\n" +
				"[!] /t/empty.yaml\n    - spec.tests is empty: no test cases defined\n" +
				"[x] /t/bad.yaml\n    - first error\n    - second error\n" +
				"[✓] /t/ok.yaml\n" +
				"Total: 5 files, 1 passed, 1 failed, 2 warnings, 1 unknown\n",
		},
		"QuietHidesNotices": {
			reason: "Quiet hides the notices too, and says how many warnings it hid.",
			report: lintResultWithNotice(),
			opts:   options.Options{Quiet: true},
			want: "[!] /t/warn.yaml\n    - a warning\n" +
				"[x] /t/bad.yaml\n    - first error\n    - second error\n" +
				"[✓] /t/ok.yaml\n" +
				"Total: 5 files, 1 passed, 1 failed, 2 warnings (1 hidden), 1 unknown (hidden)\n",
		},
		"QuietInDiscoveryOrder": {
			reason: "Quiet hides the unknown files and the notices in discovery order too.",
			report: lintResultWithNotice(),
			opts:   options.Options{Quiet: true, Sort: options.SortDiscovery},
			want: "[✓] /t/ok.yaml\n" +
				"[x] /t/bad.yaml\n    - first error\n    - second error\n" +
				"[!] /t/warn.yaml\n    - a warning\n" +
				"Total: 5 files, 1 passed, 1 failed, 2 warnings (1 hidden), 1 unknown (hidden)\n",
		},
		"UnknownHasItsReason": {
			reason: "An unknown directory says why, and counts as unknown, not as a warning.",
			report: unknownDirectory(),
			want:   "[?] /t/empty\n    - directory contains no YAML files\nTotal: 1 file, 0 passed, 0 failed, 0 warnings, 1 unknown\n",
		},
		"QuietHidesAnUnknownDirectory": {
			reason: "Quiet hides it, as it does the other unknown files.",
			report: unknownDirectory(),
			opts:   options.Options{Quiet: true},
			want:   "Total: 1 file, 0 passed, 0 failed, 0 warnings, 1 unknown (hidden)\n",
		},
		"Singular": {
			reason: "One file and one warning are not plural.",
			report: singleWarning(),
			want:   "[!] /t/w.yaml\n    - m\nTotal: 1 file, 0 passed, 0 failed, 1 warning, 0 unknown\n",
		},
		"Empty": {
			reason: "A run with no files has only the summary.",
			report: results.NewLintResult(nil),
			want:   "Total: 0 files, 0 passed, 0 failed, 0 warnings, 0 unknown\n",
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			got := formatLint(t, options.FormatText, tc.report, tc.opts)
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("\n%s\nFormat(...): -want, +got:\n%s", tc.reason, diff)
			}
		})
	}
}

// The JSON is one list of testsuites with a status each, in the order of the
// sort: by status by default, as discovery found them with SortDiscovery. Quiet
// does not change it.
func TestLintJSON(t *testing.T) {
	type testSuite struct {
		Path     string   `json:"path"`
		Status   string   `json:"status"`
		Errors   []string `json:"errors"`
		Warnings []string `json:"warnings"`
	}

	cases := map[string]struct {
		opts options.Options
		want []testSuite
	}{
		"ByStatus": {
			opts: options.Options{Quiet: true},
			want: []testSuite{
				{Path: "/t/other.yaml", Status: "unknown"},
				{Path: "/t/warn.yaml", Status: "warn", Warnings: []string{"a warning"}},
				{Path: "/t/bad.yaml", Status: "fail", Errors: []string{"first error", "second error"}},
				{Path: "/t/ok.yaml", Status: "pass"},
			},
		},
		"InDiscoveryOrder": {
			opts: options.Options{Sort: options.SortDiscovery},
			want: []testSuite{
				{Path: "/t/ok.yaml", Status: "pass"},
				{Path: "/t/bad.yaml", Status: "fail", Errors: []string{"first error", "second error"}},
				{Path: "/t/warn.yaml", Status: "warn", Warnings: []string{"a warning"}},
				{Path: "/t/other.yaml", Status: "unknown"},
			},
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			got := formatLint(t, options.FormatJSON, lintResult(), tc.opts)

			var out struct {
				Summary    results.LintSummary `json:"summary"`
				TestSuites []testSuite         `json:"testSuites"`
			}

			if err := json.Unmarshal([]byte(got), &out); err != nil {
				t.Fatalf("the output is not JSON: %v\n%s", err, got)
			}

			if diff := cmp.Diff(tc.want, out.TestSuites); diff != "" {
				t.Errorf("testSuites: -want, +got:\n%s", diff)
			}

			if want := (results.LintSummary{Total: 4, Passed: 1, Failed: 1, Warned: 1, Unknown: 1}); out.Summary != want {
				t.Errorf("summary = %+v, want %+v", out.Summary, want)
			}
		})
	}
}

// The YAML has the same data and keys as the JSON, whatever the options.
func TestLintYAML(t *testing.T) {
	yamlOut := formatLint(t, options.FormatYAML, lintResult(), options.Options{Quiet: true})
	jsonOut := formatLint(t, options.FormatJSON, lintResult(), options.Options{})

	var fromYAML, fromJSON map[string]any
	if err := yaml.Unmarshal([]byte(yamlOut), &fromYAML); err != nil {
		t.Fatalf("the output is not YAML: %v\n%s", err, yamlOut)
	}

	if err := json.Unmarshal([]byte(jsonOut), &fromJSON); err != nil {
		t.Fatalf("the JSON output is not JSON: %v\n%s", err, jsonOut)
	}

	if diff := cmp.Diff(fromJSON, fromYAML); diff != "" {
		t.Errorf("the YAML must say what the JSON says, with the same keys: -json, +yaml:\n%s", diff)
	}
}

func TestLintFormatterForUnknown(t *testing.T) {
	if _, err := LintFormatterFor(options.Options{Format: "xml"}); err == nil {
		t.Error("LintFormatterFor(xml): expected an error for a format that does not exist")
	}

	if _, err := LintFormatterFor(options.Options{}); err != nil {
		t.Errorf("LintFormatterFor(\"\"): the empty format is the text one, got %v", err)
	}
}
