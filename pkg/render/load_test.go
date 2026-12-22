/*
Copyright 2023 The Crossplane Authors.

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

package render

import (
	"embed"
	"encoding/json"
	"testing"
	"testing/fstest"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"
	"github.com/spf13/afero"
	corev1 "k8s.io/api/core/v1"
	v1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	runtime "k8s.io/apimachinery/pkg/runtime"

	"github.com/crossplane/crossplane-runtime/v2/pkg/resource/unstructured/composed"
	"github.com/crossplane/crossplane-runtime/v2/pkg/resource/unstructured/composite"
	"github.com/crossplane/crossplane-runtime/v2/pkg/test"

	apiextensionsv1 "github.com/crossplane/crossplane/apis/v2/apiextensions/v1"
	opsv1alpha1 "github.com/crossplane/crossplane/apis/v2/ops/v1alpha1"
	pkgv1 "github.com/crossplane/crossplane/apis/v2/pkg/v1"
)

//go:embed testdata
var testdatafs embed.FS

func TestLoadCompositeResource(t *testing.T) {
	fs := afero.FromIOFS{FS: testdatafs}

	type want struct {
		xr  *composite.Unstructured
		err error
	}

	cases := map[string]struct {
		file string
		want want
	}{
		"Success": {
			file: "testdata/xr.yaml",
			want: want{
				xr: &composite.Unstructured{
					Object: MustLoadJSON(`{
							"apiVersion": "nop.example.org/v1alpha1",
							"kind": "XNopResource",
							"metadata": {
								"name": "test-render"
							},
							"spec": {
								"coolField": "I'm cool!"
							}
						}`),
				},
			},
		},
		"NoSuchFile": {
			file: "testdata/nonexist.yaml",
			want: want{
				err: cmpopts.AnyError,
			},
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			xr, err := LoadCompositeResource(fs, tc.file)

			if diff := cmp.Diff(tc.want.xr, xr, test.EquateConditions()); diff != "" {
				t.Errorf("LoadCompositeResource(..), -want, +got:\n%s", diff)
			}

			if diff := cmp.Diff(tc.want.err, err, cmpopts.EquateErrors()); diff != "" {
				t.Errorf("LoadCompositeResource(..), -want, +got:\n%s", diff)
			}
		})
	}
}

func TestLoadXRD(t *testing.T) {
	fs := afero.FromIOFS{FS: testdatafs}

	type want struct {
		xrd *apiextensionsv1.CompositeResourceDefinition
		err error
	}

	cases := map[string]struct {
		file string
		want want
	}{
		"Success": {
			file: "testdata/xrd.yaml",
			want: want{
				xrd: &apiextensionsv1.CompositeResourceDefinition{
					Kind:       apiextensionsv1.CompositeResourceDefinitionKind,
					APIVersion: apiextensionsv1.SchemeGroupVersion.String(),
					Name:       "xnopresources.nop.example.org",
					Spec: apiextensionsv1.CompositeResourceDefinitionSpec{
						Group: "nop.example.org",
						Names: v1.CustomResourceDefinitionNames{
							Kind:       "XNopResource",
							Plural:     "xnopresources",
							Singular:   "xnopresource",
							ShortNames: []string{"xnr"},
						},
						Versions: []apiextensionsv1.CompositeResourceDefinitionVersion{
							{
								Name:   "v1",
								Served: true,
								Schema: &apiextensionsv1.CompositeResourceValidation{
									OpenAPIV3Schema: runtime.RawExtension{
										Raw: []byte(`{"description":"A test resource","properties":{"spec":{"properties":{"coolField":{"type":"string"}},"type":"object"}},"type":"object"}`),
									},
								},
							},
						},
					},
				},
			},
		},
		"NoSuchFile": {
			file: "testdata/nonexist.yaml",
			want: want{
				err: cmpopts.AnyError,
			},
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			xrd, err := LoadXRD(fs, tc.file)

			if diff := cmp.Diff(tc.want.xrd, xrd, test.EquateConditions()); diff != "" {
				t.Errorf("LoadXRD(..), -want, +got:\n%s", diff)
			}

			if diff := cmp.Diff(tc.want.err, err, cmpopts.EquateErrors()); diff != "" {
				t.Errorf("LoadXRD(..), -want, +got:\n%s", diff)
			}
		})
	}
}

func TestLoadComposition(t *testing.T) {
	fs := afero.FromIOFS{FS: testdatafs}

	type want struct {
		comp *apiextensionsv1.Composition
		err  error
	}

	cases := map[string]struct {
		file string
		want want
	}{
		"Success": {
			file: "testdata/composition.yaml",
			want: want{
				comp: &apiextensionsv1.Composition{
					Kind:       apiextensionsv1.CompositionKind,
					APIVersion: apiextensionsv1.SchemeGroupVersion.String(),
					Name:       "xnopresources.nop.example.org",
					Spec: apiextensionsv1.CompositionSpec{
						CompositeTypeRef: apiextensionsv1.TypeReference{
							APIVersion: "nop.example.org/v1alpha1",
							Kind:       "XNopResource",
						},
						Mode: apiextensionsv1.CompositionModePipeline,
						Pipeline: []apiextensionsv1.PipelineStep{{
							Step:        "be-a-dummy",
							FunctionRef: &apiextensionsv1.FunctionReference{Name: "function-dummy"},
						}},
					},
				},
			},
		},
		"NoSuchFile": {
			file: "testdata/nonexist.yaml",
			want: want{
				err: cmpopts.AnyError,
			},
		},
		"NotAComposition": {
			file: "testdata/xr.yaml",
			want: want{
				err: cmpopts.AnyError,
			},
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			xr, err := LoadComposition(fs, tc.file)

			if diff := cmp.Diff(tc.want.comp, xr, test.EquateConditions()); diff != "" {
				t.Errorf("LoadComposition(..), -want, +got:\n%s", diff)
			}

			if diff := cmp.Diff(tc.want.err, err, cmpopts.EquateErrors()); diff != "" {
				t.Errorf("LoadComposition(..), -want, +got:\n%s", diff)
			}
		})
	}
}

func TestLoadFunctions(t *testing.T) {
	fs := afero.FromIOFS{FS: testdatafs}

	type want struct {
		fns []pkgv1.Function
		err error
	}

	cases := map[string]struct {
		file string
		want want
	}{
		"Success": {
			file: "testdata/functions.yaml",
			want: want{
				fns: []pkgv1.Function{
					{
						Kind:       pkgv1.FunctionKind,
						APIVersion: pkgv1.SchemeGroupVersion.String(),
						Name:       "function-auto-ready",
						Annotations: map[string]string{
							AnnotationKeyRuntime:              string(AnnotationValueRuntimeDocker),
							AnnotationKeyRuntimeDockerCleanup: string(AnnotationValueRuntimeDockerCleanupOrphan),
						},
						Spec: pkgv1.FunctionSpec{
							PackageSpec: pkgv1.PackageSpec{
								Package: "xpkg.crossplane.io/crossplane-contrib/function-auto-ready:v0.1.2",
							},
						},
					},
					{
						Kind:       pkgv1.FunctionKind,
						APIVersion: pkgv1.SchemeGroupVersion.String(),
						Name:       "function-dummy",
						Annotations: map[string]string{
							AnnotationKeyRuntime:                  string(AnnotationValueRuntimeDevelopment),
							AnnotationKeyRuntimeDevelopmentTarget: "localhost:9444",
						},
						Spec: pkgv1.FunctionSpec{
							PackageSpec: pkgv1.PackageSpec{
								Package: "xpkg.crossplane.io/crossplane-contrib/function-dummy:v0.4.1",
							},
						},
					},
					{
						Kind:       pkgv1.FunctionKind,
						APIVersion: pkgv1.SchemeGroupVersion.String(),
						Name:       "function-auto-ready",
						Annotations: map[string]string{
							AnnotationKeyRuntime:               string(AnnotationValueRuntimeDocker),
							AnnotationKeyRuntimeDockerCleanup:  string(AnnotationValueRuntimeDockerCleanupOrphan),
							AnnotationKeyRuntimeNamedContainer: "function-auto-ready",
						},
						Spec: pkgv1.FunctionSpec{
							PackageSpec: pkgv1.PackageSpec{
								Package: "xpkg.crossplane.io/crossplane-contrib/function-auto-ready:v0.1.2",
							},
						},
					},
				},
			},
		},
		"NoSuchFile": {
			file: "testdata/nonexist.yaml",
			want: want{
				err: cmpopts.AnyError,
			},
		},
		"NotAFunction": {
			file: "testdata/xr.yaml",
			want: want{
				err: cmpopts.AnyError,
			},
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			xr, err := LoadFunctions(fs, tc.file)

			if diff := cmp.Diff(tc.want.fns, xr, test.EquateConditions()); diff != "" {
				t.Errorf("LoadFunctions(..), -want, +got:\n%s", diff)
			}

			if diff := cmp.Diff(tc.want.err, err, cmpopts.EquateErrors()); diff != "" {
				t.Errorf("LoadFunctions(..), -want, +got:\n%s", diff)
			}
		})
	}
}

func TestLoadCredentials(t *testing.T) {
	fs := afero.FromIOFS{FS: testdatafs}

	type want struct {
		secrets []corev1.Secret
		err     string
	}

	cases := map[string]struct {
		file string
		want want
	}{
		"Success": {
			file: "testdata/credentials.yaml",
			want: want{
				secrets: []corev1.Secret{
					{
						APIVersion: "v1", Kind: "Secret",
						Name: "creds-a",
						Data: map[string][]byte{"token": []byte("secret")},
					},
					{
						APIVersion: "v1", Kind: "Secret",
						Name:       "creds-b",
						StringData: map[string]string{"password": "hunter2"},
					},
				},
			},
		},
		"ConfigMapWithPlainTextData": {
			file: "testdata/credentials-configmap.yaml",
			want: want{
				err: `credentials document "not-a-secret" has apiVersion "v1" and kind "ConfigMap"; set apiVersion: v1 and kind: Secret`,
			},
		},
		"DeploymentWithNoData": {
			file: "testdata/credentials-deployment.yaml",
			want: want{
				err: `credentials document "not-a-secret" has apiVersion "apps/v1" and kind "Deployment"; set apiVersion: v1 and kind: Secret`,
			},
		},
		"MissingKind": {
			file: "testdata/credentials-missing-kind.yaml",
			want: want{
				err: `credentials document "creds" has apiVersion "v1" and kind ""; set apiVersion: v1 and kind: Secret`,
			},
		},
		"MissingAPIVersion": {
			file: "testdata/credentials-missing-apiversion.yaml",
			want: want{
				err: `credentials document "creds" has apiVersion "" and kind "Secret"; set apiVersion: v1 and kind: Secret`,
			},
		},
		"WrongAPIVersion": {
			file: "testdata/credentials-wrong-apiversion.yaml",
			want: want{
				err: `credentials document "creds" has apiVersion "v2" and kind "Secret"; set apiVersion: v1 and kind: Secret`,
			},
		},
		"Unnamed": {
			file: "testdata/credentials-unnamed.yaml",
			want: want{
				err: `unnamed credentials document has apiVersion "v1" and kind "ConfigMap"; set apiVersion: v1 and kind: Secret`,
			},
		},
		"SecretWithInvalidBase64Data": {
			file: "testdata/credentials-invalid-base64.yaml",
			want: want{
				err: "cannot parse YAML secret manifest: error unmarshaling JSON: while decoding JSON: json: cannot unmarshal string into Go struct field .data.token of type []uint8: illegal base64 data at input byte 3",
			},
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			secrets, err := LoadCredentials(fs, tc.file)

			if diff := cmp.Diff(tc.want.secrets, secrets); diff != "" {
				t.Errorf("LoadCredentials(..), -want, +got:\n%s", diff)
			}

			gotErr := ""
			if err != nil {
				gotErr = err.Error()
			}
			if diff := cmp.Diff(tc.want.err, gotErr); diff != "" {
				t.Errorf("LoadCredentials(..), -want error, +got error:\n%s", diff)
			}
		})
	}
}

func TestLoadObservedResources(t *testing.T) {
	fs := afero.FromIOFS{FS: testdatafs}

	type want struct {
		ors []composed.Unstructured
		err error
	}

	cases := map[string]struct {
		reason string
		file   string
		want   want
	}{
		"Success": {
			reason: "Each document should load as an observed resource.",
			file:   "testdata/observed.yaml",
			want: want{
				ors: []composed.Unstructured{
					{
						Object: MustLoadJSON(`{
							"apiVersion": "example.org/v1alpha1",
							"kind": "ComposedResource",
							"metadata": {
								"name": "test-render-a",
								"annotations": {
									"crossplane.io/composition-resource-name": "resource-a"
								}
							},
							"spec": {
								"coolField": "I'm cool!"
							}
						}`),
					},
					{
						Object: MustLoadJSON(`{
							"apiVersion": "example.org/v1alpha1",
							"kind": "ComposedResource",
							"metadata": {
								"name": "test-render-b",
								"annotations": {
									"crossplane.io/composition-resource-name": "resource-b"
								}
							},
							"spec": {
								"coolerField": "I'm cooler!"
							}
						}`),
					},
				},
			},
		},
		"RenderOutput": {
			reason: "Documents render adds to its output aren't composed resources, so they should be skipped.",
			file:   "testdata/observed-render-output.yaml",
			want: want{
				ors: []composed.Unstructured{
					{
						Object: MustLoadJSON(`{
							"apiVersion": "example.org/v1alpha1",
							"kind": "ComposedResource",
							"metadata": {
								"name": "test-render-a"
							}
						}`),
					},
				},
			},
		},
		"NoSuchFile": {
			reason: "A missing file should return an error.",
			file:   "testdata/nonexist.yaml",
			want: want{
				err: cmpopts.AnyError,
			},
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			xr, err := LoadObservedResources(fs, tc.file)

			if diff := cmp.Diff(tc.want.ors, xr, test.EquateConditions()); diff != "" {
				t.Errorf("\n%s\nLoadObservedResources(..), -want, +got:\n%s", tc.reason, diff)
			}

			if diff := cmp.Diff(tc.want.err, err, cmpopts.EquateErrors()); diff != "" {
				t.Errorf("\n%s\nLoadObservedResources(..), -want, +got:\n%s", tc.reason, diff)
			}
		})
	}
}

func TestLoadRequiredResources(t *testing.T) {
	fs := afero.FromIOFS{FS: testdatafs}

	type args struct {
		file string
		fs   afero.Fs
	}

	type want struct {
		out []unstructured.Unstructured
		err error
	}

	cases := map[string]struct {
		args args
		want want
	}{
		"Success": {
			args: args{
				file: "testdata/extra-resources.yaml",
				fs:   fs,
			},
			want: want{
				out: []unstructured.Unstructured{
					{
						Object: MustLoadJSON(`{
							"apiVersion": "example.org/v1alpha1",
							"kind": "RequiredResourceA",
							"metadata": {
								"name": "test-extra-a",
								"annotations": {
									"some-annotation": "some-value"
								}
							},
							"spec": {
								"coolField": "I'm cool!"
							}
						}`),
					},
					{
						Object: MustLoadJSON(`{
							"apiVersion": "example.org/v1",
							"kind": "RequiredResourceB",
							"metadata": {
								"name": "test-extra-b",
								"annotations": {
									"some-other-annotation": "some-other-value"
								},
								"labels": {
									"some-label": "another-value"
								}
							},
							"spec": {
								"coolerField": "I'm cooler!"
							}
						}`),
					},
				},
			},
		},
		"NoSuchFile": {
			args: args{
				file: "testdata/nonexist.yaml",
				fs:   fs,
			},
			want: want{
				err: cmpopts.AnyError,
			},
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			f, err := LoadRequiredResources(tc.args.fs, tc.args.file)

			if diff := cmp.Diff(tc.want.out, f, test.EquateConditions()); diff != "" {
				t.Errorf("LoadRequiredResources(..), -want, +got:\n%s", diff)
			}

			if diff := cmp.Diff(tc.want.err, err, cmpopts.EquateErrors()); diff != "" {
				t.Errorf("LoadRequiredResources(..), -want, +got:\n%s", diff)
			}
		})
	}
}

func TestLoadYAMLStream(t *testing.T) {
	type args struct {
		file string
		fs   afero.Fs
	}

	type want struct {
		out [][]byte
		err error
	}

	cases := map[string]struct {
		args args
		want want
	}{
		"Success": {
			args: args{
				file: "testdata/observed.yaml",
				fs: afero.FromIOFS{
					FS: fstest.MapFS{
						"testdata/observed.yaml": &fstest.MapFile{
							Data: []byte(`---
test: "test"
---
test: "test2"
`),
						},
					},
				},
			},
			want: want{
				out: [][]byte{
					[]byte("---\ntest: \"test\"\n"),
					[]byte("test: \"test2\"\n"),
				},
			},
		},
		"NoSuchFile": {
			args: args{
				file: "testdata/nonexist.yaml",
				fs:   afero.FromIOFS{FS: fstest.MapFS{}},
			},
			want: want{
				err: cmpopts.AnyError,
			},
		},
		"SuccessWithSubdirectory": {
			args: args{
				file: "testdata",
				fs: afero.FromIOFS{FS: fstest.MapFS{
					"testdata/file-1.yaml": &fstest.MapFile{
						Data: []byte(`---
test: "file-1"
`),
					},
					"testdata/file-2.yaml": &fstest.MapFile{
						Data: []byte(`---
test: "file-2"
`),
					},
					"testdata/file-3.txt": &fstest.MapFile{
						Data: []byte(`THIS SHOULD NOT BE LOADED`),
					},
					"testdata/subdir/file-4.yaml": &fstest.MapFile{
						Data: []byte(`THIS IS IN A SUBDIRECTORY AND SHOULD NOT BE LOADED`),
					},
				}},
			},
			want: want{
				out: [][]byte{
					[]byte("---\ntest: \"file-1\"\n"),
					[]byte("---\ntest: \"file-2\"\n"),
				},
			},
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			f, err := LoadYAMLStream(tc.args.fs, tc.args.file)

			if diff := cmp.Diff(tc.want.out, f, cmpopts.AcyclicTransformer("string", func(in []byte) string {
				return string(in)
			})); diff != "" {
				t.Errorf("LoadYAMLStreamFromFile(..), -want, +got:\n%s", diff)
			}

			if diff := cmp.Diff(tc.want.err, err, cmpopts.EquateErrors()); diff != "" {
				t.Errorf("LoadYAMLStreamFromFile(..), -want, +got:\n%s", diff)
			}
		})
	}
}

func MustLoadJSON(j string) map[string]any {
	out := make(map[string]any)
	if err := json.Unmarshal([]byte(j), &out); err != nil {
		panic(err)
	}

	return out
}

func TestLoadOperation(t *testing.T) {
	type args struct {
		fs   afero.Fs
		path string
	}
	type want struct {
		op  *opsv1alpha1.Operation
		err error
	}

	invalidYAML := "invalid: yaml: content: ["

	notAnOperationYAML := `apiVersion: v1
kind: ConfigMap
metadata:
  name: test-data
data:
  foo: bar`

	cronOperationYAML := `apiVersion: ops.crossplane.io/v1alpha1
kind: CronOperation
metadata:
  name: test-operation
spec:
  schedule: "*/5 * * * *"
  operationTemplate:
    spec:
      mode: Pipeline
      pipeline:
      - step: test-step
        functionRef:
          name: test-function`

	watchOperationYAML := `apiVersion: ops.crossplane.io/v1alpha1
