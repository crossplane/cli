//go:build integration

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

package test_test

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"github.com/crossplane/cli/v2/cmd/crossplane/test"
	"github.com/crossplane/cli/v2/internal/testutils/integration/clitest"
)

// The tests of crossplane test run the command as a user does, through kong, with
// the arguments that the user gives and the files that the user has. They assert on
// the structured output (-o json), which is what other tools read, and on the exit
// status, which is what a CI reads, and keep a few literal tests of the text. There
// are no golden files.
//
// The command is given relative paths, from a directory that the test changes to, so
// that the files that the output names are the ones the user typed. A test that
// changes the directory does not run in parallel.

// cli is the tree of commands that the tests run.
type cli struct {
	Test test.Cmd `cmd:""`
}

// lint runs `crossplane test lint` with args.
func lint(t *testing.T, args ...string) clitest.Result {
	t.Helper()

	return clitest.Run(t, &cli{}, append([]string{"test", "lint"}, args...))
}

// lintWithStdin runs `crossplane test lint` with args, and content on the standard
// input.
func lintWithStdin(t *testing.T, content string, args ...string) clitest.Result {
	t.Helper()

	return clitest.Run(t, &cli{}, append([]string{"test", "lint"}, args...), clitest.WithStdin(content))
}

// lintJSON runs `crossplane test lint -o json` with args, and returns the result
// and its report. The report is written whatever the exit status is, so it is
// there for a command that failed too.
func lintJSON(t *testing.T, args ...string) (clitest.Result, report) {
	t.Helper()

	res := lint(t, append([]string{"-o", "json"}, args...)...)

	return res, decode(t, res)
}

// baselineReport reads the JSON of an earlier run as a report.
func baselineReport(t *testing.T, stdout string) report {
	t.Helper()

	return decode(t, clitest.Result{Stdout: stdout})
}

// A report is the JSON that test lint writes, as a tool that reads it sees it. It
// is declared here, and not taken from the formatter, so that a change of what is
// written is a failure of these tests.
type report struct {
	Summary   summary    `json:"summary"`
	Resources []resource `json:"resources"`
}

type summary struct {
	Total     int `json:"total"`
	Valid     int `json:"valid"`
	Invalid   int `json:"invalid"`
	Warnings  int `json:"warnings"`
	Unknown   int `json:"unknown"`
	TestCases struct {
		Total   int `json:"total"`
		Valid   int `json:"valid"`
		Invalid int `json:"invalid"`
	} `json:"testCases"`
}

type resource struct {
	Source     string     `json:"source"`
	APIVersion string     `json:"apiVersion"`
	Kind       string     `json:"kind"`
	Name       string     `json:"name"`
	Namespace  string     `json:"namespace"`
	Status     string     `json:"status"`
	Reasons    []string   `json:"reasons"`
	Errors     []fieldErr `json:"errors"`
	TestCases  []testCase `json:"testCases"`
}

type testCase struct {
	Position int        `json:"position"`
	Name     string     `json:"name"`
	Status   string     `json:"status"`
	Errors   []fieldErr `json:"errors"`
}

type fieldErr struct {
	Type    string `json:"type"`
	Field   string `json:"field"`
	Message string `json:"message"`
}

// decode reads what the command wrote as a report, and checks what must hold for
// every report: that standard output is only the report, that its summary counts
// what it lists, and that the message of an error starts with its field, as the text
// output relies on.
func decode(t *testing.T, res clitest.Result) report {
	t.Helper()

	var r report
	if err := json.Unmarshal([]byte(res.Stdout), &r); err != nil {
		t.Fatalf("standard output is not a report: %v\nstdout:\n%s\nstderr:\n%s", err, res.Stdout, res.Stderr)
	}

	if r.Resources == nil {
		t.Errorf("resources is null, and a list is expected, even if it is empty")
	}

	want := summary{Total: len(r.Resources)}

	for _, rs := range r.Resources {
		switch rs.Status {
		case "valid":
			want.Valid++
		case "invalid":
			want.Invalid++
		case "warning":
			want.Warnings++
		case "unknown":
			want.Unknown++
		default:
			t.Errorf("%s has the status %q, which is not one of the four", rs.Source, rs.Status)
		}

		for _, tc := range rs.TestCases {
			want.TestCases.Total++

			switch tc.Status {
			case "valid":
				want.TestCases.Valid++
			case "invalid":
				want.TestCases.Invalid++
			default:
				t.Errorf("a test case of %s has the status %q, which is not valid or invalid", rs.Source, tc.Status)
			}
		}

		for _, e := range append(slices.Clone(rs.Errors), flatten(rs.TestCases)...) {
			// The text output relies on the message starting with "field: ", so a field that
			// is empty, or only the start of the real one, is a failure.
			if e.Field == "" || !strings.HasPrefix(e.Message, e.Field+": ") {
				t.Errorf("the message of an error of %s does not start with its field and \": \" (field %q): %q", rs.Source, e.Field, e.Message)
			}
		}
	}

	if diff := cmp.Diff(want, r.Summary); diff != "" {
		t.Errorf("the summary does not count the resources: -want, +got:\n%s", diff)
	}

	return r
}

