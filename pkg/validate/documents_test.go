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
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"
	extv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"

	"github.com/crossplane/cli/v2/pkg/load"
)

func TestSchemaValidateDocuments(t *testing.T) {
	const (
		validYAML = `apiVersion: test.org/v1alpha1
kind: Test
metadata:
  name: valid
spec:
  replicas: 1
`
		invalidYAML = `apiVersion: test.org/v1alpha1
kind: Test
metadata:
  name: invalid
spec:
  replicas: not-an-int
`
		deploymentYAML = `apiVersion: apps/v1
kind: Deployment
metadata:
  name: workload
`
		compositionYAML = `apiVersion: apiextensions.crossplane.io/v1
kind: Composition
metadata:
  name: comp
spec:
  compositeTypeRef:
    apiVersion: example.org/v1
    kind: XExample
  mode: Pipeline
  pipeline:
  - step: one
    functionRef:
      name: function-one
    input:
      apiVersion: example.org/v1
      kind: Input
      metadata:
        name: input
`
	)

	doc := func(source, raw string) load.Document {
		return load.Document{Source: source, StartLine: 1, Raw: []byte(raw)}
	}

	reason := func(r load.SkipReason) *load.SkipReason { return &r }

	type args struct {
		docs []load.Document
		opts []Option
	}

	// want is what is expected of a document: where it is from, why it was
	// skipped, if it was, and the name and the status of each of its manifests.
	type want struct {
		source   string
		skipped  *load.SkipReason
		names    []string
		statuses []ValidationStatus
	}

	cases := map[string]struct {
		reason string
		args   args
		want   []want
	}{
		"NoDocuments": {
			reason: "No documents give no results.",
		},
		"ValidAndInvalid": {
			reason: "Each manifest is validated, and its result has the source of its document.",
			args:   args{docs: []load.Document{doc("a.yaml", validYAML), doc("dir/b.yaml", invalidYAML)}},
			want: []want{
				{source: "a.yaml", names: []string{"valid"}, statuses: []ValidationStatus{ValidationStatusValid}},
				{source: "dir/b.yaml", names: []string{"invalid"}, statuses: []ValidationStatus{ValidationStatusInvalid}},
			},
		},
		"SkippedDocuments": {
			reason: "A document that is not a manifest is skipped, with the reason, and does not stop the others.",
			args: args{docs: []load.Document{
				doc("empty.yaml", "# nothing\n"),
				doc("ci.yaml", "name: ci\njobs: {}\n"),
				doc("bad.yaml", "key: [unclosed\n"),
				doc("kind.yaml", "kind: 5\n"),
				doc("ok.yaml", validYAML),
			}},
			want: []want{
				{source: "empty.yaml", skipped: reason(load.SkipEmpty)},
				{source: "ci.yaml", skipped: reason(load.SkipNotManifest)},
				{source: "bad.yaml", skipped: reason(load.SkipInvalidYAML)},
				{source: "kind.yaml", skipped: reason(load.SkipUndecodable)},
				{source: "ok.yaml", names: []string{"valid"}, statuses: []ValidationStatus{ValidationStatusValid}},
			},
		},
		"InOrder": {
			reason: "The results are in the order of the documents, whatever each is.",
			args:   args{docs: []load.Document{doc("a.yaml", invalidYAML), doc("b.yaml", "name: ci\n"), doc("c.yaml", validYAML)}},
			want: []want{
				{source: "a.yaml", names: []string{"invalid"}, statuses: []ValidationStatus{ValidationStatusInvalid}},
				{source: "b.yaml", skipped: reason(load.SkipNotManifest)},
				{source: "c.yaml", names: []string{"valid"}, statuses: []ValidationStatus{ValidationStatusValid}},
			},
		},
		"PipelineInputs": {
			reason: "By default, a Composition gives its pipeline inputs as manifests of their own, before it.",
			args:   args{docs: []load.Document{doc("c.yaml", compositionYAML)}},
			want: []want{{
				source:   "c.yaml",
				names:    []string{"input", "comp"},
				statuses: []ValidationStatus{ValidationStatusMissingSchema, ValidationStatusMissingSchema},
			}},
		},
		"WithoutPipelineInputs": {
			reason: "With the option, a Composition gives only itself.",
			args:   args{docs: []load.Document{doc("c.yaml", compositionYAML)}, opts: []Option{WithoutPipelineInputs()}},
			want: []want{{
				source:   "c.yaml",
				names:    []string{"comp"},
				statuses: []ValidationStatus{ValidationStatusMissingSchema},
			}},
		},
		"BuiltInSchemasByDefault": {
			reason: "A type of Kubernetes is validated against the built-in schemas, as it is by the other functions.",
			args:   args{docs: []load.Document{doc("d.yaml", deploymentYAML)}},
			want:   []want{{source: "d.yaml", names: []string{"workload"}, statuses: []ValidationStatus{ValidationStatusValid}}},
		},
		"WithoutBuiltInSchemas": {
			reason: "With the option, a type of Kubernetes has no schema, as the CRDs do not define it.",
			args:   args{docs: []load.Document{doc("d.yaml", deploymentYAML)}, opts: []Option{WithoutBuiltInSchemas()}},
			want:   []want{{source: "d.yaml", names: []string{"workload"}, statuses: []ValidationStatus{ValidationStatusMissingSchema}}},
		},
		"TypesOfTheCRDsAreStillValidated": {
			reason: "With the option, the types that the CRDs define are validated as they are without it, in the order of the documents.",
			args: args{
				docs: []load.Document{doc("a.yaml", invalidYAML), doc("b.yaml", deploymentYAML), doc("c.yaml", validYAML)},
				opts: []Option{WithoutBuiltInSchemas()},
			},
			want: []want{
				{source: "a.yaml", names: []string{"invalid"}, statuses: []ValidationStatus{ValidationStatusInvalid}},
				{source: "b.yaml", names: []string{"workload"}, statuses: []ValidationStatus{ValidationStatusMissingSchema}},
				{source: "c.yaml", names: []string{"valid"}, statuses: []ValidationStatus{ValidationStatusValid}},
			},
		},
	}

	crds := []*extv1.CustomResourceDefinition{testCRD}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			got, err := SchemaValidateDocuments(t.Context(), tc.args.docs, crds, tc.args.opts...)
			if err != nil {
				t.Fatalf("%s\nSchemaValidateDocuments(...): unexpected error: %v", tc.reason, err)
			}

			projected := make([]want, 0, len(got))

			for _, r := range got {
				w := want{source: r.Document.Source}
				if r.Skipped != nil {
					w.skipped = reason(r.Skipped.Reason)
				}

				for _, v := range r.Resources {
					w.names = append(w.names, v.Resource.GetName())
					w.statuses = append(w.statuses, v.Result.Status)

					// The result says which file to fix.
					if v.Result.Source != r.Document.Source || v.Resource.Source != r.Document.Source {
						t.Errorf("%s\nSchemaValidateDocuments(...): want the source %q in the resource and in its result, got %q and %q", tc.reason, r.Document.Source, v.Resource.Source, v.Result.Source)
					}
				}

				projected = append(projected, w)
			}

			if diff := cmp.Diff(tc.want, projected, cmp.AllowUnexported(want{}), cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("%s\nSchemaValidateDocuments(...): -want, +got:\n%s", tc.reason, diff)
			}
		})
	}
}