kind: WatchOperation
metadata:
  name: test-operation
spec:
  watch:
    apiVersion: v1
    kind: Secret
    matchLabels:
      foo: bar
  operationTemplate:
    spec:
      mode: Pipeline
      pipeline:
      - step: test-step
        functionRef:
          name: test-function`

	wrongVersionYAML := `apiVersion: ops.crossplane.io/v1beta1
kind: Operation
metadata:
  name: test-op
spec:
  mode: Pipeline
  pipeline:
  - step: test-step
    functionRef:
      name: test-function`

	validOperationYAML := `apiVersion: ops.crossplane.io/v1alpha1
kind: Operation
metadata:
  name: test-operation
spec:
  mode: Pipeline
  pipeline:
  - step: test-step
    functionRef:
      name: test-function`

	validOperation := &opsv1alpha1.Operation{
		APIVersion: "ops.crossplane.io/v1alpha1",
		Kind:       "Operation",
		Name:       "test-operation",
		Spec: opsv1alpha1.OperationSpec{
			Mode: opsv1alpha1.OperationModePipeline,
			Pipeline: []opsv1alpha1.PipelineStep{
				{
					Step: "test-step",
					FunctionRef: &opsv1alpha1.FunctionReference{
						Name: "test-function",
					},
				},
			},
		},
	}

	cases := map[string]struct {
		reason string
		args   args
		want   want
	}{
		"FileNotFound": {
			reason: "Should return an error if the operation file doesn't exist",
			args: args{
				fs:   afero.NewMemMapFs(),
				path: "nonexistent.yaml",
			},
			want: want{
				err: cmpopts.AnyError,
			},
		},
		"InvalidYAML": {
			reason: "Should return an error if the file contains invalid YAML",
			args: args{
				fs: func() afero.Fs {
					fs := afero.NewMemMapFs()
					_ = afero.WriteFile(fs, "invalid.yaml", []byte(invalidYAML), 0o644)
					return fs
				}(),
				path: "invalid.yaml",
			},
			want: want{
				err: cmpopts.AnyError,
			},
		},
		"WrongKind": {
			reason: "Should return an error if the resource is not an Operation",
			args: args{
				fs: func() afero.Fs {
					fs := afero.NewMemMapFs()
					_ = afero.WriteFile(fs, "notop.yaml", []byte(notAnOperationYAML), 0o644)
					return fs
				}(),
				path: "notop.yaml",
			},
			want: want{
				err: cmpopts.AnyError,
			},
		},
		"WrongAPIVersion": {
			reason: "Should return an error if the API version is not supported",
			args: args{
				fs: func() afero.Fs {
					fs := afero.NewMemMapFs()
					_ = afero.WriteFile(fs, "wrongversion.yaml", []byte(wrongVersionYAML), 0o644)
					return fs
				}(),
				path: "wrongversion.yaml",
			},
			want: want{
				err: cmpopts.AnyError,
			},
		},
		"ValidOperation": {
			reason: "Should successfully load a valid Operation",
			args: args{
				fs: func() afero.Fs {
					fs := afero.NewMemMapFs()
					_ = afero.WriteFile(fs, "operation.yaml", []byte(validOperationYAML), 0o644)
					return fs
				}(),
				path: "operation.yaml",
			},
			want: want{
				op: validOperation,
			},
		},
		"ValidCronOperation": {
			reason: "Should successfully load a valid Operation from a CronOperation",
			args: args{
				fs: func() afero.Fs {
					fs := afero.NewMemMapFs()
					_ = afero.WriteFile(fs, "cronoperation.yaml", []byte(cronOperationYAML), 0o644)
					return fs
				}(),
				path: "cronoperation.yaml",
			},
			want: want{
				op: validOperation,
			},
		},
		"ValidWatchOperation": {
			reason: "Should successfully load a valid Operation from a WatchOperation without injecting watched resource",
			args: args{
				fs: func() afero.Fs {
					fs := afero.NewMemMapFs()
					_ = afero.WriteFile(fs, "watchoperation.yaml", []byte(watchOperationYAML), 0o644)
					return fs
				}(),
				path: "watchoperation.yaml",
			},
			want: want{
				op: validOperation,
			},
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			got, err := LoadOperation(tc.args.fs, tc.args.path)
			if diff := cmp.Diff(tc.want.err, err, cmpopts.EquateErrors()); diff != "" {
				t.Errorf("\n%s\nLoadOperation(...): -want error, +got error:\n%s", tc.reason, diff)
			}
			if diff := cmp.Diff(tc.want.op, got); diff != "" {
				t.Errorf("\n%s\nLoadOperation(...): -want, +got:\n%s", tc.reason, diff)
			}
		})
	}
}
