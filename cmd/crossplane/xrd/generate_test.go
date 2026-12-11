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

package xrd

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"
	"github.com/spf13/afero"
	extv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/yaml"

	"github.com/crossplane/crossplane-runtime/v2/pkg/errors"
	"github.com/crossplane/crossplane-runtime/v2/pkg/test"

	v2 "github.com/crossplane/crossplane/apis/v2/apiextensions/v2"
)

func TestNewXRDFromExample(t *testing.T) {
	type args struct {
		inputYAML    string
		customPlural string
	}

	type want struct {
		xrd *v2.CompositeResourceDefinition
		err error
	}

	cases := map[string]struct {
		args args
		want want
	}{
		"ClusterScopedXR": {
			args: args{
				inputYAML: `
apiVersion: aws.u5d.io/v1
kind: XEKS
metadata:
  name: test
spec:
  parameters:
    id: test
    region: eu-central-1
`,
				customPlural: "xeks",
			},
			want: want{
				xrd: &v2.CompositeResourceDefinition{
					APIVersion: "apiextensions.crossplane.io/v2",
					Kind:       "CompositeResourceDefinition",
					Name:       "xeks.aws.u5d.io",
					Spec: v2.CompositeResourceDefinitionSpec{
						Group: "aws.u5d.io",
						Scope: v2.CompositeResourceScopeCluster,
						Names: extv1.CustomResourceDefinitionNames{
							Categories: []string{"crossplane"},
							Kind:       "XEKS",
							Plural:     "xeks",
						},
						Versions: []v2.CompositeResourceDefinitionVersion{
							{
								Name:          "v1",
								Referenceable: true,
								Served:        true,
								Schema: &v2.CompositeResourceValidation{
									OpenAPIV3Schema: jsonSchemaPropsToRawExtension(&extv1.JSONSchemaProps{
										Description: "XEKS is the Schema for the XEKS API.",
										Type:        "object",
										Properties: map[string]extv1.JSONSchemaProps{
											"spec": {
												Description: "XEKSSpec defines the desired state of XEKS.",
												Type:        "object",
												Properties: map[string]extv1.JSONSchemaProps{
													"parameters": {
														Type: "object",
														Properties: map[string]extv1.JSONSchemaProps{
															"id":     {Type: "string"},
															"region": {Type: "string"},
														},
													},
												},
											},
											"status": {
												Description: "XEKSStatus defines the observed state of XEKS.",
												Type:        "object",
											},
										},
										Required: []string{"spec"},
									}),
								},
							},
						},
					},
				},
			},
		},
		"NamespaceScopedXRC": {
			args: args{
				inputYAML: `
apiVersion: aws.u5d.io/v1
kind: EKS
metadata:
  name: test
  namespace: test-namespace
spec:
  parameters:
    id: test
    region: eu-central-1
`,
				customPlural: "eks",
			},
			want: want{
				xrd: &v2.CompositeResourceDefinition{
					APIVersion: "apiextensions.crossplane.io/v2",
					Kind:       "CompositeResourceDefinition",
					Name:       "eks.aws.u5d.io",
					Spec: v2.CompositeResourceDefinitionSpec{
						Group: "aws.u5d.io",
						Scope: v2.CompositeResourceScopeNamespaced,
						Names: extv1.CustomResourceDefinitionNames{
							Categories: []string{"crossplane"},
							Kind:       "EKS",
							Plural:     "eks",
						},
						Versions: []v2.CompositeResourceDefinitionVersion{
							{
								Name:          "v1",
								Referenceable: true,
								Served:        true,
								Schema: &v2.CompositeResourceValidation{
									OpenAPIV3Schema: jsonSchemaPropsToRawExtension(&extv1.JSONSchemaProps{
										Description: "EKS is the Schema for the EKS API.",
										Type:        "object",
										Properties: map[string]extv1.JSONSchemaProps{
											"spec": {
												Description: "EKSSpec defines the desired state of EKS.",
												Type:        "object",
												Properties: map[string]extv1.JSONSchemaProps{
													"parameters": {
														Type: "object",
														Properties: map[string]extv1.JSONSchemaProps{
															"id":     {Type: "string"},
															"region": {Type: "string"},
														},
													},
												},
											},
											"status": {
												Description: "EKSStatus defines the observed state of EKS.",
												Type:        "object",
											},
										},
										Required: []string{"spec"},
									}),
								},
							},
						},
					},
				},
			},
		},
		"CustomPluralPostgres": {
			args: args{
				inputYAML: `
apiVersion: database.u5d.io/v1
kind: Postgres
metadata:
  name: test
spec:
  parameters:
    version: "13"
`,
				customPlural: "postgreses",
			},
			want: want{
				xrd: &v2.CompositeResourceDefinition{
					APIVersion: "apiextensions.crossplane.io/v2",
					Kind:       "CompositeResourceDefinition",
					Name:       "postgreses.database.u5d.io",
					Spec: v2.CompositeResourceDefinitionSpec{
						Group: "database.u5d.io",
						Scope: v2.CompositeResourceScopeCluster,
						Names: extv1.CustomResourceDefinitionNames{
							Categories: []string{"crossplane"},
							Kind:       "Postgres",
							Plural:     "postgreses",
						},
						Versions: []v2.CompositeResourceDefinitionVersion{
							{
								Name:          "v1",
								Referenceable: true,
								Served:        true,
								Schema: &v2.CompositeResourceValidation{
									OpenAPIV3Schema: jsonSchemaPropsToRawExtension(&extv1.JSONSchemaProps{
										Description: "Postgres is the Schema for the Postgres API.",
										Type:        "object",
										Properties: map[string]extv1.JSONSchemaProps{
											"spec": {
												Description: "PostgresSpec defines the desired state of Postgres.",
												Type:        "object",
												Properties: map[string]extv1.JSONSchemaProps{
													"parameters": {
														Type: "object",
														Properties: map[string]extv1.JSONSchemaProps{
															"version": {Type: "string"},
														},
													},
												},
											},
											"status": {
												Description: "PostgresStatus defines the observed state of Postgres.",
												Type:        "object",
											},
										},
										Required: []string{"spec"},
									}),
								},
							},
						},
					},
				},
			},
		},
		"BucketWithStatus": {
			args: args{
				inputYAML: `
apiVersion: storage.u5d.io/v1
kind: Bucket
metadata:
  name: test
spec:
  parameters:
    storage: "13"
status:
  bucketName: test
`,
			},
			want: want{
				xrd: &v2.CompositeResourceDefinition{
					APIVersion: "apiextensions.crossplane.io/v2",
					Kind:       "CompositeResourceDefinition",
					Name:       "buckets.storage.u5d.io",
					Spec: v2.CompositeResourceDefinitionSpec{
						Group: "storage.u5d.io",
						Scope: v2.CompositeResourceScopeCluster,
						Names: extv1.CustomResourceDefinitionNames{
							Categories: []string{"crossplane"},
							Kind:       "Bucket",
							Plural:     "buckets",
						},
						Versions: []v2.CompositeResourceDefinitionVersion{
							{
								Name:          "v1",
								Referenceable: true,
								Served:        true,
								Schema: &v2.CompositeResourceValidation{
									OpenAPIV3Schema: jsonSchemaPropsToRawExtension(&extv1.JSONSchemaProps{
										Description: "Bucket is the Schema for the Bucket API.",
										Type:        "object",
										Properties: map[string]extv1.JSONSchemaProps{
											"spec": {
												Description: "BucketSpec defines the desired state of Bucket.",
												Type:        "object",
												Properties: map[string]extv1.JSONSchemaProps{
													"parameters": {
														Type: "object",
														Properties: map[string]extv1.JSONSchemaProps{
															"storage": {Type: "string"},
														},
													},
												},
											},
											"status": {
												Description: "BucketStatus defines the observed state of Bucket.",
												Type:        "object",
												Properties: map[string]extv1.JSONSchemaProps{
													"bucketName": {Type: "string"},
												},
											},
										},
										Required: []string{"spec"},
									}),
								},
							},
						},
					},
				},
			},
		},
		"RemoveXPStandardFieldsFromSpec": {
			args: args{
				inputYAML: `
apiVersion: aws.u5d.io/v1
kind: XEKS
metadata:
  name: test
spec:
  parameters:
    id: test
    region: eu-central-1
  resourceRefs:
    - name: resource1
  writeConnectionSecretToRef:
    name: secret
  publishConnectionDetailsTo:
    name: details
  environmentConfigRefs:
    - name: config1
  compositionSelector:
    matchLabels:
      layer: functions
`,
				customPlural: "xeks",
			},
			want: want{
				xrd: &v2.CompositeResourceDefinition{
					APIVersion: "apiextensions.crossplane.io/v2",
					Kind:       "CompositeResourceDefinition",
					Name:       "xeks.aws.u5d.io",
					Spec: v2.CompositeResourceDefinitionSpec{
						Group: "aws.u5d.io",
						Scope: v2.CompositeResourceScopeCluster,
						Names: extv1.CustomResourceDefinitionNames{
							Categories: []string{"crossplane"},
							Kind:       "XEKS",
							Plural:     "xeks",
						},
						Versions: []v2.CompositeResourceDefinitionVersion{
							{
								Name:          "v1",
								Referenceable: true,
								Served:        true,
								Schema: &v2.CompositeResourceValidation{
									OpenAPIV3Schema: jsonSchemaPropsToRawExtension(&extv1.JSONSchemaProps{
										Description: "XEKS is the Schema for the XEKS API.",
										Type:        "object",
										Properties: map[string]extv1.JSONSchemaProps{
											"spec": {
												Description: "XEKSSpec defines the desired state of XEKS.",
												Type:        "object",
												Properties: map[string]extv1.JSONSchemaProps{
													"parameters": {
														Type: "object",
														Properties: map[string]extv1.JSONSchemaProps{
															"id":     {Type: "string"},
															"region": {Type: "string"},
														},
													},
												},
											},
											"status": {
												Description: "XEKSStatus defines the observed state of XEKS.",
												Type:        "object",
											},
										},
										Required: []string{"spec"},
									}),
								},
							},
						},
					},
				},
			},
		},
		"MissingAPIVersion": {
			args: args{
				inputYAML: `
kind: Postgres
metadata:
  name: test
spec:
  parameters:
    version: "13"
`,
				customPlural: "postgreses",
			},
			want: want{
				err: errors.New("invalid manifest: apiVersion is required"),
			},
		},
		"MissingKind": {
			args: args{
				inputYAML: `
apiVersion: database.u5d.io/v1
metadata:
  name: test
spec:
  parameters:
    version: "13"
`,
				customPlural: "postgreses",
			},
			want: want{
				err: errors.New("invalid manifest: kind is required"),
			},
		},
		"MissingMetadataName": {
			args: args{
				inputYAML: `
apiVersion: database.u5d.io/v1
kind: Postgres
spec:
  parameters:
    version: "13"
`,
				customPlural: "postgreses",
			},
			want: want{
				err: errors.New("invalid manifest: metadata.name is required"),
			},
		},
		"MissingSpec": {
			args: args{
				inputYAML: `
apiVersion: database.u5d.io/v1
kind: Postgres
metadata:
  name: test
`,
				customPlural: "postgreses",
			},
			want: want{
				err: errors.New("invalid manifest: spec is required"),
			},
		},
		"InvalidTopLevelKey": {
			args: args{
				inputYAML: `
apiVersion: database.u5d.io/v1
kind: Postgres
metadata:
  name: test
spec:
  parameters:
    version: "13"
invalidKey: shouldNotBeHere
`,
				customPlural: "postgreses",
			},
			want: want{
				err: errors.New("invalid manifest: valid top-level keys are: [apiVersion kind metadata spec status additionalPrinterColumns]"),
			},
		},
		"InvalidAPIVersionMultipleSlashes": {
			args: args{
				inputYAML: `
apiVersion: invalid/group/version/v1
kind: InvalidResource
metadata:
  name: test
spec:
  parameters:
    key: value
`,
				customPlural: "invalidresources",
			},
			want: want{
				err: errors.New("invalid manifest: apiVersion must be in the format group/version"),
			},
		},
		"MixedTypesInArray": {
			args: args{
				inputYAML: `
apiVersion: aws.u5d.io/v1
kind: MyClaim
metadata:
  name: my-claim
spec:
  parameters:
    - 1
    - "2"
    - true
`,
				customPlural: "myclaims",
			},
			want: want{
				err: errors.Wrap(errors.New("error inferring property for key 'parameters': mixed types detected in array"), "failed to infer properties for spec"),
			},
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			got, err := newXRDFromExample([]byte(tc.args.inputYAML), tc.args.customPlural)

			if diff := cmp.Diff(tc.want.err, err, test.EquateErrors()); diff != "" {
				t.Errorf("newXRDFromExample() error -want, +got:\n%s", diff)
			}

			if diff := cmp.Diff(got, tc.want.xrd, cmpopts.IgnoreFields(extv1.JSONSchemaProps{}, "Required")); diff != "" {
				t.Errorf("newXRDv2() -got, +want:\n%s", diff)
			}
		})
	}
}

