/*
Copyright 2024 The Crossplane Authors.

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

package load

import (
	"fmt"
	"io/fs"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/crossplane/cli/v2/pkg/load/sourced"
)

var (
	coolResource = map[string]any{
		"apiVersion": "example.org/v1alpha1",
		"kind":       "ComposedResource",
		"metadata": map[string]any{
			"annotations": map[string]any{
				"crossplane.io/composition-resource-name": "resource-a",
			},
			"name": "test-validate-a",
		},
		"spec": map[string]any{
			"coolField": "I'm cool!",
		},
	}
	coolerResource = map[string]any{
		"apiVersion": "example.org/v1alpha1",
		"kind":       "ComposedResource",
		"metadata": map[string]any{
			"annotations": map[string]any{
				"crossplane.io/composition-resource-name": "resource-b",
			},
			"name": "test-validate-b",
		},
		"spec": map[string]any{
			"coolerField": "I'm cooler!",
		},
	}
)

func TestNewLoader(t *testing.T) {
	type args struct {
		input string
	}

	type want struct {
		loader Loader
		err    error
	}

	cases := map[string]struct {
		reason string
		args   args
		want   want
	}{
		"SucessWithStdin": {
			reason: "Successfully create loader from stdin",
			args: args{
				input: "-",
			},
			want: want{
				loader: &StdinLoader{},
			},
		},
		"SucessWithFile": {
			reason: "Successfully create loader from file",
			args: args{
				input: "testdata/resources.yaml",
			},
			want: want{
				loader: &FileLoader{path: "testdata/resources.yaml"},
			},
		},
		"SucessWithDirectory": {
			reason: "Successfully create loader from directory",
			args: args{
				input: "testdata/folder",
			},
			want: want{
				loader: &FolderLoader{path: "testdata/folder"},
			},
		},
		"SucessWithMultiple": {
			reason: "Successfully create loader from multiple sources",
			args: args{
				input: "testdata/resources.yaml,testdata/folder",
			},
			want: want{
				loader: &MultiLoader{loaders: []Loader{
					&FileLoader{path: "testdata/resources.yaml"},
					&FolderLoader{path: "testdata/folder"},
				}},
			},
		},
		"ErrorWithFile": {
			reason: "Error creating loader from file that does not exist",
			args: args{
				input: "testdata/does-not-exist.yaml",
			},
			want: want{
				err: cmpopts.AnyError,
			},
		},
		"ErrorWithFolder": {
			reason: "Error creating loader from folder that does not exist",
			args: args{
				input: "testdata/does-not-exist",
			},
			want: want{
				err: cmpopts.AnyError,
			},
		},
		"ErrorWithMultiple": {
			reason: "Error creating loader from multiple sources that does not exist",
			args: args{
				input: "testdata/does-not-exist.yaml,testdata/does-not-exist",
			},
			want: want{
				err: cmpopts.AnyError,
			},
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			got, err := NewLoader(tc.args.input)
			if diff := cmp.Diff(
				tc.want.loader,
				got,
				cmpopts.IgnoreUnexported(StdinLoader{}, FileLoader{}, FolderLoader{}, MultiLoader{}),
			); diff != "" {
				t.Errorf("%s\nLoad(...): -want, +got:\n%s", tc.reason, diff)
			}

			if diff := cmp.Diff(tc.want.err, err, cmpopts.EquateErrors()); diff != "" {
				t.Errorf("%s\nLoad(...): -want error, +got error:\n%s", tc.reason, diff)
			}
		})
	}
}

func TestMultiLoaderLoad(t *testing.T) {
	type args struct {
		loaders []Loader
	}

	type want struct {
		resources []*unstructured.Unstructured
		err       error
	}

	cases := map[string]struct {
		reason string
		args   args
		want   want
	}{
		"Success": {
			reason: "Successfully load resources from file and folder loaders",
			args: args{
				loaders: []Loader{
					&FileLoader{
						path: "testdata/resources.yaml",
					},
					&FolderLoader{
						path: "testdata/folder",
					},
				},
			},
			want: want{
				resources: []*unstructured.Unstructured{
					{
						Object: coolResource,
					},
					{
						Object: coolerResource,
					},
					{
						Object: coolResource,
					},
					{
						Object: coolerResource,
					},
				},
			},
		},
		"Error": {
			reason: "Error loading resources from invalid loader",
			args: args{
				[]Loader{
					&FileLoader{
						path: "testdata/does-not-exist.yaml",
					},
				},
			},
			want: want{
				resources: nil,
				err:       cmpopts.AnyError,
			},
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			f := &MultiLoader{
				loaders: tc.args.loaders,
			}

			got, err := f.Load()
			if diff := cmp.Diff(tc.want.resources, got); diff != "" {
				t.Errorf("%s\nLoad(...): -want, +got:\n%s", tc.reason, diff)
			}

			if diff := cmp.Diff(tc.want.err, err, cmpopts.EquateErrors()); diff != "" {
				t.Errorf("%s\nLoad(...): -want error, +got error:\n%s", tc.reason, diff)
			}
		})
	}
}

func TestFileLoaderLoad(t *testing.T) {
	type args struct {
		Path string
	}

	type want struct {
		resources []*unstructured.Unstructured
		err       error
	}

	cases := map[string]struct {
		reason string
		args   args
		want   want
	}{
		"Success": {
			reason: "Successfully load resources from file",
			args: args{
				Path: "testdata/resources.yaml",
			},
			want: want{
				resources: []*unstructured.Unstructured{
					{
						Object: coolResource,
					},
					{
						Object: coolerResource,
					},
				},
			},
		},
		"Error": {
			reason: "Error loading resources from file",
			args: args{
				Path: "testdata/does-not-exist.yaml",
			},
			want: want{
				resources: nil,
				err:       cmpopts.AnyError,
			},
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			f := &FileLoader{
				path: tc.args.Path,
			}

			got, err := f.Load()
			if diff := cmp.Diff(tc.want.resources, got); diff != "" {
				t.Errorf("%s\nLoad(...): -want, +got:\n%s", tc.reason, diff)
			}

			if diff := cmp.Diff(tc.want.err, err, cmpopts.EquateErrors()); diff != "" {
				t.Errorf("%s\nLoad(...): -want error, +got error:\n%s", tc.reason, diff)
			}
		})
	}
}

func TestFolderLoaderLoad(t *testing.T) {
	type args struct {
		Path string
	}

	type want struct {
		resources []*unstructured.Unstructured
		err       error
	}

	cases := map[string]struct {
		reason string
		args   args
		want   want
	}{
		"Success": {
			reason: "Successfully load resources from folder",
			args: args{
				Path: "testdata/folder",
			},
			want: want{
				resources: []*unstructured.Unstructured{
					{
						Object: coolResource,
					},
					{
						Object: coolerResource,
					},
				},
			},
		},
		"Error": {
			reason: "Error loading resources from folder",
			args: args{
				Path: "testdata/does-not-exist",
			},
			want: want{
				resources: nil,
				err:       cmpopts.AnyError,
			},
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			f := &FolderLoader{
				path: tc.args.Path,
			}

			got, err := f.Load()
			if diff := cmp.Diff(tc.want.resources, got); diff != "" {
				t.Errorf("%s\nLoad(...): -want, +got:\n%s", tc.reason, diff)
			}

			if diff := cmp.Diff(tc.want.err, err, cmpopts.EquateErrors()); diff != "" {
				t.Errorf("%s\nLoad(...): -want error, +got error:\n%s", tc.reason, diff)
			}
		})
	}
}

func TestStreamToUnstructured(t *testing.T) {
	type args struct {
		stream             [][]byte
		skipPipelineInputs bool
	}

	type want struct {
		resources []*unstructured.Unstructured
		err       error
	}

	cases := map[string]struct {
		reason string
		args   args
		want   want
	}{
		"Success": {
			reason: "Successfully parse stream to unstructured resources",
			args: args{
				stream: [][]byte{
					[]byte("apiVersion: v1\nkind: Pod\nmetadata:\n  name: test"),
				},
			},
			want: want{
				resources: []*unstructured.Unstructured{
					{
						Object: map[string]any{
							"apiVersion": "v1",
							"kind":       "Pod",
							"metadata": map[string]any{
								"name": "test",
							},
						},
					},
				},
			},
		},
		"Error": {
			reason: "Error parsing stream to unstructured resources",
			args: args{
				stream: [][]byte{
					[]byte("this is not a yaml"),
				},
			},
			want: want{
				resources: nil,
				err:       cmpopts.AnyError,
			},
		},
		"CompositionWithPipelineResources": {
			reason: "Successfully parse Composition with pipeline input resources to unstructured resources",
			args: args{
				stream: [][]byte{
					[]byte(`
apiVersion: apiextensions.crossplane.io/v1
kind: Composition
metadata:
  name: example-composition
spec:
  compositeTypeRef:
    apiVersion: example.crossplane.io/v1alpha1
    kind: ExampleComposite
  pipeline:
    - step: patch-and-transform
      functionRef:
        name: example-function
      input:
        apiVersion: pt.fn.crossplane.io/v1beta1
        kind: Resources
        resources:
          - name: instanceNodeRole
            base:
              apiVersion: iam.aws.crossplane.io/v1beta1
              kind: Role
              spec: {}
`),
				},
			},
			want: want{
				resources: []*unstructured.Unstructured{
					{
						Object: map[string]any{
							"apiVersion": "pt.fn.crossplane.io/v1beta1",
							"kind":       "Resources",
							"resources": []any{
								map[string]any{
									"name": "instanceNodeRole",
									"base": map[string]any{
										"apiVersion": "iam.aws.crossplane.io/v1beta1",
										"kind":       "Role",
										"spec":       map[string]any{},
									},
								},
							},
						},
					},
					{
						Object: map[string]any{
							"apiVersion": "apiextensions.crossplane.io/v1",
							"kind":       "Composition",
							"metadata": map[string]any{
								"name": "example-composition",
							},
							"spec": map[string]any{
								"compositeTypeRef": map[string]any{
									"apiVersion": "example.crossplane.io/v1alpha1",
									"kind":       "ExampleComposite",
								},
								"pipeline": []any{
									map[string]any{
										"step": "patch-and-transform",
										"functionRef": map[string]any{
											"name": "example-function",
										},
										"input": map[string]any{
											"apiVersion": "pt.fn.crossplane.io/v1beta1",
											"kind":       "Resources",
											"resources": []any{
												map[string]any{
													"name": "instanceNodeRole",
													"base": map[string]any{
														"apiVersion": "iam.aws.crossplane.io/v1beta1",
														"kind":       "Role",
														"spec":       map[string]any{},
													},
												},
											},
										},
									},
								},
							},
						},
					},
				},
				err: nil,
			},
		},
		"CompositionWithoutPipelineInputs": {
			reason: "With skipPipelineInputs, return only the Composition and not its pipeline step inputs",
			args: args{
				stream: [][]byte{
					[]byte(`
apiVersion: apiextensions.crossplane.io/v1
kind: Composition
metadata:
  name: example-composition
spec:
  compositeTypeRef:
    apiVersion: example.crossplane.io/v1alpha1
    kind: ExampleComposite
  pipeline:
    - step: patch-and-transform
      functionRef:
        name: example-function
      input:
        apiVersion: pt.fn.crossplane.io/v1beta1
        kind: Resources
        resources:
          - name: instanceNodeRole
            base:
              apiVersion: iam.aws.crossplane.io/v1beta1
              kind: Role
              spec: {}
`),
				},
				skipPipelineInputs: true,
			},
			want: want{
				resources: []*unstructured.Unstructured{
					{
						Object: map[string]any{
							"apiVersion": "apiextensions.crossplane.io/v1",
							"kind":       "Composition",
							"metadata": map[string]any{
								"name": "example-composition",
							},
							"spec": map[string]any{
								"compositeTypeRef": map[string]any{
									"apiVersion": "example.crossplane.io/v1alpha1",
									"kind":       "ExampleComposite",
								},
								"pipeline": []any{
									map[string]any{
										"step": "patch-and-transform",
										"functionRef": map[string]any{
											"name": "example-function",
										},
										"input": map[string]any{
											"apiVersion": "pt.fn.crossplane.io/v1beta1",
											"kind":       "Resources",
											"resources": []any{
												map[string]any{
													"name": "instanceNodeRole",
													"base": map[string]any{
														"apiVersion": "iam.aws.crossplane.io/v1beta1",
														"kind":       "Role",
														"spec":       map[string]any{},
													},
												},
											},
										},
									},
								},
							},
						},
					},
				},
			},
		},
		"SkipEmptyDocuments": {
			reason: "Return empty unstructured array for empty documents",
			args: args{
				stream: [][]byte{{}},
			},
			want: want{
				resources: []*unstructured.Unstructured{},
			},
		},
		"SkipDocumentsWithCommentOnly": {
			reason: "Skip documents with only comments",
			args: args{
				stream: [][]byte{[]byte("# comment only\n")},
			},
			want: want{
				resources: []*unstructured.Unstructured{},
			},
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			got, err := streamToUnstructured(tc.args.stream, tc.args.skipPipelineInputs)
			if diff := cmp.Diff(tc.want.resources, got); diff != "" {
				t.Errorf("%s\nstreamToUnstructured(...): -want, +got:\n%s", tc.reason, diff)
			}

			if diff := cmp.Diff(tc.want.err, err, cmpopts.EquateErrors()); diff != "" {
				t.Errorf("%s\nstreamToUnstructured(...): -want error, +got error:\n%s", tc.reason, diff)
			}
		})
	}
}

// manifestNames describes the manifests as "Kind/name@source".
func manifestNames(manifests []sourced.Resource) []string {
	names := make([]string, 0, len(manifests))
	for _, r := range manifests {
		names = append(names, fmt.Sprintf("%s/%s@%s", r.GetKind(), r.GetName(), r.Source))
	}

	return names
}

func TestDecodeDocument(t *testing.T) {
	composition := `apiVersion: apiextensions.crossplane.io/v1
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

	type args struct {
		doc                Document
		skipPipelineInputs bool
	}

	// skip is what is expected of a skipped document: why, whether there is an
	// underlying error, and what it declares.
	type skip struct {
		reason     SkipReason
		hasErr     bool
		apiVersion string
		kind       string
		notString  bool // the apiVersion is there and is not a string
	}

	type want struct {
		manifests []string // "Kind/name@source"
		skipped   *skip
	}

	cases := map[string]struct {
		reason string
		args   args
		want   want
	}{
		"Manifest": {
			reason: "A manifest is decoded, with the source of its document, and is not skipped.",
			args:   args{doc: Document{Source: "a.yaml", Raw: []byte("apiVersion: v1\nkind: A\nmetadata:\n  name: a\n")}},
			want:   want{manifests: []string{"A/a@a.yaml"}},
		},
		"PipelineInputs": {
			reason: "A Composition's pipeline inputs come with the source of the Composition.",
			args:   args{doc: Document{Source: "c.yaml", Raw: []byte(composition)}},
			want:   want{manifests: []string{"Input/input@c.yaml", "Composition/comp@c.yaml"}},
		},
		"SkipPipelineInputs": {
			reason: "With skipPipelineInputs, only the Composition is returned.",
			args:   args{doc: Document{Source: "c.yaml", Raw: []byte(composition)}, skipPipelineInputs: true},
			want:   want{manifests: []string{"Composition/comp@c.yaml"}},
		},
		"Empty": {
			reason: "A document with no content is skipped, with no error.",
			args:   args{doc: Document{Source: "a.yaml", Raw: []byte("# only a comment\n")}},
			want:   want{skipped: &skip{reason: SkipEmpty}},
		},
		"NotManifest": {
			reason: "Valid YAML with no kind is skipped, with no error.",
			args:   args{doc: Document{Source: "a.yaml", Raw: []byte("name: ci\njobs: {}\n")}},
			want:   want{skipped: &skip{reason: SkipNotManifest}},
		},
		"NotManifestDeclaresAPIVersion": {
			reason: "A mapping with an apiVersion and no kind is not a manifest, and says what it declares.",
			args:   args{doc: Document{Source: "a.yaml", Raw: []byte("apiVersion: test.crossplane.io/v1alpha1\nspec: {}\n")}},
			want:   want{skipped: &skip{reason: SkipNotManifest, apiVersion: "test.crossplane.io/v1alpha1"}},
		},
		"NotManifestAPIVersionNotString": {
			reason: "An apiVersion that is not a string is not declared, and is not missing either.",
			args:   args{doc: Document{Source: "a.yaml", Raw: []byte("apiVersion: 5\nspec: {}\n")}},
			want:   want{skipped: &skip{reason: SkipNotManifest, notString: true}},
		},
		"NotManifestAPIVersionNull": {
			reason: "An apiVersion with no value is missing.",
			args:   args{doc: Document{Source: "a.yaml", Raw: []byte("apiVersion:\nspec: {}\n")}},
			want:   want{skipped: &skip{reason: SkipNotManifest}},
		},
		"InvalidYAML": {
			reason: "YAML that cannot be parsed is skipped, with the error of the parser.",
			args:   args{doc: Document{Source: "a.yaml", StartLine: 3, Raw: []byte("key: [unclosed\n")}},
			want:   want{skipped: &skip{reason: SkipInvalidYAML, hasErr: true}},
		},
		"ManifestFromMerge": {
			reason: "A manifest whose kind comes from a merge key is decoded, as the loaders decode it.",
			args:   args{doc: Document{Source: "a.yaml", Raw: []byte("<<: {apiVersion: v1, kind: A}\nmetadata:\n  name: a\n")}},
			want:   want{manifests: []string{"A/a@a.yaml"}},
		},
		"EmptyMapping": {
			reason: "A document that is an empty mapping is empty.",
			args:   args{doc: Document{Source: "a.yaml", Raw: []byte("{}\n")}},
			want:   want{skipped: &skip{reason: SkipEmpty}},
		},
		"List": {
			reason: "A list, such as an Ansible playbook, is not a manifest.",
			args:   args{doc: Document{Source: "play.yaml", Raw: []byte("- hosts: all\n  tasks: []\n")}},
			want:   want{skipped: &skip{reason: SkipNotMapping}},
		},
		"Scalar": {
			reason: "A single value is not a mapping either.",
			args:   args{doc: Document{Source: "a.yaml", Raw: []byte("just text\n")}},
			want:   want{skipped: &skip{reason: SkipNotMapping}},
		},
		"HelmTemplate": {
			reason: "A Helm template is YAML with a mapping as a key, which cannot be converted to JSON: it is invalid, as it is for the decoder.",
			args:   args{doc: Document{Source: "a.yaml", Raw: []byte("apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: {{ .Release.Name }}\n")}},
			want:   want{skipped: &skip{reason: SkipInvalidYAML, hasErr: true, apiVersion: "v1", kind: "ConfigMap"}},
		},
		"InvalidYAMLDeclaresATestSuite": {
			reason: "YAML that cannot be parsed says what its lines declare.",
			args:   args{doc: Document{Source: "a.yaml", Raw: []byte("apiVersion: test.crossplane.io/v1alpha1\nkind: CompositionTest\nspec: [unclosed\n")}},
			want:   want{skipped: &skip{reason: SkipInvalidYAML, hasErr: true, apiVersion: "test.crossplane.io/v1alpha1", kind: "CompositionTest"}},
		},
		"NotConvertibleWithoutKind": {
			reason: "A document with no kind that cannot be converted to JSON is invalid, not a document that is not a manifest.",
			args:   args{doc: Document{Source: "a.yaml", Raw: []byte("value: .nan\n")}},
			want:   want{skipped: &skip{reason: SkipInvalidYAML, hasErr: true}},
		},
		"Undecodable": {
			reason: "A document that has a kind but cannot be decoded is skipped, with the error of the decoder.",
			args:   args{doc: Document{Source: "a.yaml", Raw: []byte("kind: 5\n")}},
			want:   want{skipped: &skip{reason: SkipUndecodable, hasErr: true}},
		},
		"Unreadable": {
			reason: "A source that could not be read is skipped, with the error that says why.",
			args:   args{doc: Document{Source: "a.yaml", Err: fs.ErrPermission}},
			want:   want{skipped: &skip{reason: SkipUnreadable, hasErr: true}},
		},
		"UndecodableDeclares": {
			reason: "A document that has a kind but cannot be decoded says what it declares.",
			args:   args{doc: Document{Source: "a.yaml", Raw: []byte("apiVersion: apiextensions.crossplane.io/v1\nkind: Composition\nmetadata:\n  name: c\nspec:\n  pipeline: not-a-list\n")}},
			want:   want{skipped: &skip{reason: SkipUndecodable, hasErr: true, apiVersion: "apiextensions.crossplane.io/v1", kind: "Composition"}},
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			got, skipped := DecodeDocument(tc.args.doc, tc.args.skipPipelineInputs)

			if diff := cmp.Diff(tc.want.manifests, manifestNames(got), cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("%s\nDecodeDocument(...): -want, +got:\n%s", tc.reason, diff)
			}

			if (skipped != nil) != (tc.want.skipped != nil) {
				t.Fatalf("%s\nDecodeDocument(...): want skipped %v, got %v", tc.reason, tc.want.skipped, skipped)
			}

			if skipped == nil {
				return
			}

			if skipped.Reason != tc.want.skipped.reason {
				t.Errorf("%s\nDecodeDocument(...): want reason %v, got %v", tc.reason, tc.want.skipped.reason, skipped.Reason)
			}

			if (skipped.Err != nil) != tc.want.skipped.hasErr {
				t.Errorf("%s\nDecodeDocument(...): want an error %t, got %v", tc.reason, tc.want.skipped.hasErr, skipped.Err)
			}

			// The error of invalid YAML is the one of the parser, without the
			// wrapper of the unmarshaler.
			if skipped.Reason == SkipInvalidYAML && skipped.Err != nil && strings.Contains(skipped.Err.Error(), "converting YAML to JSON") {
				t.Errorf("%s\nDecodeDocument(...): want the error of the parser, got: %v", tc.reason, skipped.Err)
			}

			// What it declares, so that the caller can tell a mistake from another thing.
			if skipped.APIVersion != tc.want.skipped.apiVersion || skipped.Kind != tc.want.skipped.kind {
				t.Errorf("%s\nDecodeDocument(...): want it to declare %q and %q, got %q and %q", tc.reason, tc.want.skipped.apiVersion, tc.want.skipped.kind, skipped.APIVersion, skipped.Kind)
			}

			if skipped.APIVersionNotString != tc.want.skipped.notString {
				t.Errorf("%s\nDecodeDocument(...): want APIVersionNotString %t, got %t", tc.reason, tc.want.skipped.notString, skipped.APIVersionNotString)
			}

			// The document says where it was, so that the caller can.
			if diff := cmp.Diff(tc.args.doc, skipped.Document, cmpopts.EquateErrors()); diff != "" {
				t.Errorf("%s\nDecodeDocument(...): -want document, +got document:\n%s", tc.reason, diff)
			}
		})
	}
}

// TestDecodeDocuments tests what DecodeDocuments adds to DecodeDocument: the
// results of all the documents, in two lists. What happens to one document is
// tested in TestDecodeDocument.
func TestDecodeDocuments(t *testing.T) {
	manifest := func(source, kind, name string) Document {
		return Document{Source: source, Raw: []byte("apiVersion: v1\nkind: " + kind + "\nmetadata:\n  name: " + name + "\n")}
	}

	composition := Document{Source: "c.yaml", Raw: []byte(`apiVersion: apiextensions.crossplane.io/v1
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
`)}

	type args struct {
		docs               []Document
		skipPipelineInputs bool
	}

	type skipped struct {
		source string
		reason SkipReason
	}

	type want struct {
		manifests []string // "Kind/name@source"
		skipped   []skipped
	}

	cases := map[string]struct {
		reason string
		args   args
		want   want
	}{
		"NoDocuments": {
			reason: "No documents give no manifests and nothing skipped.",
		},
		"ManifestsOfAllTheDocuments": {
			reason: "The manifests of the documents are in the order of the documents, each with the source of its own.",
			args: args{docs: []Document{
				manifest("a.yaml", "A", "a"),
				manifest("a.yaml", "B", "b"),
				manifest("c.yaml", "C", "c"),
			}},
			want: want{manifests: []string{"A/a@a.yaml", "B/b@a.yaml", "C/c@c.yaml"}},
		},
		"SkippedOfAllTheDocuments": {
			reason: "The skipped documents are in the order of the documents, each with its own reason.",
			args: args{docs: []Document{
				{Source: "a.yaml", Raw: []byte("# only a comment\n")},
				{Source: "b.yaml", Raw: []byte("name: ci\njobs: {}\n")},
				{Source: "c.yaml", Raw: []byte("key: [unclosed\n")},
				{Source: "d.yaml", Raw: []byte("kind: 5\n")},
			}},
			want: want{skipped: []skipped{
				{source: "a.yaml", reason: SkipEmpty},
				{source: "b.yaml", reason: SkipNotManifest},
				{source: "c.yaml", reason: SkipInvalidYAML},
				{source: "d.yaml", reason: SkipUndecodable},
			}},
		},
		"TwoLists": {
			reason: "The manifests and the skipped documents are in two lists, so the order between them is not kept.",
			args: args{docs: []Document{
				manifest("a.yaml", "A", "a"),
				{Source: "b.yaml", Raw: []byte("name: ci\njobs: {}\n")},
				manifest("c.yaml", "C", "c"),
			}},
			want: want{
				manifests: []string{"A/a@a.yaml", "C/c@c.yaml"},
				skipped:   []skipped{{source: "b.yaml", reason: SkipNotManifest}},
			},
		},
		"BadDocumentDoesNotStopTheOthers": {
			reason: "A document that is skipped does not stop the ones after it.",
			args: args{docs: []Document{
				{Source: "bad.yaml", Raw: []byte("key: [unclosed\n")},
				manifest("b.yaml", "B", "b"),
			}},
			want: want{
				manifests: []string{"B/b@b.yaml"},
				skipped:   []skipped{{source: "bad.yaml", reason: SkipInvalidYAML}},
			},
		},
		"PassesSkipPipelineInputs": {
			reason: "skipPipelineInputs is the one of every document.",
			args:   args{docs: []Document{composition, manifest("b.yaml", "B", "b")}, skipPipelineInputs: true},
			want:   want{manifests: []string{"Composition/comp@c.yaml", "B/b@b.yaml"}},
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			got, gotSkipped := DecodeDocuments(tc.args.docs, tc.args.skipPipelineInputs)

			if diff := cmp.Diff(tc.want.manifests, manifestNames(got), cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("%s\nDecodeDocuments(...): -want, +got:\n%s", tc.reason, diff)
			}

			gotSkippedDescribed := make([]skipped, 0, len(gotSkipped))
			for _, s := range gotSkipped {
				gotSkippedDescribed = append(gotSkippedDescribed, skipped{source: s.Document.Source, reason: s.Reason})
			}

			if diff := cmp.Diff(tc.want.skipped, gotSkippedDescribed, cmpopts.EquateEmpty(), cmp.AllowUnexported(skipped{})); diff != "" {
				t.Errorf("%s\nDecodeDocuments(...): -want skipped, +got skipped:\n%s", tc.reason, diff)
			}
		})
	}
}