func flatten(cases []testCase) []fieldErr {
	var errs []fieldErr
	for _, tc := range cases {
		errs = append(errs, tc.Errors...)
	}

	return errs
}

// A suite is what a test looks at in one resource of the report: what it is, how it
// went, and why. The errors are the messages, which start with the field, in order, and
// the reasons are as they are, except the detail of the error of a parser or of a
// decoder, which is the library's and not ours: only the label is kept.
type suite struct {
	Source  string
	Kind    string
	Name    string
	Status  string
	Reasons []string
	Errors  []string
	Cases   []caseView
}

type caseView struct {
	Name   string
	Status string
	Errors []string
}

// view returns the resources of the report as suites.
func view(r report) []suite {
	out := make([]suite, 0, len(r.Resources))

	for _, rs := range r.Resources {
		s := suite{
			Source:  rs.Source,
			Kind:    rs.Kind,
			Name:    rs.Name,
			Status:  rs.Status,
			Reasons: labels(rs.Reasons),
			Errors:  messages(rs.Errors),
		}

		for _, tc := range rs.TestCases {
			s.Cases = append(s.Cases, caseView{Name: tc.Name, Status: tc.Status, Errors: messages(tc.Errors)})
		}

		out = append(out, s)
	}

	return out
}

// messages returns the messages of the errors, sorted: the order of the errors of one
// resource is not fixed by the library that validates it, and is not what a test is
// about. The order of the resources is, and it is not sorted.
func messages(errs []fieldErr) []string {
	out := make([]string, 0, len(errs))
	for _, e := range errs {
		out = append(out, e.Message)
	}

	slices.Sort(out)

	return out
}

// labels keeps only the label of the reasons that end with the error of a parser or
// of a decoder, as "invalid YAML: yaml: line 4: ...", whose detail changes with the
// library.
func labels(reasons []string) []string {
	out := make([]string, 0, len(reasons))

	for _, r := range reasons {
		for _, l := range []string{"invalid YAML:", "invalid manifest:"} {
			if strings.HasPrefix(r, l) {
				r = strings.TrimSuffix(l, ":")

				break
			}
		}

		out = append(out, r)
	}

	return out
}

// assertSuites compares what the command reported with what is wanted, in order.
func assertSuites(t *testing.T, reason string, r report, want []suite) {
	t.Helper()

	if diff := cmp.Diff(want, view(r), cmpopts.EquateEmpty()); diff != "" {
		t.Errorf("%s\nthe results: -want, +got:\n%s", reason, diff)
	}
}

// The constructors of the suites that a case wants.

// passed is a test suite that is valid, with a test case that is valid for each name.
func passed(source, kind, name string, cases ...string) suite {
	s := suite{Source: source, Kind: kind, Name: name, Status: "valid"}
	for _, c := range cases {
		s.Cases = append(s.Cases, caseView{Name: c, Status: "valid"})
	}

	return s
}

// unknown is a document that is not a test suite, with its reasons.
func unknown(source string, reasons ...string) suite {
	return suite{Source: source, Status: "unknown", Reasons: reasons}
}

// notASuite is a manifest of another kind: unknown, with the reason that it is not a test suite.
func notASuite(source, kind, name string) suite {
	return suite{Source: source, Kind: kind, Name: name, Status: "unknown", Reasons: []string{"not a test suite"}}
}

// warning is a document that looks like a test suite, with its reasons.
func warning(source, kind, name string, reasons ...string) suite {
	return suite{Source: source, Kind: kind, Name: name, Status: "warning", Reasons: reasons}
}
