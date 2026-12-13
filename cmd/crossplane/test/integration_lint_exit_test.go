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
	"testing"

	"github.com/crossplane/cli/v2/internal/testutils/integration/clitest"
	"github.com/crossplane/cli/v2/internal/testutils/integration/testharness"
)

// TestLintExitStatus is the table that a CI depends on: for each kind of result, and
// each flag, whether the command fails, and with which status. The report is written
// either way, before the command fails.
func TestLintExitStatus(t *testing.T) {
	const (
		failedProblems = "could not lint all test suites: some have problems"
		failedWarnings = "could not lint all test suites: warnings found"
		failedUnknown  = "could not lint all test suites: documents that are not test suites found"
		failedNothing  = "could not lint all test suites: no test suite was validated"
	)

	files := map[string]map[string]string{
		"Clean":   {"a.yaml": testharness.CompositionTest("a", testharness.ValidComposition)},
		"Invalid": {"a.yaml": "apiVersion: test.crossplane.io/v1alpha1\nkind: CompositionTest\nmetadata:\n  name: a\nspec:\n  tests: []\n"},
		"Warning": {"a.yaml": "apiVersion: tests.example.org/v1alpha1\nkind: CompositionTest\nmetadata:\n  name: a\n"},
		"Unknown": {"a.yaml": testharness.Deployment},
		"CleanAndWarning": {
			"a.yaml": testharness.CompositionTest("a", testharness.ValidComposition),
			"b.yaml": "apiVersion: tests.example.org/v1alpha1\nkind: CompositionTest\nmetadata:\n  name: b\n",
		},
		"CleanAndUnknown": {
			"a.yaml": testharness.CompositionTest("a", testharness.ValidComposition),
			"b.yaml": testharness.Deployment,
		},
		"WarningAndUnknown": {
			"a.yaml": "apiVersion: tests.example.org/v1alpha1\nkind: CompositionTest\nmetadata:\n  name: a\n",
			"b.yaml": testharness.Deployment,
		},
		"InvalidAndWarning": {
			"a.yaml": "apiVersion: test.crossplane.io/v1alpha1\nkind: CompositionTest\nmetadata:\n  name: a\nspec:\n  tests: []\n",
			"b.yaml": "apiVersion: tests.example.org/v1alpha1\nkind: CompositionTest\nmetadata:\n  name: b\n",
		},
	}

	warnings, unknown, both := "--error-on-warnings", "--error-on-unknown", ""

	cases := map[string]struct {
		reason string
		files  string
		flags  []string
		code   int
		stderr []string
	}{
		"CleanByDefault":      {reason: "Test suites that are valid pass.", files: "Clean"},
		"CleanWithBothFlags":  {reason: "Test suites that are valid pass, whatever the flags are.", files: "Clean", flags: []string{warnings, unknown}},
		"InvalidAlwaysFails":  {reason: "A test suite with problems fails the command, with the status of an input that is invalid.", files: "Invalid", code: 2, stderr: []string{failedProblems}},
		"InvalidWithBothFlag": {reason: "The flags do not change that.", files: "Invalid", flags: []string{warnings, unknown}, code: 2, stderr: []string{failedProblems}},

		"WarningByDefault":         {reason: "A warning is not a test, so it does not fail the command by itself, but if it is all there is, nothing was validated.", files: "Warning", code: 3, stderr: []string{failedNothing}},
		"WarningNextToASuite":      {reason: "A warning does not fail the command by default, if a test suite was validated.", files: "CleanAndWarning"},
		"WarningNextToASuiteAsked": {reason: "With --error-on-warnings it does.", files: "CleanAndWarning", flags: []string{warnings}, code: 3, stderr: []string{failedWarnings}},
		"WarningWithItsFlag":       {reason: "With --error-on-warnings a warning fails it, with the status of something found.", files: "Warning", flags: []string{warnings}, code: 3, stderr: []string{failedWarnings}},
		"WarningWithTheOtherFlag":  {reason: "--error-on-unknown is not about warnings, so only nothing validated fails it.", files: "Warning", flags: []string{unknown}, code: 3, stderr: []string{failedNothing}},

		"UnknownByDefault":           {reason: "An unknown document has nothing to lint, so it does not fail the command by itself, but if it is all there is, nothing was validated.", files: "Unknown", code: 3, stderr: []string{failedNothing}},
		"UnknownNextToASuite":        {reason: "An unknown document does not fail the command by default, if a test suite was validated.", files: "CleanAndUnknown"},
		"UnknownNextToASuiteAsked":   {reason: "With --error-on-unknown it does.", files: "CleanAndUnknown", flags: []string{unknown}, code: 3, stderr: []string{failedUnknown}},
		"WarningAndUnknownByDefault": {reason: "Warnings and unknown documents with no test suite validated is nothing validated.", files: "WarningAndUnknown", code: 3, stderr: []string{failedNothing}},
		"UnknownWithItsFlag":         {reason: "With --error-on-unknown it fails it, with the status of something found.", files: "Unknown", flags: []string{unknown}, code: 3, stderr: []string{failedUnknown}},
		"UnknownWithTheOtherFlag":    {reason: "--error-on-warnings is not about unknown documents, so only nothing validated fails it.", files: "Unknown", flags: []string{warnings}, code: 3, stderr: []string{failedNothing}},

		"WarningBeforeUnknown": {reason: "With both flags and both results, the warning is the reason that is told.", files: "WarningAndUnknown", flags: []string{warnings, unknown}, code: 3, stderr: []string{failedWarnings}},
		"OnlyTheUnknownFlag":   {reason: "With the flag of the unknown documents only, they are the reason.", files: "WarningAndUnknown", flags: []string{unknown}, code: 3, stderr: []string{failedUnknown}},
		"InvalidBeforeTheRest": {reason: "A test suite with problems is the reason, and the status, even if a warning fails the command too.", files: "InvalidAndWarning", flags: []string{warnings}, code: 2, stderr: []string{failedProblems}},
	}

	_ = both

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			testharness.Tree(t, files[tc.files])

			res, r := lintJSON(t, append(tc.flags, ".")...)

			clitest.AssertExit(t, tc.reason, res, tc.code, tc.stderr...)

			if len(r.Resources) == 0 {
				t.Errorf("%s\nthe report has no results, and it has to be written before the command fails", tc.reason)
			}
		})
	}
}

// TestLintExitStatusOfTheText is the same for the text, which fails the same way, with
// its report on standard output and only the error on standard error.
func TestLintExitStatusOfTheText(t *testing.T) {
	testharness.Tree(t, map[string]string{"a.yaml": "apiVersion: test.crossplane.io/v1alpha1\nkind: CompositionTest\nmetadata:\n  name: a\nspec:\n  tests: []\n"})

	res := lint(t, "a.yaml")

	clitest.AssertExit(t, "A test suite with problems fails the command in text too.", res, 2, "could not lint all test suites: some have problems")

	if res.Stdout == "" {
		t.Errorf("the text report is not on standard output")
	}
}
