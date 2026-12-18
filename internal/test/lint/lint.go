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

// Package lint lints Crossplane test suites: it validates them against the CRDs of
// the test API, and says what it could not.
package lint

import (
	"context"

	extv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"

	"github.com/crossplane/cli/v2/internal/test/discovery"
	"github.com/crossplane/cli/v2/internal/test/results"
	"github.com/crossplane/cli/v2/pkg/load"
)

// Lint discovers the test suites among the documents, validates them against the
// CRDs, and returns the results in the order of the documents.
func Lint(ctx context.Context, docs []load.Document, crds []*extv1.CustomResourceDefinition) (*results.LintResult, error) {
	findings, err := discovery.Discover(ctx, docs, crds)
	if err != nil {
		return nil, err
	}

	return Results(findings), nil
}

// Results returns the results of the findings, in order.
func Results(findings []discovery.Finding) *results.LintResult {
	testSuites := make([]*results.TestSuiteResult, 0, len(findings))

	for _, f := range findings {
		testSuites = append(testSuites, f.Result)
	}

	return results.NewLintResult(testSuites)
}
