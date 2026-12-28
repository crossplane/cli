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

// Package discovery says what each document that was loaded from the targets of a
// test command is: a test suite, validated against the CRDs of the test API, or
// something that is not one, with the result that says why.
package discovery

import (
	"context"
	"slices"

	extv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"

	"github.com/crossplane/cli/v2/internal/test/discovery/notsuite"
	"github.com/crossplane/cli/v2/internal/test/results"
	"github.com/crossplane/cli/v2/pkg/load"
	"github.com/crossplane/cli/v2/pkg/load/sourced"
	"github.com/crossplane/cli/v2/pkg/validate"
)

// A Finding is what became of one document, in the order they were found: a test
// suite, with its content, or a result that says why it is not one.
type Finding struct {
	// Suite is the test suite as it was loaded, or nil if the finding is not one.
	Suite *sourced.Resource

	// Result is the result of the finding: the validation of a test suite, or why
	// the document is not one.
	Result *results.TestSuiteResult
}

// Discover says what each document is, in the order of the documents. A test suite
// is a manifest that the CRDs have a schema for, and only the CRDs count, so a
// Deployment is not one. It is validated against them.
//
// A directory of tests can hold anything, so nothing stops the run: what is not a
// test suite is unknown, with the reason, or a warning if it looks like one with a
// mistake in it, which would otherwise go unchecked (see package notsuite).
func Discover(ctx context.Context, docs []load.Document, crds []*extv1.CustomResourceDefinition) ([]Finding, error) {
	notSuiteClassifier := notsuite.New(crds)

	// The pipeline step inputs of a Composition are not manifests of their own to
	// lint: a Composition is not a test suite.
	outcomes, err := validate.SchemaValidateDocuments(ctx, docs, crds, validate.WithoutBuiltInSchemas(), validate.WithoutPipelineInputs())
	if err != nil {
		return nil, err
	}

	// A source with a document that is not empty is not empty: only one that has
	// nothing but empty documents is said to be.
	hasData := map[string]bool{}

	for _, o := range outcomes {
		if len(o.Resources) > 0 || (o.Skipped != nil && o.Skipped.Reason != load.SkipEmpty) {
			hasData[o.Document.Source] = true
		}
	}

	var (
		findings      []Finding
		emptyReported = map[string]bool{}
	)

	for _, o := range outcomes {
		source := o.Document.Source

		switch {
		case o.Skipped == nil:
		case o.Skipped.Reason != load.SkipEmpty:
			findings = append(findings, Finding{Result: skippedResult(*o.Skipped, notSuiteClassifier)})
		case !hasData[source] && !emptyReported[source]:
			// Said once, where its first empty document is.
			emptyReported[source] = true
			findings = append(findings, Finding{Result: emptyResult(source)})
		}

		for i := range o.Resources {
			r := &o.Resources[i]

			// The CRDs have no schema for it: it is not a test suite.
			if r.Result.Status == validate.ValidationStatusMissingSchema {
				findings = append(findings, Finding{Result: notSuiteResult(r.Resource, notSuiteClassifier)})

				continue
			}

			// The errors of the schema validation, and of the checks of what it does not
			// look for. The result only builds from them: it does not check anything.
			errs := slices.Concat(r.Result.Errors, extraChecks(r.Resource))

			findings = append(findings, Finding{Suite: &r.Resource, Result: testSuiteResult(r.Resource, r.Result, errs)})
		}
	}

	return findings, nil
}

// emptyResult is the result for a file, or the standard input, that has no content:
// it is empty, has only comments, or is only {} or null.
func emptyResult(source string) *results.TestSuiteResult {
	return unknownResult(source, "no content")
}
