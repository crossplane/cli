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

	got := Results([]discovery.Finding{{Result: first}, {Suite: nil, Result: second}})

	if diff := cmp.Diff([]*results.TestSuiteResult{first, second}, got.TestSuites); diff != "" {
		t.Errorf("Results(...): -want, +got:\n%s", diff)
	}
}

func TestLint(t *testing.T) {
	docs := []load.Document{
		{Source: "suite.yaml", StartLine: 1, Raw: []byte(`apiVersion: test.crossplane.io/v1alpha1
kind: CompositionTest
metadata:
  name: ok
spec:
  tests:
  - name: first
    inputs:
      xr: {path: xr.yaml}
      composition: {path: composition.yaml}
`)},
		{Source: "deployment.yaml", StartLine: 1, Raw: []byte("apiVersion: apps/v1\nkind: Deployment\nmetadata:\n  name: x\n")},
	}

	crds, err := cluster.TestCRDs()
	if err != nil {
		t.Fatalf("cannot get the CRDs of the test API: %v", err)
	}

	got, err := Lint(t.Context(), docs, crds)
	if err != nil {
		t.Fatalf("Lint(...): unexpected error: %v", err)
	}

	// The test suite is validated, the Deployment is not a test suite, and they are in order.
	want := results.LintSummary{Total: 2, Valid: 1, Unknown: 1, TestCases: results.TestCaseSummary{Total: 1, Valid: 1}}
	if diff := cmp.Diff(want, got.Summary); diff != "" {
		t.Errorf("Lint(...).Summary: -want, +got:\n%s", diff)
	}

	if got.TestSuites[0].Source != "suite.yaml" || got.TestSuites[1].Source != "deployment.yaml" {
		t.Errorf("Lint(...): the results are not in the order of the documents: %s, %s", got.TestSuites[0].Source, got.TestSuites[1].Source)
	}
}
