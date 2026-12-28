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

package validate

import (
	"context"

	extv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/crossplane/cli/v2/pkg/load"
	"github.com/crossplane/cli/v2/pkg/load/sourced"
)

// An Option configures SchemaValidateDocuments. SchemaValidate and
// SchemaValidateSourced take none: they validate as they always did.
type Option func(*options)

type options struct {
	withoutBuiltInSchemas bool
	withoutPipelineInputs bool
}

// WithoutBuiltInSchemas makes the validation use only the schemas of the CRDs
// that it is given. A resource of a type that they do not define has no schema,
// and its status is ValidationStatusMissingSchema, even if it is a type of
// Kubernetes, such as a Deployment, which is validated against the built-in
// schemas by default. It is for a caller that needs to know which resources a set
// of CRDs is about, such as a linter of the files of its own types.
func WithoutBuiltInSchemas() Option {
	return func(o *options) { o.withoutBuiltInSchemas = true }
}

// WithoutPipelineInputs stops SchemaValidateDocuments from returning each
// Composition pipeline step input as a manifest of its own, which it does by
// default, as the other loaders do, to validate them against their schemas.
func WithoutPipelineInputs() Option {
	return func(o *options) { o.withoutPipelineInputs = true }
}

// A ValidatedResource is a manifest that was decoded from a document, with the
// result of its validation.
type ValidatedResource struct {
	Resource sourced.Resource
	Result   ResourceValidationResult
}

// A DocumentResult is what became of one document: it was skipped, and Skipped says
// why, or it gave manifests, and Resources has each of them with its validation.
type DocumentResult struct {
	// Document is the document, with its source and line.
	Document load.Document

	// Skipped says why no manifest came out of the document, and is nil if it
	// gave manifests.
	Skipped *load.Skipped

	// Resources are the manifests of the document, in order, each with the result
	// of its validation. A Composition has its pipeline step inputs among them,
	// unless WithoutPipelineInputs is given.
	Resources []ValidatedResource
}

// SchemaValidateDocuments decodes the documents, as load.DecodeDocument does, and
// validates the manifests that they give, as SchemaValidateSourced does. It never
// fails on a document: one that is not a manifest, or cannot be decoded, or could not
// be read, is a skipped one, with the reason, and the others are validated. For a
// caller that reports on each document, such as a linter, or a validation that does
// not stop at the first file that is not a manifest.
//
// The results are in the order of the documents. The returned error is non-nil only
// for setup failures, as it is for SchemaValidate.
func SchemaValidateDocuments(ctx context.Context, docs []load.Document, crds []*extv1.CustomResourceDefinition, opts ...Option) ([]DocumentResult, error) {
	o := &options{}
	for _, fn := range opts {
		fn(o)
	}

	var (
		resources []sourced.Resource // every manifest, to validate in one batch
		counts    = make([]int, len(docs))
		out       = make([]DocumentResult, len(docs))
	)

	for i, d := range docs {
		// A document is decoded on its own, so that the results keep its place.
		rs, skipped := load.DecodeDocument(d, o.withoutPipelineInputs)

		out[i] = DocumentResult{Document: d, Skipped: skipped}
		counts[i] = len(rs)
		resources = append(resources, rs...)
	}

	unstructureds := make([]*unstructured.Unstructured, len(resources))
	sources := make([]string, len(resources))

	for i, r := range resources {
		unstructureds[i] = r.Unstructured
		sources[i] = r.Source
	}

	validated, err := schemaValidate(ctx, unstructureds, sources, crds, o)
	if err != nil {
		return nil, err
	}

	// validated has the result of each manifest, in the same order.
	n := 0

	for i := range out {
		for range counts[i] {
			out[i].Resources = append(out[i].Resources, ValidatedResource{Resource: resources[n], Result: validated.Resources[n]})
			n++
		}
	}

	return out, nil
}
