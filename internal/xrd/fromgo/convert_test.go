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

package fromgo

import (
	"encoding/json"
	"testing"

	"github.com/google/go-cmp/cmp"
	extv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"k8s.io/apimachinery/pkg/runtime"

	"github.com/crossplane/crossplane-runtime/v2/pkg/errors"
	"github.com/crossplane/crossplane-runtime/v2/pkg/test"

	xpv2 "github.com/crossplane/crossplane/apis/v2/apiextensions/v2"
	xpcore "github.com/crossplane/crossplane/apis/v2/core/v2"
)

func rawSchema(t *testing.T, schema *extv1.JSONSchemaProps) runtime.RawExtension {
	t.Helper()
	raw, err := json.Marshal(schema)
	if err != nil {
		t.Fatal(err)
	}
	return runtime.RawExtension{Raw: raw}
}

func TestToXRD(t *testing.T) {
	automatic := xpcore.UpdateAutomatic
	deprecated := true
	warning := "use v1beta1"

	type args struct {
		crd *extv1.CustomResourceDefinition
		mv  markerValues
	}

	type want struct {
		xrd      *xpv2.CompositeResourceDefinition
		warnings []string
		err      error
	}

	cases := map[string]struct {
		args args
		want want
	}{
		"SingleVersionNamespaced": {
			args: args{
				crd: &extv1.CustomResourceDefinition{
					Name:   "xmydbs.example.crossplane.io",
					Labels: map[string]string{"app.kubernetes.io/part-of": "mydb"},
					Annotations: map[string]string{
						controllerGenVersionAnnotation: "v0.23.0",
						"example.com/keep":             "yes",
					},
					Spec: extv1.CustomResourceDefinitionSpec{
						Group: "example.crossplane.io",
						Scope: extv1.NamespaceScoped,
						Names: extv1.CustomResourceDefinitionNames{
							Kind:       "XMyDB",
							ListKind:   "XMyDBList",
							Plural:     "xmydbs",
							Singular:   "xmydb",
							ShortNames: []string{"mydb"},
							Categories: []string{"crossplane"},
						},
						Versions: []extv1.CustomResourceDefinitionVersion{
							{
								Name:    "v1alpha1",
								Served:  true,
								Storage: true,
								AdditionalPrinterColumns: []extv1.CustomResourceColumnDefinition{
									{Name: "VERSION", Type: "string", JSONPath: ".spec.version"},
								},
								Schema: &extv1.CustomResourceValidation{
									OpenAPIV3Schema: &extv1.JSONSchemaProps{
										Description: "XMyDB is a database cluster.",
										Type:        "object",
										Properties: map[string]extv1.JSONSchemaProps{
											"apiVersion": {Type: "string"},
											"kind":       {Type: "string"},
											"metadata":   {Type: "object"},
											"spec": {
												Type: "object",
												Properties: map[string]extv1.JSONSchemaProps{
													"version": {Type: "string"},
												},
												Required: []string{"version"},
											},
											"status": {
												Type: "object",
												Properties: map[string]extv1.JSONSchemaProps{
													"address": {Type: "string"},
												},
											},
										},
										Required: []string{"apiVersion", "kind", "metadata", "spec"},
									},
								},
							},
						},
					},
				},
				mv: markerValues{
					defaultCompositionRef:          "xmydb-aws",
					defaultCompositionUpdatePolicy: "Automatic",
				},
			},
			want: want{
				xrd: &xpv2.CompositeResourceDefinition{
					APIVersion:  "apiextensions.crossplane.io/v2",
					Kind:        "CompositeResourceDefinition",
					Name:        "xmydbs.example.crossplane.io",
					Labels:      map[string]string{"app.kubernetes.io/part-of": "mydb"},
					Annotations: map[string]string{"example.com/keep": "yes"},
					Spec: xpv2.CompositeResourceDefinitionSpec{
						Group: "example.crossplane.io",
						Scope: xpv2.CompositeResourceScopeNamespaced,
						Names: extv1.CustomResourceDefinitionNames{
							Kind:       "XMyDB",
							ListKind:   "XMyDBList",
							Plural:     "xmydbs",
							Singular:   "xmydb",
							ShortNames: []string{"mydb"},
							Categories: []string{"crossplane"},
						},
						DefaultCompositionRef:          &xpv2.CompositionReference{Name: "xmydb-aws"},
						DefaultCompositionUpdatePolicy: &automatic,
						Versions: []xpv2.CompositeResourceDefinitionVersion{
							{
								Name:          "v1alpha1",
								Served:        true,
								Referenceable: true,
								AdditionalPrinterColumns: []extv1.CustomResourceColumnDefinition{
									{Name: "VERSION", Type: "string", JSONPath: ".spec.version"},
								},
							},
						},
					},
				},
			},
		},
		"MultiVersionStorageAndDeprecated": {
			args: args{
				crd: &extv1.CustomResourceDefinition{
					Spec: extv1.CustomResourceDefinitionSpec{
						Group: "example.crossplane.io",
						Scope: extv1.ClusterScoped,
						Names: extv1.CustomResourceDefinitionNames{Kind: "XDB", Plural: "xdbs"},
						Versions: []extv1.CustomResourceDefinitionVersion{
							{Name: "v1alpha1", Served: true, Deprecated: true, DeprecationWarning: &warning},
							{Name: "v1beta1", Served: true, Storage: true},
						},
					},
				},
				mv: markerValues{enforcedCompositionRef: "xdb-prod"},
			},
			want: want{
				xrd: &xpv2.CompositeResourceDefinition{
					APIVersion: "apiextensions.crossplane.io/v2",
					Kind:       "CompositeResourceDefinition",
					Name:       "xdbs.example.crossplane.io",
					Spec: xpv2.CompositeResourceDefinitionSpec{
						Group:                  "example.crossplane.io",
						Scope:                  xpv2.CompositeResourceScopeCluster,
						Names:                  extv1.CustomResourceDefinitionNames{Kind: "XDB", Plural: "xdbs"},
						EnforcedCompositionRef: &xpv2.CompositionReference{Name: "xdb-prod"},
						Versions: []xpv2.CompositeResourceDefinitionVersion{
							{Name: "v1alpha1", Served: true, Deprecated: &deprecated, DeprecationWarning: &warning},
							{Name: "v1beta1", Served: true, Referenceable: true},
						},
					},
				},
			},
		},
		"ReservedFieldsStripped": {
			args: args{
				crd: &extv1.CustomResourceDefinition{
					Spec: extv1.CustomResourceDefinitionSpec{
						Group: "example.crossplane.io",
						Scope: extv1.NamespaceScoped,
						Names: extv1.CustomResourceDefinitionNames{Kind: "XDB", Plural: "xdbs"},
						Versions: []extv1.CustomResourceDefinitionVersion{
							{
								Name:    "v1",
								Served:  true,
								Storage: true,
								Schema: &extv1.CustomResourceValidation{
									OpenAPIV3Schema: &extv1.JSONSchemaProps{
										Type: "object",
										Properties: map[string]extv1.JSONSchemaProps{
											"spec": {
												Type: "object",
												Properties: map[string]extv1.JSONSchemaProps{
													"crossplane": {Type: "object"},
													"version":    {Type: "string"},
												},
											},
											"status": {
												Type: "object",
												Properties: map[string]extv1.JSONSchemaProps{
													"conditions": {Type: "array"},
													"crossplane": {Type: "object"},
													"address":    {Type: "string"},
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
			want: want{
				xrd: &xpv2.CompositeResourceDefinition{
					APIVersion: "apiextensions.crossplane.io/v2",
					Kind:       "CompositeResourceDefinition",
					Name:       "xdbs.example.crossplane.io",
					Spec: xpv2.CompositeResourceDefinitionSpec{
						Group: "example.crossplane.io",
						Scope: xpv2.CompositeResourceScopeNamespaced,
						Names: extv1.CustomResourceDefinitionNames{Kind: "XDB", Plural: "xdbs"},
						Versions: []xpv2.CompositeResourceDefinitionVersion{
							{Name: "v1", Served: true, Referenceable: true},
						},
					},
				},
				warnings: []string{
					"XDB v1: dropped spec.crossplane from the schema: Crossplane injects this field into composite resource CRDs",
					"XDB v1: dropped status.conditions from the schema: Crossplane injects this field into composite resource CRDs",
					"XDB v1: dropped status.crossplane from the schema: Crossplane injects this field into composite resource CRDs",
				},
			},
		},
		"ScaleSubresourceMapped": {
			args: args{
				crd: &extv1.CustomResourceDefinition{
					Spec: extv1.CustomResourceDefinitionSpec{
						Group: "example.crossplane.io",
						Scope: extv1.NamespaceScoped,
						Names: extv1.CustomResourceDefinitionNames{Kind: "XDB", Plural: "xdbs"},
						Versions: []extv1.CustomResourceDefinitionVersion{
							{
								Name:    "v1",
								Served:  true,
								Storage: true,
								Subresources: &extv1.CustomResourceSubresources{
									Status: &extv1.CustomResourceSubresourceStatus{},
									Scale: &extv1.CustomResourceSubresourceScale{
										SpecReplicasPath:   ".spec.replicas",
										StatusReplicasPath: ".status.replicas",
									},
								},
							},
						},
					},
				},
			},
			want: want{
				xrd: &xpv2.CompositeResourceDefinition{
					APIVersion: "apiextensions.crossplane.io/v2",
					Kind:       "CompositeResourceDefinition",
					Name:       "xdbs.example.crossplane.io",
					Spec: xpv2.CompositeResourceDefinitionSpec{
						Group: "example.crossplane.io",
						Scope: xpv2.CompositeResourceScopeNamespaced,
						Names: extv1.CustomResourceDefinitionNames{Kind: "XDB", Plural: "xdbs"},
						Versions: []xpv2.CompositeResourceDefinitionVersion{
							{
								Name:          "v1",
								Served:        true,
								Referenceable: true,
								Subresources: &xpv2.CompositeResourceDefinitionVersionSubresources{
									Scale: &extv1.CustomResourceSubresourceScale{
										SpecReplicasPath:   ".spec.replicas",
										StatusReplicasPath: ".status.replicas",
									},
								},
							},
						},
					},
				},
			},
		},
		"InvalidUpdatePolicy": {
			args: args{
				crd: &extv1.CustomResourceDefinition{
					Spec: extv1.CustomResourceDefinitionSpec{
						Group: "example.crossplane.io",
						Scope: extv1.NamespaceScoped,
						Names: extv1.CustomResourceDefinitionNames{Kind: "XDB", Plural: "xdbs"},
					},
				},
				mv: markerValues{defaultCompositionUpdatePolicy: "Sometimes"},
			},
			want: want{
				err: errors.Wrap(errors.New(`invalid +crossplane:xrd:defaultCompositionUpdatePolicy value "Sometimes": must be Automatic or Manual`), "cannot convert kind XDB"),
			},
		},
		"UnsupportedScope": {
			args: args{
				crd: &extv1.CustomResourceDefinition{
					Spec: extv1.CustomResourceDefinitionSpec{
						Group: "example.crossplane.io",
						Scope: extv1.ResourceScope("LegacyCluster"),
						Names: extv1.CustomResourceDefinitionNames{Kind: "XDB", Plural: "xdbs"},
					},
				},
			},
			want: want{
				err: errors.Wrap(errors.New(`unsupported scope "LegacyCluster": XRDs support Namespaced and Cluster`), "cannot convert kind XDB"),
			},
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			got, warnings, err := toXRD(tc.args.crd, tc.args.mv)

			if diff := cmp.Diff(tc.want.err, err, test.EquateErrors()); diff != "" {
				t.Fatalf("toXRD() error -want, +got:\n%s", diff)
			}
			if tc.want.err != nil {
				return
			}

			// Schemas are compared semantically below; strip the raw bytes
			// from the main diff so it stays readable.
			if diff := cmp.Diff(tc.want.xrd, got, ignoreSchemas()); diff != "" {
				t.Errorf("toXRD() -want, +got:\n%s", diff)
			}

			if diff := cmp.Diff(tc.want.warnings, warnings); diff != "" {
				t.Errorf("toXRD() warnings -want, +got:\n%s", diff)
			}
		})
	}
}

// TestToXRDSchema checks the schema transform in detail for a representative
// CRD: only spec and status survive, required entries are filtered, and the
// root description and CEL validations are kept.
func TestToXRDSchema(t *testing.T) {
	crd := &extv1.CustomResourceDefinition{
		Spec: extv1.CustomResourceDefinitionSpec{
			Group: "example.crossplane.io",
			Scope: extv1.NamespaceScoped,
			Names: extv1.CustomResourceDefinitionNames{Kind: "XMyDB", Plural: "xmydbs"},
			Versions: []extv1.CustomResourceDefinitionVersion{
				{
					Name:    "v1alpha1",
					Served:  true,
					Storage: true,
					Schema: &extv1.CustomResourceValidation{
						OpenAPIV3Schema: &extv1.JSONSchemaProps{
							Description: "XMyDB is a database cluster.",
							Type:        "object",
							XValidations: []extv1.ValidationRule{
								{Rule: "self.spec.version != ''", Message: "version must be set"},
							},
							Properties: map[string]extv1.JSONSchemaProps{
								"apiVersion": {Type: "string"},
								"kind":       {Type: "string"},
								"metadata":   {Type: "object"},
								"spec": {
									Type: "object",
									Properties: map[string]extv1.JSONSchemaProps{
										"version": {Type: "string"},
									},
								},
							},
							Required: []string{"apiVersion", "kind", "metadata", "spec"},
						},
					},
				},
			},
		},
	}

	got, warnings, err := toXRD(crd, markerValues{})
	if err != nil {
		t.Fatalf("toXRD() unexpected error: %v", err)
	}
	if len(warnings) != 0 {
		t.Fatalf("toXRD() unexpected warnings: %v", warnings)
	}

	want := &extv1.JSONSchemaProps{
		Description: "XMyDB is a database cluster.",
		Type:        "object",
		XValidations: []extv1.ValidationRule{
			{Rule: "self.spec.version != ''", Message: "version must be set"},
		},
		Properties: map[string]extv1.JSONSchemaProps{
			"spec": {
				Type: "object",
				Properties: map[string]extv1.JSONSchemaProps{
					"version": {Type: "string"},
				},
			},
		},
		Required: []string{"spec"},
	}

	var gotSchema extv1.JSONSchemaProps
	if err := json.Unmarshal(got.Spec.Versions[0].Schema.OpenAPIV3Schema.Raw, &gotSchema); err != nil {
		t.Fatalf("failed to unmarshal generated schema: %v", err)
	}

	if diff := cmp.Diff(*want, gotSchema); diff != "" {
		t.Errorf("toXRD() schema -want, +got:\n%s", diff)
	}
}

// TestToXRDNoSpec checks that a kind without a spec field still gets an
// object-typed spec in its schema.
func TestToXRDNoSpec(t *testing.T) {
	crd := &extv1.CustomResourceDefinition{
		Spec: extv1.CustomResourceDefinitionSpec{
			Group: "example.crossplane.io",
			Scope: extv1.NamespaceScoped,
			Names: extv1.CustomResourceDefinitionNames{Kind: "XDB", Plural: "xdbs"},
			Versions: []extv1.CustomResourceDefinitionVersion{
				{
					Name:    "v1",
					Served:  true,
					Storage: true,
					Schema: &extv1.CustomResourceValidation{
						OpenAPIV3Schema: &extv1.JSONSchemaProps{
							Type: "object",
							Properties: map[string]extv1.JSONSchemaProps{
								"apiVersion": {Type: "string"},
							},
						},
					},
				},
			},
		},
	}

	got, _, err := toXRD(crd, markerValues{})
	if err != nil {
		t.Fatalf("toXRD() unexpected error: %v", err)
	}

	want := rawSchema(t, &extv1.JSONSchemaProps{
		Type: "object",
		Properties: map[string]extv1.JSONSchemaProps{
			"spec": {Type: "object"},
		},
	})

	if diff := cmp.Diff(string(want.Raw), string(got.Spec.Versions[0].Schema.OpenAPIV3Schema.Raw)); diff != "" {
		t.Errorf("toXRD() schema -want, +got:\n%s", diff)
	}
}

// ignoreSchemas drops the version schemas from the comparison; they are
// asserted separately where the test cares about them.
func ignoreSchemas() cmp.Option {
	return cmp.Comparer(func(_, _ *xpv2.CompositeResourceValidation) bool { return true })
}
