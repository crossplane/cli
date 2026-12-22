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

package lint

import (
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/crossplane/cli/v2/cluster"
	"github.com/crossplane/cli/v2/internal/test/discovery"
	"github.com/crossplane/cli/v2/internal/test/results"
	"github.com/crossplane/cli/v2/pkg/load"
)

func TestResults(t *testing.T) {
	first := &results.TestSuiteResult{Source: "a.yaml"}
	second := &results.TestSuiteResult{Source: "b.yaml"}

	cases := map[string]struct {
		reason   string
		findings []discovery.Finding
		want     []*results.TestSuiteResult
	}{
		"InOrder": {
			reason:   "The results are those of the findings, whatever each is, in order.",
			findings: []discovery.Finding{{Result: first}, {Suite: nil, Result: second}},
			want:     []*results.TestSuiteResult{first, second},
		},
		"None": {
			reason:   "No findings are no results, and not nil.",
			findings: nil,
			want:     []*results.TestSuiteResult{},
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			got := Results(tc.findings)

			if diff := cmp.Diff(tc.want, got.TestSuites); diff != "" {
				t.Errorf("\n%s\nResults(...): -want, +got:\n%s", tc.reason, diff)
			}
		})
	}
}

func TestLint(t *testing.T) {
	const (
		suite = `apiVersion: test.crossplane.io/v1alpha1
kind: CompositionTest
metadata:
  name: ok
spec:
  tests:
  - name: first
    inputs:
      xr: {path: xr.yaml}
      composition: {path: composition.yaml}
`
		deployment = "apiVersion: apps/v1\nkind: Deployment\nmetadata:\n  name: x\n"
	)

	doc := func(source, raw string) load.Document {
		return load.Document{Source: source, StartLine: 1, Raw: []byte(raw)}
	}

	validSuite := func(source string) *results.TestSuiteResult {
		return &results.TestSuiteResult{
			Source: source, APIVersion: "test.crossplane.io/v1alpha1", Kind: "CompositionTest", Name: "ok",
			Status:    results.StatusValid,
			TestCases: []*results.TestCaseResult{{Position: 1, Name: "first", Status: results.StatusValid}},
		}
	}

	notSuite := func(source string) *results.TestSuiteResult {
		return &results.TestSuiteResult{
			Source: source, APIVersion: "apps/v1", Kind: "Deployment", Name: "x",
			Status: results.StatusUnknown, Reasons: []string{"not a test suite"},
		}
	}

	cases := map[string]struct {
		reason  string
		docs    []load.Document
		want    []*results.TestSuiteResult
		summary results.LintSummary
	}{
		"SuiteAndDeployment": {
			reason:  "The test suite is validated, the Deployment is not a test suite, and they are in the order of the documents.",
			docs:    []load.Document{doc("suite.yaml", suite), doc("deployment.yaml", deployment)},
			want:    []*results.TestSuiteResult{validSuite("suite.yaml"), notSuite("deployment.yaml")},
			summary: results.LintSummary{Total: 2, Valid: 1, Unknown: 1, TestCases: results.TestCaseSummary{Total: 1, Valid: 1}},
		},
		"DeploymentAndSuite": {
			reason:  "The order is the one of the documents, and not the one of the statuses.",
			docs:    []load.Document{doc("deployment.yaml", deployment), doc("suite.yaml", suite)},
			want:    []*results.TestSuiteResult{notSuite("deployment.yaml"), validSuite("suite.yaml")},
			summary: results.LintSummary{Total: 2, Valid: 1, Unknown: 1, TestCases: results.TestCaseSummary{Total: 1, Valid: 1}},
		},
	}

	crds, err := cluster.TestCRDs()
	if err != nil {
		t.Fatalf("cannot get the CRDs of the test API: %v", err)
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			got, err := Lint(t.Context(), tc.docs, crds)
			if err != nil {
				t.Fatalf("\n%s\nLint(...): unexpected error: %v", tc.reason, err)
			}

			if diff := cmp.Diff(tc.want, got.TestSuites); diff != "" {
				t.Errorf("\n%s\nLint(...).TestSuites: -want, +got:\n%s", tc.reason, diff)
			}

			if diff := cmp.Diff(tc.summary, got.Summary); diff != "" {
				t.Errorf("\n%s\nLint(...).Summary: -want, +got:\n%s", tc.reason, diff)
			}
		})
	}
}