func TestNewXRDFromSimpleSchema(t *testing.T) {
	type args struct {
		inputYAML    string
		customPlural string
	}

	type want struct {
		xrd *v2.CompositeResourceDefinition
		err error
	}

	preserveTrue := true

	cases := map[string]struct {
		args args
		want want
	}{
		"BasicSimpleSchema": {
			args: args{
				inputYAML: `
apiVersion: aws.u5d.io/v1
kind: XEKS
metadata:
  name: test
spec:
  region: string
  count: integer
`,
				customPlural: "xeks",
			},
			want: want{
				xrd: &v2.CompositeResourceDefinition{
					APIVersion: "apiextensions.crossplane.io/v2",
					Kind:       "CompositeResourceDefinition",
					Name:       "xeks.aws.u5d.io",
					Spec: v2.CompositeResourceDefinitionSpec{
						Group: "aws.u5d.io",
						Scope: v2.CompositeResourceScopeNamespaced,
						Names: extv1.CustomResourceDefinitionNames{
							Categories: []string{"crossplane"},
							Kind:       "XEKS",
							Plural:     "xeks",
						},
						Versions: []v2.CompositeResourceDefinitionVersion{
							{
								Name:          "v1",
								Referenceable: true,
								Served:        true,
								Schema: &v2.CompositeResourceValidation{
									OpenAPIV3Schema: jsonSchemaPropsToRawExtension(&extv1.JSONSchemaProps{
										Description: "XEKS is the Schema for the XEKS API.",
										Type:        "object",
										Properties: map[string]extv1.JSONSchemaProps{
											"spec": {
												Type: "object",
												Properties: map[string]extv1.JSONSchemaProps{
													"region": {Type: "string"},
													"count":  {Type: "integer"},
												},
											},
											"status": {
												Type:       "object",
												Properties: map[string]extv1.JSONSchemaProps{},
											},
										},
										Required: []string{"spec"},
									}),
								},
							},
						},
					},
				},
			},
		},
		"SimpleSchemaWithCELStatus": {
			args: args{
				inputYAML: `
apiVersion: aws.u5d.io/v1
kind: XEKS
metadata:
  name: test
spec:
  region: string
status:
  clusterArn: ${resources.cluster.status.atProvider.arn}
  vpcId: ${resources.vpc.status.atProvider.vpcId}
`,
				customPlural: "xeks",
			},
			want: want{
				xrd: &v2.CompositeResourceDefinition{
					APIVersion: "apiextensions.crossplane.io/v2",
					Kind:       "CompositeResourceDefinition",
					Name:       "xeks.aws.u5d.io",
					Spec: v2.CompositeResourceDefinitionSpec{
						Group: "aws.u5d.io",
						Scope: v2.CompositeResourceScopeNamespaced,
						Names: extv1.CustomResourceDefinitionNames{
							Categories: []string{"crossplane"},
							Kind:       "XEKS",
							Plural:     "xeks",
						},
						Versions: []v2.CompositeResourceDefinitionVersion{
							{
								Name:          "v1",
								Referenceable: true,
								Served:        true,
								Schema: &v2.CompositeResourceValidation{
									OpenAPIV3Schema: jsonSchemaPropsToRawExtension(&extv1.JSONSchemaProps{
										Description: "XEKS is the Schema for the XEKS API.",
										Type:        "object",
										Properties: map[string]extv1.JSONSchemaProps{
											"spec": {
												Type: "object",
												Properties: map[string]extv1.JSONSchemaProps{
													"region": {Type: "string"},
												},
											},
											"status": {
												Type: "object",
												Properties: map[string]extv1.JSONSchemaProps{
													"clusterArn": {XPreserveUnknownFields: &preserveTrue},
													"vpcId":      {XPreserveUnknownFields: &preserveTrue},
												},
											},
										},
										Required: []string{"spec"},
									}),
								},
							},
						},
					},
				},
			},
		},
		"SimpleSchemaWithCustomPlural": {
			args: args{
				inputYAML: `
apiVersion: database.u5d.io/v1
kind: Postgres
metadata:
  name: test
spec:
  version: string
`,
				customPlural: "postgreses",
			},
			want: want{
				xrd: &v2.CompositeResourceDefinition{
					APIVersion: "apiextensions.crossplane.io/v2",
					Kind:       "CompositeResourceDefinition",
					Name:       "postgreses.database.u5d.io",
					Spec: v2.CompositeResourceDefinitionSpec{
						Group: "database.u5d.io",
						Scope: v2.CompositeResourceScopeNamespaced,
						Names: extv1.CustomResourceDefinitionNames{
							Categories: []string{"crossplane"},
							Kind:       "Postgres",
							Plural:     "postgreses",
						},
						Versions: []v2.CompositeResourceDefinitionVersion{
							{
								Name:          "v1",
								Referenceable: true,
								Served:        true,
								Schema: &v2.CompositeResourceValidation{
									OpenAPIV3Schema: jsonSchemaPropsToRawExtension(&extv1.JSONSchemaProps{
										Description: "Postgres is the Schema for the Postgres API.",
										Type:        "object",
										Properties: map[string]extv1.JSONSchemaProps{
											"spec": {
												Type: "object",
												Properties: map[string]extv1.JSONSchemaProps{
													"version": {Type: "string"},
												},
											},
											"status": {
												Type:       "object",
												Properties: map[string]extv1.JSONSchemaProps{},
											},
										},
										Required: []string{"spec"},
									}),
								},
							},
						},
					},
				},
			},
		},
		"SimpleSchemaWithCustomTypes": {
			args: args{
				inputYAML: `
apiVersion: aws.u5d.io/v1
kind: XEKS
metadata:
  name: test
spec:
  request: myType
status:
  result: myType
customTypes:
  myType:
    value1: string | required=true
    value2: integer | default=42
`,
				customPlural: "xeks",
			},
			want: want{
				xrd: &v2.CompositeResourceDefinition{
					APIVersion: "apiextensions.crossplane.io/v2",
					Kind:       "CompositeResourceDefinition",
					Name:       "xeks.aws.u5d.io",
					Spec: v2.CompositeResourceDefinitionSpec{
						Group: "aws.u5d.io",
						Scope: v2.CompositeResourceScopeNamespaced,
						Names: extv1.CustomResourceDefinitionNames{
							Categories: []string{"crossplane"},
							Kind:       "XEKS",
							Plural:     "xeks",
						},
						Versions: []v2.CompositeResourceDefinitionVersion{
							{
								Name:          "v1",
								Referenceable: true,
								Served:        true,
								Schema: &v2.CompositeResourceValidation{
									OpenAPIV3Schema: jsonSchemaPropsToRawExtension(&extv1.JSONSchemaProps{
										Description: "XEKS is the Schema for the XEKS API.",
										Type:        "object",
										Properties: map[string]extv1.JSONSchemaProps{
											"spec": {
												Type: "object",
												Properties: map[string]extv1.JSONSchemaProps{
													"request": {
														Type:     "object",
														Required: []string{"value1"},
														Properties: map[string]extv1.JSONSchemaProps{
															"value1": {Type: "string"},
															"value2": {Type: "integer", Default: &extv1.JSON{Raw: []byte("42")}},
														},
													},
												},
											},
											"status": {
												Type: "object",
												Properties: map[string]extv1.JSONSchemaProps{
													"result": {
														Type:     "object",
														Required: []string{"value1"},
														Properties: map[string]extv1.JSONSchemaProps{
															"value1": {Type: "string"},
															"value2": {Type: "integer", Default: &extv1.JSON{Raw: []byte("42")}},
														},
													},
												},
											},
										},
										Required: []string{"spec"},
									}),
								},
							},
						},
					},
				},
			},
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			got, err := newXRDFromSimpleSchema([]byte(tc.args.inputYAML), tc.args.customPlural)

			if diff := cmp.Diff(tc.want.err, err, test.EquateErrors()); diff != "" {
				t.Errorf("newXRDFromSimpleSchema() error -want, +got:\n%s", diff)
			}

			if diff := cmp.Diff(got, tc.want.xrd, cmpopts.IgnoreFields(extv1.JSONSchemaProps{}, "Required")); diff != "" {
				t.Errorf("newXRDFromSimpleSchema() -got, +want:\n%s", diff)
			}
		})
	}
}

func TestGenerateCmdRun(t *testing.T) {
	const inputYAML = `
apiVersion: aws.u5d.io/v1
kind: XEKS
metadata:
  name: test
spec:
  parameters:
    id: test
    region: eu-central-1
`

	type args struct {
		preExisting string
		replace     bool
	}

	type want struct {
		errSubstring string
	}

	cases := map[string]struct {
		args args
		want want
	}{
		"NoExistingFileWritesDefinition": {
			args: args{replace: false},
		},
		"ExistingFileWithoutReplaceErrors": {
			args: args{preExisting: "old content", replace: false},
			want: want{errSubstring: "already exists"},
		},
		"ExistingFileWithReplaceOverwrites": {
			args: args{preExisting: "old content", replace: true},
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			projFS, apisFS := setupGenerateCmdTestFS(t, tc.args.preExisting)
			if err := afero.WriteFile(projFS, "input.yaml", []byte(inputYAML), 0o644); err != nil {
				t.Fatal(err)
			}

			cmd := &GenerateCmd{
				File:    "input.yaml",
				From:    "xr",
				Path:    "xeks/definition.yaml",
				Replace: tc.args.replace,
				projFS:  projFS,
				apisFS:  apisFS,
				relFile: "input.yaml",
			}

			err := cmd.Run(newKongContext(t))

			if tc.want.errSubstring != "" {
				if err == nil {
					t.Fatalf("expected error containing %q, got nil", tc.want.errSubstring)
				}
				if !strings.Contains(err.Error(), tc.want.errSubstring) {
					t.Errorf("error = %q, want substring %q", err.Error(), tc.want.errSubstring)
				}

				data, readErr := afero.ReadFile(apisFS, "xeks/definition.yaml")
				if readErr != nil {
					t.Fatal(readErr)
				}
				if diff := cmp.Diff(tc.args.preExisting, string(data)); diff != "" {
					t.Errorf("file content changed unexpectedly (-want +got):\n%s", diff)
				}
				return
			}

			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}

			data, err := afero.ReadFile(apisFS, "xeks/definition.yaml")
			if err != nil {
				t.Fatal(err)
			}

			if tc.args.preExisting != "" && string(data) == tc.args.preExisting {
				t.Fatalf("expected existing file content to be replaced, but it is unchanged")
			}

			var xrdObj v2.CompositeResourceDefinition
			if err := yaml.Unmarshal(data, &xrdObj); err != nil {
				t.Fatalf("failed to unmarshal generated XRD: %v", err)
			}
			if diff := cmp.Diff("xekses.aws.u5d.io", xrdObj.Name); diff != "" {
				t.Errorf("XRD name mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

// fakeGoXRD returns a minimal valid XRD like fromgo.Generate would produce.
func fakeGoXRD(kind, plural string) *v2.CompositeResourceDefinition {
	return &v2.CompositeResourceDefinition{
		APIVersion: "apiextensions.crossplane.io/v2",
		Kind:       "CompositeResourceDefinition",
		Name:       plural + ".example.crossplane.io",
		Spec: v2.CompositeResourceDefinitionSpec{
			Group: "example.crossplane.io",
			Scope: v2.CompositeResourceScopeNamespaced,
			Names: extv1.CustomResourceDefinitionNames{
				Kind:   kind,
				Plural: plural,
			},
			Versions: []v2.CompositeResourceDefinitionVersion{
				{Name: "v1alpha1", Served: true, Referenceable: true},
			},
		},
	}
}

func TestGenerateCmdRunFromGo(t *testing.T) {
	type args struct {
		xrds        []*v2.CompositeResourceDefinition
		path        string
		plural      string
		preExisting map[string]string
		replace     bool
	}

	type want struct {
		files        []string
		errSubstring string
	}

	cases := map[string]struct {
		args args
		want want
	}{
		"WritesOneFilePerXRD": {
			args: args{
				xrds: []*v2.CompositeResourceDefinition{
					fakeGoXRD("XMyDB", "xmydbs"),
					fakeGoXRD("XCluster", "xclusters"),
				},
			},
			want: want{
				files: []string{"xmydbs/definition.yaml", "xclusters/definition.yaml"},
			},
		},
		"PathWithMultipleXRDsErrors": {
			args: args{
				xrds: []*v2.CompositeResourceDefinition{
					fakeGoXRD("XMyDB", "xmydbs"),
					fakeGoXRD("XCluster", "xclusters"),
				},
				path: "custom/definition.yaml",
			},
			want: want{
				errSubstring: "--path can only be used when exactly one XRD is generated",
			},
		},
		"PluralWithMultipleXRDsErrors": {
			args: args{
				xrds: []*v2.CompositeResourceDefinition{
					fakeGoXRD("XMyDB", "xmydbs"),
					fakeGoXRD("XCluster", "xclusters"),
				},
				plural: "databases",
			},
			want: want{
				errSubstring: "--plural can only be used when exactly one XRD is generated",
			},
		},
		"PluralOverridesNameAndPath": {
			args: args{
				xrds:   []*v2.CompositeResourceDefinition{fakeGoXRD("Postgres", "postgres")},
				plural: "postgreses",
			},
			want: want{
				files: []string{"postgreses/definition.yaml"},
			},
		},
		"ExistingFileWithoutReplaceWritesNothing": {
			args: args{
				xrds: []*v2.CompositeResourceDefinition{
					fakeGoXRD("XMyDB", "xmydbs"),
					fakeGoXRD("XCluster", "xclusters"),
				},
				preExisting: map[string]string{"xclusters/definition.yaml": "old content"},
			},
			want: want{
				errSubstring: "already exists",
			},
		},
		"ExistingFileWithReplaceOverwrites": {
			args: args{
				xrds:        []*v2.CompositeResourceDefinition{fakeGoXRD("XMyDB", "xmydbs")},
				preExisting: map[string]string{"xmydbs/definition.yaml": "old content"},
				replace:     true,
			},
			want: want{
				files: []string{"xmydbs/definition.yaml"},
			},
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			projFS := afero.NewMemMapFs()
			apisFS := afero.NewBasePathFs(projFS, "apis")
			for path, content := range tc.args.preExisting {
				if err := afero.WriteFile(apisFS, path, []byte(content), 0o644); err != nil {
					t.Fatal(err)
				}
			}

			cmd := &GenerateCmd{
				File:    "apis/go",
				From:    "go",
				Path:    tc.args.path,
				Plural:  tc.args.plural,
				Replace: tc.args.replace,
				projFS:  projFS,
				apisFS:  apisFS,
				relFile: "apis/go",
				generateFromGo: func(_ string, _ bool) ([]*v2.CompositeResourceDefinition, []string, error) {
					return tc.args.xrds, nil, nil
				},
			}

			err := cmd.Run(newKongContext(t))

			if tc.want.errSubstring != "" {
				if err == nil {
					t.Fatalf("expected error containing %q, got nil", tc.want.errSubstring)
				}
				if !strings.Contains(err.Error(), tc.want.errSubstring) {
					t.Fatalf("error = %q, want substring %q", err.Error(), tc.want.errSubstring)
				}

				// Nothing may have been written or changed.
				for path, content := range tc.args.preExisting {
					data, err := afero.ReadFile(apisFS, path)
					if err != nil {
						t.Fatal(err)
					}
					if string(data) != content {
						t.Errorf("pre-existing file %s changed unexpectedly", path)
					}
				}
				files, err := afero.Glob(apisFS, "*/definition.yaml")
				if err != nil {
					t.Fatal(err)
				}
				if len(files) != len(tc.args.preExisting) {
					t.Errorf("expected no new files, found %v", files)
				}
				return
			}

			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}

			for _, path := range tc.want.files {
				data, err := afero.ReadFile(apisFS, path)
				if err != nil {
					t.Fatalf("expected file %s: %v", path, err)
				}

				var xrdObj v2.CompositeResourceDefinition
				if err := yaml.Unmarshal(data, &xrdObj); err != nil {
					t.Fatalf("failed to unmarshal %s: %v", path, err)
				}
				if got := xrdObj.Annotations["xrd.crossplane.io/generated-from"]; got != "apis/go" {
					t.Errorf("%s: generated-from annotation = %q, want %q", path, got, "apis/go")
				}
				if tc.args.plural != "" && xrdObj.Spec.Names.Plural != tc.args.plural {
					t.Errorf("%s: plural = %q, want %q", path, xrdObj.Spec.Names.Plural, tc.args.plural)
				}
			}
		})
	}
}

func TestGenerateCmdCheckFromGo(t *testing.T) {
	// marshalFakeXRD renders an XRD the way runFromGo writes it to disk,
	// including the provenance annotation.
	marshalFakeXRD := func(t *testing.T, xrdObj *v2.CompositeResourceDefinition, source string) []byte {
		t.Helper()
		xrdObj.Annotations = map[string]string{"xrd.crossplane.io/generated-from": source}
		data, err := marshalXRD(xrdObj)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}

	type args struct {
		onDisk func(t *testing.T) map[string][]byte
	}

	type want struct {
		errSubstring string
		stdoutSubstr string
	}

	cases := map[string]struct {
		args args
		want want
	}{
		"UpToDate": {
			args: args{
				onDisk: func(t *testing.T) map[string][]byte {
					t.Helper()
					return map[string][]byte{
						"xmydbs/definition.yaml": marshalFakeXRD(t, fakeGoXRD("XMyDB", "xmydbs"), "apis/go"),
					}
				},
			},
			want: want{
				stdoutSubstr: "up to date",
			},
		},
		"Drifted": {
			args: args{
				onDisk: func(t *testing.T) map[string][]byte {
					t.Helper()
					stale := fakeGoXRD("XMyDB", "xmydbs")
					stale.Spec.Group = "old.crossplane.io"
					return map[string][]byte{
						"xmydbs/definition.yaml": marshalFakeXRD(t, stale, "apis/go"),
					}
				},
			},
			want: want{
				errSubstring: "out of date",
				stdoutSubstr: "xmydbs/definition.yaml is out of date",
			},
		},
		"Missing": {
			args: args{
				onDisk: func(_ *testing.T) map[string][]byte { return nil },
			},
			want: want{
				errSubstring: "out of date",
				stdoutSubstr: "xmydbs/definition.yaml: missing",
			},
		},
		"Orphaned": {
			args: args{
				onDisk: func(t *testing.T) map[string][]byte {
					t.Helper()
					return map[string][]byte{
						"xmydbs/definition.yaml": marshalFakeXRD(t, fakeGoXRD("XMyDB", "xmydbs"), "apis/go"),
						"xolds/definition.yaml":  marshalFakeXRD(t, fakeGoXRD("XOld", "xolds"), "apis/go"),
					}
				},
			},
			want: want{
				errSubstring: "out of date",
				stdoutSubstr: "xolds/definition.yaml: orphaned",
			},
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			projFS := afero.NewMemMapFs()
			apisFS := afero.NewBasePathFs(projFS, "apis")
			for path, data := range tc.args.onDisk(t) {
				if err := afero.WriteFile(apisFS, path, data, 0o644); err != nil {
					t.Fatal(err)
				}
			}

			cmd := &GenerateCmd{
				File:    "apis/go",
				From:    "go",
				Check:   true,
				projFS:  projFS,
				apisFS:  apisFS,
				relFile: "apis/go",
				generateFromGo: func(_ string, _ bool) ([]*v2.CompositeResourceDefinition, []string, error) {
					return []*v2.CompositeResourceDefinition{fakeGoXRD("XMyDB", "xmydbs")}, nil, nil
				},
			}

			k := newKongContext(t)
			err := cmd.Run(k)

			stdout := k.Stdout.(*bytes.Buffer).String()
			if !strings.Contains(stdout, tc.want.stdoutSubstr) {
				t.Errorf("stdout = %q, want substring %q", stdout, tc.want.stdoutSubstr)
			}

			if tc.want.errSubstring == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.want.errSubstring) {
				t.Fatalf("error = %v, want substring %q", err, tc.want.errSubstring)
			}

			// --check must never write anything.
			files, globErr := afero.Glob(apisFS, "*/definition.yaml")
			if globErr != nil {
				t.Fatal(globErr)
			}
			if len(files) != len(tc.args.onDisk(t)) {
				t.Errorf("--check changed the filesystem: %v", files)
			}
		})
	}
}

func jsonSchemaPropsToRawExtension(schema *extv1.JSONSchemaProps) runtime.RawExtension {
	schemaBytes, err := json.Marshal(schema)
	if err != nil {
		panic(err)
	}
	return runtime.RawExtension{Raw: schemaBytes}
}

func setupGenerateCmdTestFS(t *testing.T, preExisting string) (afero.Fs, afero.Fs) {
	t.Helper()
	projFS := afero.NewMemMapFs()
	apisFS := afero.NewBasePathFs(projFS, "apis")

	if preExisting != "" {
		if err := apisFS.MkdirAll("xeks", 0o755); err != nil {
			t.Fatal(err)
		}
		if err := afero.WriteFile(apisFS, "xeks/definition.yaml", []byte(preExisting), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	return projFS, apisFS
}
