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

package simulate

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	diffv1alpha1 "github.com/crossplane/upjet/v2/proto/diff/v1alpha1"
	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/structpb"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/crossplane/crossplane/apis/v2/pkg"
	pkgv1 "github.com/crossplane/crossplane/apis/v2/pkg/v1"

	"github.com/crossplane/cli/v2/internal/health"
	"github.com/crossplane/cli/v2/internal/plan"
)

var vpcGVK = schema.GroupVersionKind{Group: "ec2.aws.upbound.io", Version: "v1beta1", Kind: "VPC"}

func fieldValue(v string) *diffv1alpha1.FieldValue {
	return &diffv1alpha1.FieldValue{Kind: &diffv1alpha1.FieldValue_Value{Value: structpb.NewStringValue(v)}}
}

func vpc(name, cidr string) *unstructured.Unstructured {
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "ec2.aws.upbound.io/v1beta1",
		"kind":       "VPC",
		"metadata":   map[string]any{"name": name},
		"spec":       map[string]any{"forProvider": map[string]any{"cidrBlock": cidr}},
	}}
}

// fieldsOf is an Apply managedFields entry of manager owning fields.
func fieldsOf(manager, fields string) metav1.ManagedFieldsEntry {
	e := metav1.ManagedFieldsEntry{Manager: manager, Operation: metav1.ManagedFieldsOperationApply, FieldsType: "FieldsV1", FieldsV1: &metav1.FieldsV1{}}
	e.FieldsV1.SetRawString(fields)
	return e
}

// fakeRouter routes every resource to the given client, or nowhere.
type fakeRouter struct {
	client diffv1alpha1.PlanServiceClient
}

func (f *fakeRouter) Route(schema.GroupKind) (diffv1alpha1.PlanServiceClient, bool) {
	if f.client == nil {
		return nil, false
	}
	return f.client, true
}

// fakePlanClient answers Plan in-process.
type fakePlanClient struct {
	rsp *diffv1alpha1.PlanResponse
	err error
	got *diffv1alpha1.PlanRequest
}

func (f *fakePlanClient) Plan(_ context.Context, in *diffv1alpha1.PlanRequest, _ ...grpc.CallOption) (*diffv1alpha1.PlanResponse, error) {
	f.got = in
	return f.rsp, f.err
}

func notSupportedErr(t *testing.T) error {
	t.Helper()
	st, err := status.New(codes.FailedPrecondition, "cannot compute diff").WithDetails(&errdetails.PreconditionFailure{
		Violations: []*errdetails.PreconditionFailure_Violation{{Type: "DIFF_COMPUTATION_NOT_SUPPORTED"}},
	})
	if err != nil {
		t.Fatalf("cannot build status: %v", err)
	}
	return st.Err()
}

func TestPlanner(t *testing.T) {
	ctx := context.Background()

	s := runtime.NewScheme()
	s.AddKnownTypeWithName(vpcGVK, &unstructured.Unstructured{})
	s.AddKnownTypeWithName(vpcGVK.GroupVersion().WithKind("VPCList"), &unstructured.UnstructuredList{})

	rm := meta.NewDefaultRESTMapper([]schema.GroupVersion{vpcGVK.GroupVersion()})
	rm.Add(vpcGVK, meta.RESTScopeRoot)

	t.Run("RoutedUpdate", func(t *testing.T) {
		live := vpc("my-vpc", "10.0.0.0/16")
		kube := fake.NewClientBuilder().WithScheme(s).WithObjects(live).Build()
		pc := &fakePlanClient{rsp: &diffv1alpha1.PlanResponse{
			Action: diffv1alpha1.Action_ACTION_UPDATE,
			Changes: []*diffv1alpha1.FieldChange{{
				Field:   "spec.forProvider.cidrBlock",
				Actual:  fieldValue("10.0.0.0/16"),
				Planned: fieldValue("10.1.0.0/16"),
			}},
		}}

		got := NewPlanner(kube, rm, noCRDs(t), "default", &fakeRouter{client: pc}, time.Second).Plan(ctx, vpc("my-vpc", "10.1.0.0/16"))

		if got.Action != plan.ActionUpdate || got.Approximate || got.Error != "" {
			t.Errorf("Plan(...): want a provider-computed update, got %+v", got)
		}
		if pc.got.GetActualResource() == nil {
			t.Errorf("Plan(...): want the live resource sent as actual state")
		}
	})

	t.Run("RoutedPlanRedactsSensitiveViews", func(t *testing.T) {
		// The provider marks a field sensitive: its value must not reach the
		// plan's before and after, which -o json and -o yaml print.
		live := vpc("my-vpc", "10.0.0.0/16")
		kube := fake.NewClientBuilder().WithScheme(s).WithObjects(live).Build()
		sensitive := &diffv1alpha1.FieldValue{Kind: &diffv1alpha1.FieldValue_Absence{Absence: diffv1alpha1.Absence_ABSENCE_SENSITIVE}}
		pc := &fakePlanClient{rsp: &diffv1alpha1.PlanResponse{
			Action:  diffv1alpha1.Action_ACTION_UPDATE,
			Changes: []*diffv1alpha1.FieldChange{{Field: "spec.forProvider.cidrBlock", Actual: sensitive, Planned: sensitive}},
		}}

		got := NewPlanner(kube, rm, noCRDs(t), "default", &fakeRouter{client: pc}, time.Second).Plan(ctx, vpc("my-vpc", "10.1.0.0/16"))

		for side, u := range map[string]*unstructured.Unstructured{"Before": got.Before, "After": got.After} {
			v, _, _ := unstructured.NestedString(u.Object, "spec", "forProvider", "cidrBlock")
			if v == "10.0.0.0/16" || v == "10.1.0.0/16" || v == "" {
				t.Errorf("Plan(...).%s: want cidrBlock redacted, got %q", side, v)
			}
		}

		// -o json prints the plan marshalled, so the clear values must be absent from those bytes.
		out, err := json.Marshal(got)
		if err != nil {
			t.Fatalf("json.Marshal(Plan(...)): %v", err)
		}

		for _, secret := range []string{"10.0.0.0/16", "10.1.0.0/16"} {
			if bytes.Contains(out, []byte(secret)) {
				t.Errorf("json.Marshal(Plan(...)): want %q absent, got %s", secret, out)
			}
		}
	})

	t.Run("RoutedPlanAfterHasCRDDefaults", func(t *testing.T) {
		// After means the desired state with CRD defaults applied on every
		// path, so a provider-planned resource agrees with a fallback one.
		crd := &unstructured.Unstructured{Object: map[string]any{
			"apiVersion": "apiextensions.k8s.io/v1",
			"kind":       "CustomResourceDefinition",
			"metadata":   map[string]any{"name": "vpcs.ec2.aws.upbound.io"},
			"spec": map[string]any{
				"group": "ec2.aws.upbound.io",
				"names": map[string]any{"kind": "VPC", "listKind": "VPCList", "plural": "vpcs", "singular": "vpc", "categories": []any{"crossplane", "managed", "aws"}},
				"scope": "Cluster",
				"versions": []any{map[string]any{
					"name":   "v1beta1",
					"served": true, "storage": true,
					"schema": map[string]any{"openAPIV3Schema": map[string]any{
						"type": "object",
						"properties": map[string]any{"spec": map[string]any{
							"type":       "object",
							"properties": map[string]any{"deletionPolicy": map[string]any{"type": "string", "default": "Delete"}},
						}},
					}},
				}},
			},
		}}
		kube := fake.NewClientBuilder().WithScheme(s).Build()
		crds, _ := newCRDs(t, crd)
		pc := &fakePlanClient{rsp: &diffv1alpha1.PlanResponse{Action: diffv1alpha1.Action_ACTION_CREATE}}

		got := NewPlanner(kube, rm, crds, "default", &fakeRouter{client: pc}, time.Second).Plan(ctx, vpc("new-vpc", "10.0.0.0/16"))

		if v, _, _ := unstructured.NestedString(got.After.Object, "spec", "deletionPolicy"); v != "Delete" {
			t.Errorf("Plan(...).After: want the CRD default deletionPolicy Delete, got %q", v)
		}
	})

	t.Run("NoLiveCounterpartPlansCreate", func(t *testing.T) {
		kube := fake.NewClientBuilder().WithScheme(s).Build()
		pc := &fakePlanClient{rsp: &diffv1alpha1.PlanResponse{Action: diffv1alpha1.Action_ACTION_CREATE}}

		got := NewPlanner(kube, rm, noCRDs(t), "default", &fakeRouter{client: pc}, time.Second).Plan(ctx, vpc("new-vpc", "10.0.0.0/16"))

		if got.Action != plan.ActionCreate || got.Error != "" {
			t.Errorf("Plan(...): want a create, got %+v", got)
		}
		if pc.got.GetActualResource() != nil {
			t.Errorf("Plan(...): want no actual state for a missing live resource")
		}
	})

	t.Run("NoRouteFallsBack", func(t *testing.T) {
		live := vpc("my-vpc", "10.0.0.0/16")
		kube := fake.NewClientBuilder().WithScheme(s).WithObjects(live).Build()

		got := NewPlanner(kube, rm, noCRDs(t), "default", &fakeRouter{}, time.Second).Plan(ctx, vpc("my-vpc", "10.1.0.0/16"))

		if !got.Approximate || got.Action != plan.ActionUpdate {
			t.Errorf("Plan(...): want an approximate update fallback, got %+v", got)
		}
	})

	t.Run("NotSupportedFallsBack", func(t *testing.T) {
		live := vpc("my-vpc", "10.0.0.0/16")
		kube := fake.NewClientBuilder().WithScheme(s).WithObjects(live).Build()
		pc := &fakePlanClient{err: notSupportedErr(t)}

		got := NewPlanner(kube, rm, noCRDs(t), "default", &fakeRouter{client: pc}, time.Second).Plan(ctx, vpc("my-vpc", "10.1.0.0/16"))

		if !got.Approximate || got.Action != plan.ActionUpdate {
			t.Errorf("Plan(...): want an approximate fallback on DIFF_COMPUTATION_NOT_SUPPORTED, got %+v", got)
		}
	})

	t.Run("FallbackAppliesCRDDefaults", func(t *testing.T) {
		// The live resource carries fields the API server defaulted on
		// admission (deletionPolicy, managementPolicies) that the manifest
		// omits. Applying the manifest would default them right back, so the
		// fallback must not plan them as removals.
		crd := &unstructured.Unstructured{Object: map[string]any{
			"apiVersion": "apiextensions.k8s.io/v1",
			"kind":       "CustomResourceDefinition",
			"metadata":   map[string]any{"name": "vpcs.ec2.aws.upbound.io"},
			"spec": map[string]any{
				"group": "ec2.aws.upbound.io",
				"names": map[string]any{"kind": "VPC", "listKind": "VPCList", "plural": "vpcs", "singular": "vpc", "categories": []any{"crossplane", "managed", "aws"}},
				"scope": "Cluster",
				"versions": []any{map[string]any{
					"name":   "v1beta1",
					"served": true, "storage": true,
					"schema": map[string]any{"openAPIV3Schema": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"spec": map[string]any{
								"type": "object",
								"properties": map[string]any{
									"deletionPolicy":     map[string]any{"type": "string", "default": "Delete"},
									"managementPolicies": map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "default": []any{"*"}},
									"forProvider":        map[string]any{"type": "object", "properties": map[string]any{"cidrBlock": map[string]any{"type": "string"}}},
								},
							},
						},
					}},
				}},
			},
		}}

		live := vpc("my-vpc", "10.0.0.0/16")
		_ = unstructured.SetNestedField(live.Object, "Delete", "spec", "deletionPolicy")
		_ = unstructured.SetNestedStringSlice(live.Object, []string{"*"}, "spec", "managementPolicies")

		kube := fake.NewClientBuilder().WithScheme(s).WithObjects(live).Build()
		crds, dc := newCRDs(t, crd)
		crdGets := countCRDGets(dc)

		planner := NewPlanner(kube, rm, crds, "default", &fakeRouter{}, time.Second)
		got := planner.Plan(ctx, vpc("my-vpc", "10.1.0.0/16"))

		if !got.Approximate || got.Action != plan.ActionUpdate {
			t.Fatalf("Plan(...): want an approximate update fallback, got %+v", got)
		}
		want := []plan.FieldChange{{
			Path:    "spec.forProvider.cidrBlock",
			Actual:  &plan.Value{Value: "10.0.0.0/16"},
			Planned: &plan.Value{Value: "10.1.0.0/16"},
		}}
		if diff := cmp.Diff(want, got.Changes); diff != "" {
			t.Errorf("Plan(...): want only the real change, no removals of defaulted fields, -want, +got:\n%s", diff)
		}

		// An identical manifest plans as a no-op, and the CRD is served from
		// the cache rather than fetched again.
		if again := planner.Plan(ctx, vpc("my-vpc", "10.0.0.0/16")); again.Action != plan.ActionNoOp {
			t.Errorf("Plan(...): want a no-op for a manifest omitting only defaulted fields, got %+v", again)
		}
		if *crdGets != 1 {
			t.Errorf("Plan(...): want 1 CRD fetch for 2 resources of the same kind, got %d", *crdGets)
		}
	})

	t.Run("ServerErrorBecomesResourceError", func(t *testing.T) {
		kube := fake.NewClientBuilder().WithScheme(s).Build()
		pc := &fakePlanClient{err: status.Error(codes.Internal, "boom")}

		got := NewPlanner(kube, rm, noCRDs(t), "default", &fakeRouter{client: pc}, time.Second).Plan(ctx, vpc("my-vpc", "10.1.0.0/16"))

		if got.Error != "diff server cannot plan: "+pc.err.Error() {
			t.Errorf("Plan(...): want only the server error for a missing CRD, got %q", got.Error)
		}
	})

	t.Run("ServerErrorIncludesForbiddenCRDLookup", func(t *testing.T) {
		kube := fake.NewClientBuilder().WithScheme(s).Build()
		crds, dc := newCRDs(t)
		denied := apierrors.NewForbidden(schema.GroupResource{Resource: "customresourcedefinitions"}, "vpcs.ec2.aws.upbound.io", errors.New("denied"))
		failCRDGets(dc, new(true), denied)
		pc := &fakePlanClient{err: status.Error(codes.Internal, "no providerConfigRef provided")}

		got := NewPlanner(kube, rm, crds, "default", &fakeRouter{client: pc}, time.Second).Plan(ctx, vpc("my-vpc", "10.1.0.0/16"))

		if !strings.Contains(got.Error, pc.err.Error()) || !strings.Contains(got.Error, denied.Error()) {
			t.Errorf("Plan(...): want both the server error and the forbidden CRD lookup, got %q", got.Error)
		}
	})

	t.Run("SeedsProviderConfigIntoObjectStore", func(t *testing.T) {
		pcGVK := schema.GroupVersionKind{Group: "aws.upbound.io", Version: "v1beta1", Kind: "ProviderConfig"}
		secretGVK := schema.GroupVersionKind{Version: "v1", Kind: "Secret"}

		seedScheme := runtime.NewScheme()
		seedScheme.AddKnownTypeWithName(vpcGVK, &unstructured.Unstructured{})
		seedScheme.AddKnownTypeWithName(vpcGVK.GroupVersion().WithKind("VPCList"), &unstructured.UnstructuredList{})
		seedScheme.AddKnownTypeWithName(pcGVK, &unstructured.Unstructured{})
		seedScheme.AddKnownTypeWithName(pcGVK.GroupVersion().WithKind("ProviderConfigList"), &unstructured.UnstructuredList{})
		seedScheme.AddKnownTypeWithName(secretGVK, &unstructured.Unstructured{})
		seedScheme.AddKnownTypeWithName(secretGVK.GroupVersion().WithKind("SecretList"), &unstructured.UnstructuredList{})

		seedRM := meta.NewDefaultRESTMapper([]schema.GroupVersion{vpcGVK.GroupVersion(), pcGVK.GroupVersion()})
		seedRM.Add(vpcGVK, meta.RESTScopeRoot)
		seedRM.Add(pcGVK, meta.RESTScopeRoot)

		pc := &unstructured.Unstructured{Object: map[string]any{
			"apiVersion": "aws.upbound.io/v1beta1",
			"kind":       "ProviderConfig",
			"metadata":   map[string]any{"name": "default"},
			"spec": map[string]any{"credentials": map[string]any{
				"source":    "Secret",
				"secretRef": map[string]any{"name": "aws-creds", "namespace": "crossplane-system", "key": "creds"},
			}},
		}}
		secret := &unstructured.Unstructured{Object: map[string]any{
			"apiVersion": "v1",
			"kind":       "Secret",
			"metadata":   map[string]any{"name": "aws-creds", "namespace": "crossplane-system"},
		}}

		kube := fake.NewClientBuilder().WithScheme(seedScheme).WithObjects(pc, secret).Build()
		pc2 := &fakePlanClient{rsp: &diffv1alpha1.PlanResponse{Action: diffv1alpha1.Action_ACTION_CREATE}}

		got := NewPlanner(kube, seedRM, noCRDs(t), "default", &fakeRouter{client: pc2}, time.Second).Plan(ctx, vpc("my-vpc", "10.0.0.0/16"))

		if got.Error != "" {
			t.Fatalf("Plan(...): unexpected error: %s", got.Error)
		}
		if n := len(pc2.got.GetKubernetesObjectStore()); n != 1 {
			t.Errorf("Plan(...): want the ProviderConfig in the object store, got %d objects", n)
		}
		if k := pc2.got.GetKubernetesObjectStore()[0].GetFields()["kind"].GetStringValue(); k != "ProviderConfig" {
			t.Errorf("Plan(...): want a ProviderConfig in the object store, got %q", k)
		}
	})

	t.Run("FindsProviderConfigInResourceGroup", func(t *testing.T) {
		// provider-kubernetes serves its ProviderConfig in the same group as
		// its resources, not one level up like upjet-based providers.
		objGVK := schema.GroupVersionKind{Group: "kubernetes.crossplane.io", Version: "v1alpha2", Kind: "Object"}
		pcGVK := schema.GroupVersionKind{Group: "kubernetes.crossplane.io", Version: "v1alpha1", Kind: "ProviderConfig"}

		scheme := runtime.NewScheme()
		scheme.AddKnownTypeWithName(objGVK, &unstructured.Unstructured{})
		scheme.AddKnownTypeWithName(objGVK.GroupVersion().WithKind("ObjectList"), &unstructured.UnstructuredList{})
		scheme.AddKnownTypeWithName(pcGVK, &unstructured.Unstructured{})
		scheme.AddKnownTypeWithName(pcGVK.GroupVersion().WithKind("ProviderConfigList"), &unstructured.UnstructuredList{})

		mapper := meta.NewDefaultRESTMapper([]schema.GroupVersion{objGVK.GroupVersion(), pcGVK.GroupVersion()})
		mapper.Add(objGVK, meta.RESTScopeRoot)
		mapper.Add(pcGVK, meta.RESTScopeRoot)

		pc := &unstructured.Unstructured{Object: map[string]any{
			"apiVersion": "kubernetes.crossplane.io/v1alpha1",
			"kind":       "ProviderConfig",
			"metadata":   map[string]any{"name": "default"},
		}}
		desired := &unstructured.Unstructured{Object: map[string]any{
			"apiVersion": "kubernetes.crossplane.io/v1alpha2",
			"kind":       "Object",
			"metadata":   map[string]any{"name": "my-object"},
		}}

		gets := 0
		kube := fake.NewClientBuilder().WithScheme(scheme).WithObjects(pc).
			WithInterceptorFuncs(interceptor.Funcs{Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
				gets++
				return c.Get(ctx, key, obj, opts...)
			}}).Build()

		stores := newObjectStoreCache()
		got := stores.gather(ctx, kube, mapper, "default", desired, nil)

		if len(got) != 1 || got[0].GetFields()["kind"].GetStringValue() != "ProviderConfig" {
			t.Errorf("gather(...): want the same-group ProviderConfig, got %v", got)
		}

		// A second resource referencing the same ProviderConfig is served from
		// the cache without another fetch.
		if again := stores.gather(ctx, kube, mapper, "default", desired, nil); len(again) != 1 {
			t.Errorf("gather(...): want the cached ProviderConfig, got %v", again)
		}
		if gets != 1 {
			t.Errorf("gather(...): want 1 fetch for 2 gathers of the same ProviderConfig, got %d", gets)
		}
	})

	t.Run("GatherDoesNotCacheContextErrors", func(t *testing.T) {
		pcGVK := schema.GroupVersionKind{Group: "aws.upbound.io", Version: "v1beta1", Kind: "ProviderConfig"}
		sc := runtime.NewScheme()
		sc.AddKnownTypeWithName(pcGVK, &unstructured.Unstructured{})
		sc.AddKnownTypeWithName(pcGVK.GroupVersion().WithKind("ProviderConfigList"), &unstructured.UnstructuredList{})
		mapper := meta.NewDefaultRESTMapper([]schema.GroupVersion{vpcGVK.GroupVersion(), pcGVK.GroupVersion()})
		mapper.Add(vpcGVK, meta.RESTScopeRoot)
		mapper.Add(pcGVK, meta.RESTScopeRoot)

		pc := &unstructured.Unstructured{Object: map[string]any{
			"apiVersion": "aws.upbound.io/v1beta1",
			"kind":       "ProviderConfig",
			"metadata":   map[string]any{"name": "default"},
		}}
		kube := fake.NewClientBuilder().WithScheme(sc).WithObjects(pc).
			WithInterceptorFuncs(interceptor.Funcs{Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
				if err := ctx.Err(); err != nil {
					return err
				}
				return c.Get(ctx, key, obj, opts...)
			}}).Build()

		expired, cancel := context.WithCancel(ctx)
		cancel()

		stores := newObjectStoreCache()
		if got := stores.gather(expired, kube, mapper, "default", vpc("a", "10.0.0.0/16"), nil); len(got) != 0 {
			t.Fatalf("gather(expired ctx): want no objects, got %v", got)
		}
		if got := stores.gather(ctx, kube, mapper, "default", vpc("a", "10.0.0.0/16"), nil); len(got) != 1 {
			t.Errorf("gather(live ctx): want the ProviderConfig after an expired gather, got %v", got)
		}
	})

	t.Run("DiscoversOnlyRelevantProviders", func(t *testing.T) {
		discScheme := runtime.NewScheme()
		if err := pkg.AddToScheme(discScheme); err != nil {
			t.Fatalf("cannot add pkg scheme: %v", err)
		}

		// After an upgrade the inactive old revision still owns the CRD; only
		// the active revision is its controller, and discovery must follow
		// the controller reference.
		crd := &unstructured.Unstructured{Object: map[string]any{
			"apiVersion": "apiextensions.k8s.io/v1",
			"kind":       "CustomResourceDefinition",
			"metadata": map[string]any{
				"name": "vpcs.ec2.aws.upbound.io",
				"ownerReferences": []any{
					map[string]any{
						"apiVersion": "pkg.crossplane.io/v1",
						"kind":       "ProviderRevision",
						"name":       "provider-aws-ec2-old999",
						"uid":        "00000000-0000-0000-0000-000000000001",
					},
					map[string]any{
						"apiVersion": "pkg.crossplane.io/v1",
						"kind":       "ProviderRevision",
						"name":       "provider-aws-ec2-abc123",
						"uid":        "00000000-0000-0000-0000-000000000000",
						"controller": true,
					},
				},
			},
		}}
		prv := &pkgv1.ProviderRevision{}
		prv.SetName("provider-aws-ec2-abc123")
		prv.Status.ResolvedPackage = "xpkg.upbound.io/upbound/provider-aws-ec2:v2.9.0"

		kube := fake.NewClientBuilder().WithScheme(discScheme).WithObjects(prv).Build()
		crds, _ := newCRDs(t, crd)

		// Two VPCs (same kind) plus a kind with no CRD on the cluster: exactly
		// one provider image, once.
		unserved := &unstructured.Unstructured{Object: map[string]any{
			"apiVersion": "kms.aws.upbound.io/v1beta1",
			"kind":       "Key",
			"metadata":   map[string]any{"name": "k"},
		}}
		cache := NewImageCache()
		got := RelevantProviderImages(ctx, kube, rm, crds, []*unstructured.Unstructured{vpc("a", "10.0.0.0/16"), vpc("b", "10.1.0.0/16"), unserved}, false, cache, io.Discard)
		want := []string{"xpkg.upbound.io/upbound/provider-aws-ec2:v2.9.0"}
		if len(got) != 1 || got[0] != want[0] {
			t.Errorf("RelevantProviderImages(...): want %v, got %v", want, got)
		}

		// A repeat call is served from the cache, not the cluster.
		if err := kube.Delete(ctx, prv); err != nil {
			t.Fatalf("cannot delete revision: %v", err)
		}
		if again := RelevantProviderImages(ctx, kube, rm, crds, []*unstructured.Unstructured{vpc("c", "10.2.0.0/16")}, false, cache, io.Discard); len(again) != 1 || again[0] != want[0] {
			t.Errorf("RelevantProviderImages(...) repeat: want %v from the cache, got %v", want, again)
		}

		// A forbidden lookup is covered by TestTransientCRDErrorRetried.

		// ProviderManaged follows the same chain: a VPC's CRD is controlled
		// by a ProviderRevision; an unserved kind has no CRD.
		managed := ProviderManaged(ctx, rm, crds)
		if !managed(vpc("a", "10.0.0.0/16")) {
			t.Errorf("ProviderManaged(...)(VPC): want true for a provider-installed kind")
		}
		if managed(unserved) {
			t.Errorf("ProviderManaged(...)(Key): want false for a kind with no CRD")
		}
	})

	t.Run("UnservedKindPlansCreate", func(t *testing.T) {
		// A kind the cluster does not serve: no RESTMapping, no live fetch.
		kube := fake.NewClientBuilder().WithScheme(s).Build()
		emptyRM := meta.NewDefaultRESTMapper(nil)
		pc := &fakePlanClient{rsp: &diffv1alpha1.PlanResponse{Action: diffv1alpha1.Action_ACTION_CREATE}}

		got := NewPlanner(kube, emptyRM, noCRDs(t), "default", &fakeRouter{client: pc}, time.Second).Plan(ctx, vpc("my-vpc", "10.0.0.0/16"))

		if got.Action != plan.ActionCreate || got.Error != "" {
			t.Errorf("Plan(...): want a create for an unserved kind, got %+v", got)
		}
	})
}

func TestGatherProviderConfigs(t *testing.T) {
	pcGVK := schema.GroupVersionKind{Group: "aws.upbound.io", Version: "v1beta1", Kind: "ProviderConfig"}
	bucketGVK := schema.GroupVersionKind{Group: "s3.aws.m.upbound.io", Version: "v1beta1", Kind: "Bucket"}
	mpcGVK := schema.GroupVersionKind{Group: "aws.m.upbound.io", Version: "v1beta1", Kind: "ProviderConfig"}
	mcpcGVK := mpcGVK.GroupVersion().WithKind("ClusterProviderConfig")

	sc := runtime.NewScheme()
	for _, gvk := range []schema.GroupVersionKind{pcGVK, mpcGVK, mcpcGVK} {
		sc.AddKnownTypeWithName(gvk, &unstructured.Unstructured{})
		sc.AddKnownTypeWithName(gvk.GroupVersion().WithKind(gvk.Kind+"List"), &unstructured.UnstructuredList{})
	}
	mapper := meta.NewDefaultRESTMapper([]schema.GroupVersion{vpcGVK.GroupVersion(), pcGVK.GroupVersion(), bucketGVK.GroupVersion(), mpcGVK.GroupVersion()})
	mapper.Add(vpcGVK, meta.RESTScopeRoot)
	mapper.Add(pcGVK, meta.RESTScopeRoot)
	mapper.Add(bucketGVK, meta.RESTScopeNamespace)
	mapper.Add(mpcGVK, meta.RESTScopeNamespace)
	mapper.Add(mcpcGVK, meta.RESTScopeRoot)

	obj := func(gvk schema.GroupVersionKind, namespace, name string) client.Object {
		u := &unstructured.Unstructured{}
		u.SetGroupVersionKind(gvk)
		u.SetNamespace(namespace)
		u.SetName(name)
		return u
	}
	pc := func(name string) client.Object { return obj(pcGVK, "", name) }
	ref := func(name string) *unstructured.Unstructured {
		u := vpc("a", "10.0.0.0/16")
		_ = unstructured.SetNestedField(u.Object, name, "spec", "providerConfigRef", "name")
		return u
	}
	// bucket is a namespaced managed resource referencing kind/name, or
	// nothing when kind is empty.
	bucket := func(kind, name string) *unstructured.Unstructured {
		u := &unstructured.Unstructured{}
		u.SetGroupVersionKind(bucketGVK)
		u.SetNamespace("team")
		u.SetName("b")
		if kind != "" {
			_ = unstructured.SetNestedStringMap(u.Object, map[string]string{"kind": kind, "name": name}, "spec", "providerConfigRef")
		}
		return u
	}

	type args struct {
		objects       []client.Object
		desired, live *unstructured.Unstructured
		gathers       int
	}
	type want struct {
		names []string
		gets  int
	}
	cases := map[string]struct {
		reason string
		args   args
		want   want
	}{
		"RefChanged": {
			reason: "The desired resource's ProviderConfig must be sent alongside the live one's when the reference changes.",
			args:   args{objects: []client.Object{pc("old"), pc("new")}, desired: ref("new"), live: ref("old")},
			want:   want{names: []string{"new", "old"}, gets: 2},
		},
		"RefUnchanged": {
			reason: "The same ProviderConfig referenced by desired and live must be sent and fetched once.",
			args:   args{objects: []client.Object{pc("same")}, desired: ref("same"), live: ref("same")},
			want:   want{names: []string{"same"}, gets: 1},
		},
		"DesiredRefMissing": {
			reason: "A missing desired ProviderConfig must not keep the live one out of the store, and its NotFound must be cached.",
			args:   args{objects: []client.Object{pc("old")}, desired: ref("gone"), live: ref("old"), gathers: 2},
			want:   want{names: []string{"old"}, gets: 2},
		},
		"NoLive": {
			reason: "Without a live resource only the desired resource's ProviderConfig is sent.",
			args:   args{objects: []client.Object{pc("default")}, desired: vpc("a", "10.0.0.0/16")},
			want:   want{names: []string{"default"}, gets: 1},
		},
		"NamespacedRefChanged": {
			reason: "A namespaced resource moving between ClusterProviderConfigs must send both.",
			args: args{
				objects: []client.Object{obj(mcpcGVK, "", "old"), obj(mcpcGVK, "", "new")},
				desired: bucket("ClusterProviderConfig", "new"),
				live:    bucket("ClusterProviderConfig", "old"),
			},
			want: want{names: []string{"new", "old"}, gets: 2},
		},
		"KindChanged": {
			reason: "References with the same name but different kinds are distinct ProviderConfigs.",
			args: args{
				objects: []client.Object{obj(mcpcGVK, "", "x"), obj(mpcGVK, "team", "x")},
				desired: bucket("ClusterProviderConfig", "x"),
				live:    bucket("ProviderConfig", "x"),
			},
			want: want{names: []string{"x", "x"}, gets: 2},
		},
		"DesiredOmitsRef": {
			reason: "A desired resource omitting its reference gets the CRD default, and live's non-default reference is sent too.",
			args: args{
				objects: []client.Object{obj(mcpcGVK, "", "default"), obj(mpcGVK, "team", "custom")},
				desired: bucket("", ""),
				live:    bucket("ProviderConfig", "custom"),
			},
			want: want{names: []string{"default", "custom"}, gets: 2},
		},
		"DesiredOmitsDefaultRef": {
			reason: "A desired resource omitting a reference live holds at its default must fetch it once.",
			args: args{
				objects: []client.Object{obj(mcpcGVK, "", "default")},
				desired: bucket("", ""),
				live:    bucket("ClusterProviderConfig", "default"),
			},
			want: want{names: []string{"default"}, gets: 1},
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			gets := 0
			kube := fake.NewClientBuilder().WithScheme(sc).WithObjects(tc.args.objects...).
				WithInterceptorFuncs(interceptor.Funcs{Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
					gets++
					return c.Get(ctx, key, obj, opts...)
				}}).Build()

			stores := newObjectStoreCache()
			for i := range max(tc.args.gathers, 1) {
				got := stores.gather(t.Context(), kube, mapper, "default", tc.args.desired, tc.args.live)

				names := make([]string, 0, len(got))
				for _, s := range got {
					names = append(names, s.GetFields()["metadata"].GetStructValue().GetFields()["name"].GetStringValue())
				}
				if diff := cmp.Diff(tc.want.names, names); diff != "" {
					t.Errorf("%s\ngather(...) #%d: -want names, +got names:\n%s", tc.reason, i+1, diff)
				}
			}
			if gets != tc.want.gets {
				t.Errorf("%s\ngather(...): want %d fetches, got %d", tc.reason, tc.want.gets, gets)
			}
		})
	}
}

func TestPlanWithLive(t *testing.T) {
	const composed = "apiextensions.crossplane.io/composed/abc"
	composedUpdate := fieldsOf(composed, `{"f:spec":{"f:forProvider":{"f:cidrBlock":{}}}}`)
	composedUpdate.Operation = metav1.ManagedFieldsOperationUpdate

	type args struct {
		managedFields []metav1.ManagedFieldsEntry
	}
	type want struct {
		changes []plan.FieldChange
	}

	cases := map[string]struct {
		reason string
		args   args
		want   want
	}{
		"ProviderOwnedFieldIsKept": {
			reason: "A field only the provider owns survives Crossplane's apply as its composed manager.",
			args: args{managedFields: []metav1.ManagedFieldsEntry{
				fieldsOf(composed, `{"f:spec":{"f:forProvider":{"f:cidrBlock":{}}}}`),
				fieldsOf("provider", `{"f:spec":{"f:forProvider":{"f:enableDnsHostnames":{}}}}`),
			}},
		},
		"ComposedOwnedFieldIsRemoved": {
			reason: "A field only the composed manager owns, and the desired state drops, is removed.",
			args: args{managedFields: []metav1.ManagedFieldsEntry{
				fieldsOf(composed, `{"f:spec":{"f:forProvider":{"f:cidrBlock":{},"f:enableDnsHostnames":{}}}}`),
			}},
			want: want{changes: []plan.FieldChange{{Path: "spec.forProvider.enableDnsHostnames", Actual: &plan.Value{Value: true}}}},
		},
		"CoOwnedFieldIsKept": {
			reason: "A field the composed manager co-owns with another manager survives the apply.",
			args: args{managedFields: []metav1.ManagedFieldsEntry{
				fieldsOf(composed, `{"f:spec":{"f:forProvider":{"f:cidrBlock":{},"f:enableDnsHostnames":{}}}}`),
				fieldsOf("provider", `{"f:spec":{"f:forProvider":{"f:enableDnsHostnames":{}}}}`),
			}},
		},
		"NoComposedManagerRemovesEveryAppliersFields": {
			reason: "With no composed manager on live, removals are every applier's exclusively owned fields.",
			args: args{managedFields: []metav1.ManagedFieldsEntry{
				fieldsOf("kubectl", `{"f:spec":{"f:forProvider":{"f:cidrBlock":{}}}}`),
				fieldsOf("provider", `{"f:spec":{"f:forProvider":{"f:enableDnsHostnames":{}}}}`),
			}},
			want: want{changes: []plan.FieldChange{{Path: "spec.forProvider.enableDnsHostnames", Actual: &plan.Value{Value: true}}}},
		},
		"ComposedManagerWithoutApplyRemovesEveryAppliersFields": {
			reason: "A composed manager that only recorded an Update owns nothing to remove, so removals are every applier's exclusively owned fields.",
			args: args{managedFields: []metav1.ManagedFieldsEntry{
				composedUpdate,
				fieldsOf("provider", `{"f:spec":{"f:forProvider":{"f:enableDnsHostnames":{}}}}`),
			}},
			want: want{changes: []plan.FieldChange{{Path: "spec.forProvider.enableDnsHostnames", Actual: &plan.Value{Value: true}}}},
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			live := vpc("my-vpc", "10.0.0.0/16")
			_ = unstructured.SetNestedField(live.Object, true, "spec", "forProvider", "enableDnsHostnames")
			live.SetManagedFields(tc.args.managedFields)

			planner := NewPlanner(nil, meta.NewDefaultRESTMapper(nil), noCRDs(t), "default", &fakeRouter{}, time.Second)
			got := planner.PlanWithLive(context.Background(), vpc("my-vpc", "10.0.0.0/16"), live)
			if diff := cmp.Diff(tc.want.changes, got.Changes, cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("\n%s\nPlanWithLive(...): -want changes, +got:\n%s", tc.reason, diff)
			}
		})
	}
}

func TestPlannerApplierFlags(t *testing.T) {
	ctx := context.Background()

	s := runtime.NewScheme()
	s.AddKnownTypeWithName(vpcGVK, &unstructured.Unstructured{})
	rm := meta.NewDefaultRESTMapper([]schema.GroupVersion{vpcGVK.GroupVersion()})
	rm.Add(vpcGVK, meta.RESTScopeRoot)

	twoAppliers := []metav1.ManagedFieldsEntry{
		fieldsOf("argocd", `{"f:spec":{"f:forProvider":{"f:cidrBlock":{},"f:enableDnsHostnames":{}}}}`),
		fieldsOf("kubectl", `{"f:spec":{"f:forProvider":{"f:cidrBlock":{},"f:instanceTenancy":{}}}}`),
	}
	update := fieldsOf("kubectl", `{"f:spec":{"f:forProvider":{"f:cidrBlock":{},"f:instanceTenancy":{}}}}`)
	update.Operation = metav1.ManagedFieldsOperationUpdate
	serverSide := false

	type args struct {
		flags         plan.ApplierFlags
		managedFields []metav1.ManagedFieldsEntry
		namespace     string
		router        Router
	}
	type want struct {
		changes []plan.FieldChange
		warning string
	}

	cases := map[string]struct {
		reason string
		args   args
		want   want
	}{
		"NamedManagerRemovesItsExclusiveField": {
			reason: "With --field-manager argocd, the fallback removes only the field argocd alone owns, and does not warn.",
			args:   args{flags: plan.ApplierFlags{FieldManager: "argocd"}, managedFields: twoAppliers},
			want:   want{changes: []plan.FieldChange{{Path: "spec.forProvider.enableDnsHostnames", Actual: &plan.Value{Value: true}}}},
		},
		"UndeterminedWarns": {
			reason: "With two appliers and no flags, the applier cannot be told, so the Planner warns naming both.",
			args:   args{managedFields: twoAppliers},
			want: want{
				changes: []plan.FieldChange{
					{Path: "spec.forProvider.enableDnsHostnames", Actual: &plan.Value{Value: true}},
					{Path: "spec.forProvider.instanceTenancy", Actual: &plan.Value{Value: "default"}},
				},
				warning: "Warning: cannot tell which field manager applies VPC my-vpc (candidates: argocd, kubectl), so the removals shown are a best guess from every candidate's fields and may not match how its manifest is applied; name the applier with --field-manager, and --server-side or --server-side=false\n",
			},
		},
		"UndeterminedWarningNamesTheNamespace": {
			reason: "The warning names a namespaced resource's namespace, so same-named resources in two namespaces are told apart.",
			args:   args{managedFields: twoAppliers, namespace: "team-a"},
			want: want{
				changes: []plan.FieldChange{
					{Path: "spec.forProvider.enableDnsHostnames", Actual: &plan.Value{Value: true}},
					{Path: "spec.forProvider.instanceTenancy", Actual: &plan.Value{Value: "default"}},
				},
				warning: "Warning: cannot tell which field manager applies VPC team-a/my-vpc (candidates: argocd, kubectl), so the removals shown are a best guess from every candidate's fields and may not match how its manifest is applied; name the applier with --field-manager, and --server-side or --server-side=false\n",
			},
		},
		"UndeterminedWarningNamesImperativeWriters": {
			reason: "An imperative writer stops the only applier being inferred, so the warning names it.",
			args:   args{managedFields: []metav1.ManagedFieldsEntry{twoAppliers[0], update}},
			want: want{
				changes: []plan.FieldChange{{Path: "spec.forProvider.enableDnsHostnames", Actual: &plan.Value{Value: true}}},
				warning: "Warning: cannot tell which field manager applies VPC my-vpc (candidates: argocd), since imperative writers (managers that updated it without applying, such as kubectl create or edit, or a controller) wrote it too (kubectl), so the removals shown are a best guess from every candidate's fields and may not match how its manifest is applied; name the applier with --field-manager, and --server-side or --server-side=false\n",
			},
		},
		"RoutedPlanDoesNotWarn": {
			reason: "A diff server plans the resource exactly, never using the applier, so the Planner does not warn.",
			args:   args{managedFields: twoAppliers, router: &fakeRouter{client: &fakePlanClient{rsp: &diffv1alpha1.PlanResponse{Action: diffv1alpha1.Action_ACTION_NO_OP}}}},
		},
		"NoFlagsInfersTheOnlyApplier": {
			reason: "With one applier and Crossplane's composed manager, the fallback removes as that applier, keeping the composed field, and does not warn.",
			args: args{managedFields: []metav1.ManagedFieldsEntry{
				fieldsOf("kubectl", `{"f:spec":{"f:forProvider":{"f:cidrBlock":{}}}}`),
				fieldsOf("apiextensions.crossplane.io/composed/abc", `{"f:spec":{"f:forProvider":{"f:enableDnsHostnames":{}}}}`),
			}},
		},
		"ServerSideFalseIsClientSide": {
			reason: "--server-side=false is a client-side apply, which removes nothing from an object without the last-applied annotation, and does not warn.",
			args:   args{flags: plan.ApplierFlags{ServerSide: &serverSide}, managedFields: twoAppliers},
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			live := vpc("my-vpc", "10.0.0.0/16")
			_ = unstructured.SetNestedField(live.Object, true, "spec", "forProvider", "enableDnsHostnames")
			_ = unstructured.SetNestedField(live.Object, "default", "spec", "forProvider", "instanceTenancy")
			live.SetManagedFields(tc.args.managedFields)
			// The fake client drops managedFields on create, so Get serves live.
			kube := fake.NewClientBuilder().WithScheme(s).
				WithInterceptorFuncs(interceptor.Funcs{Get: func(_ context.Context, _ client.WithWatch, _ client.ObjectKey, obj client.Object, _ ...client.GetOption) error {
					live.DeepCopyInto(obj.(*unstructured.Unstructured))
					return nil
				}}).Build()

			r := tc.args.router
			if r == nil {
				r = &fakeRouter{}
			}
			desired := vpc("my-vpc", "10.0.0.0/16")
			desired.SetNamespace(tc.args.namespace)

			var stderr bytes.Buffer
			planner := NewPlanner(kube, rm, noCRDs(t), "default", r, time.Second, WithApplierFlags(tc.args.flags, &stderr))
			got := planner.Plan(ctx, desired)
			if diff := cmp.Diff(tc.want.changes, got.Changes, cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("\n%s\nPlan(...): -want changes, +got:\n%s", tc.reason, diff)
			}
			if diff := cmp.Diff(tc.want.warning, stderr.String()); diff != "" {
				t.Errorf("\n%s\nPlan(...): -want warning, +got:\n%s", tc.reason, diff)
			}
		})
	}
}

func TestPlannerCRDCategory(t *testing.T) {
	ctx := context.Background()

	s := runtime.NewScheme()
	s.AddKnownTypeWithName(vpcGVK, &unstructured.Unstructured{})
	s.AddKnownTypeWithName(vpcGVK.GroupVersion().WithKind("VPCList"), &unstructured.UnstructuredList{})
	rm := meta.NewDefaultRESTMapper([]schema.GroupVersion{vpcGVK.GroupVersion()})
	rm.Add(vpcGVK, meta.RESTScopeRoot)

	providerConfigLike := providerConfigLikeCRD()

	type args struct {
		crds   []runtime.Object
		crdErr error
	}
	type want struct {
		canPlan     bool
		approximate bool
		calls       int
	}

	cases := map[string]struct {
		reason string
		args   args
		want   want
	}{
		"ManagedCRDPlans": {
			reason: "A routed kind whose cluster CRD is a managed resource is planned by its diff server.",
			args:   args{crds: []runtime.Object{vpcCRD("")}},
			want:   want{canPlan: true, calls: 1},
		},
		"NonManagedCRDFallsBack": {
			reason: "A routed kind whose cluster CRD is not a managed resource, such as a development server's ProviderConfig, takes the cluster diff.",
			args:   args{crds: []runtime.Object{providerConfigLike}},
			want:   want{approximate: true},
		},
		"MissingCRDPlans": {
			reason: "A routed kind the cluster holds no CRD for is still sent to its diff server.",
			want:   want{canPlan: true, calls: 1},
		},
		"CRDLookupErrorPlans": {
			reason: "A routed kind whose CRD cannot be read is still sent to its diff server.",
			args:   args{crds: []runtime.Object{providerConfigLike}, crdErr: errors.New("boom")},
			want:   want{canPlan: true, calls: 1},
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			crds, dc := newCRDs(t, tc.args.crds...)
			if tc.args.crdErr != nil {
				failing := true
				failCRDGets(dc, &failing, tc.args.crdErr)
			}
			kube := fake.NewClientBuilder().WithScheme(s).WithObjects(vpc("a", "10.0.0.0/16")).Build()
			pc := &countingPlanClient{rsp: &diffv1alpha1.PlanResponse{Action: diffv1alpha1.Action_ACTION_NO_OP}}
			p := NewPlanner(kube, rm, crds, "default", &vpcRouter{client: pc}, time.Second)

			if got := p.CanPlan(ctx, vpcGVK); got != tc.want.canPlan {
				t.Errorf("\n%s\nCanPlan(...): want %t, got %t", tc.reason, tc.want.canPlan, got)
			}
			got := p.Plan(ctx, vpc("a", "10.1.0.0/16"))
			if got.Approximate != tc.want.approximate || got.Error != "" {
				t.Errorf("\n%s\nPlan(...): want approximate %t and no error, got %+v", tc.reason, tc.want.approximate, got)
			}
			if pc.calls != tc.want.calls {
				t.Errorf("\n%s\nPlan(...): want %d diff server calls, got %d", tc.reason, tc.want.calls, pc.calls)
			}
		})
	}
}

func TestPlannerHealth(t *testing.T) {
	ctx := context.Background()

	s := runtime.NewScheme()
	s.AddKnownTypeWithName(vpcGVK, &unstructured.Unstructured{})
	s.AddKnownTypeWithName(vpcGVK.GroupVersion().WithKind("VPCList"), &unstructured.UnstructuredList{})

	rm := meta.NewDefaultRESTMapper([]schema.GroupVersion{vpcGVK.GroupVersion()})
	rm.Add(vpcGVK, meta.RESTScopeRoot)

	withConditions := func(u *unstructured.Unstructured, conds ...any) *unstructured.Unstructured {
		u.Object["status"] = map[string]any{"conditions": conds}
		return u
	}
	syncedFalse := map[string]any{"type": "Synced", "status": "False", "reason": "ReconcileError", "message": "boom"}

	type args struct {
		live   *unstructured.Unstructured
		router Router
	}
	cases := map[string]struct {
		reason string
		args   args
		want   *health.Health
	}{
		"Create": {
			reason: "A resource with no live counterpart carries no health.",
			args:   args{router: &fakeRouter{client: &fakePlanClient{rsp: &diffv1alpha1.PlanResponse{Action: diffv1alpha1.Action_ACTION_CREATE}}}},
			want:   nil,
		},
		"HealthyWithoutConditions": {
			reason: "A live resource with no Synced or Ready condition is healthy.",
			args:   args{live: vpc("my-vpc", "10.0.0.0/16"), router: &fakeRouter{client: &fakePlanClient{rsp: &diffv1alpha1.PlanResponse{Action: diffv1alpha1.Action_ACTION_NO_OP}}}},
			want:   &health.Health{State: health.Healthy},
		},
		"FailingRouted": {
			reason: "A diff server plan carries the live resource's Synced=False as failing.",
			args:   args{live: withConditions(vpc("my-vpc", "10.0.0.0/16"), syncedFalse), router: &fakeRouter{client: &fakePlanClient{rsp: &diffv1alpha1.PlanResponse{Action: diffv1alpha1.Action_ACTION_UPDATE}}}},
			want:   &health.Health{State: health.Failing, Synced: &health.Condition{Status: "False", Reason: "ReconcileError", Message: "boom"}},
		},
		"FailingApproximate": {
			reason: "An approximate plan carries the live resource's health too.",
			args:   args{live: withConditions(vpc("my-vpc", "10.0.0.0/16"), syncedFalse), router: &fakeRouter{}},
			want:   &health.Health{State: health.Failing, Synced: &health.Condition{Status: "False", Reason: "ReconcileError", Message: "boom"}},
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			b := fake.NewClientBuilder().WithScheme(s)
			if tc.args.live != nil {
				b = b.WithObjects(tc.args.live)
			}
			got := NewPlanner(b.Build(), rm, noCRDs(t), "default", tc.args.router, time.Second).Plan(ctx, vpc("my-vpc", "10.1.0.0/16"))
			if diff := cmp.Diff(tc.want, got.Health); diff != "" {
				t.Errorf("\n%s\nPlan(...).Health: -want, +got:\n%s", tc.reason, diff)
			}
		})
	}
}

func TestPlannerLiveNamespace(t *testing.T) {
	ctx := context.Background()
	gvk := schema.GroupVersionKind{Group: "example.org", Version: "v1", Kind: "Thing"}

	s := runtime.NewScheme()
	s.AddKnownTypeWithName(gvk, &unstructured.Unstructured{})
	s.AddKnownTypeWithName(gvk.GroupVersion().WithKind("ThingList"), &unstructured.UnstructuredList{})

	rm := meta.NewDefaultRESTMapper([]schema.GroupVersion{gvk.GroupVersion()})
	rm.Add(gvk, meta.RESTScopeNamespace)

	thing := func(ns string) *unstructured.Unstructured {
		u := &unstructured.Unstructured{}
		u.SetGroupVersionKind(gvk)
		u.SetName("t")
		u.SetNamespace(ns)
		return u
	}

	type args struct {
		desired *unstructured.Unstructured
		live    bool
	}
	type want struct {
		namespace     string
		liveNamespace string
	}
	cases := map[string]struct {
		reason string
		args   args
		want   want
	}{
		"DefaultedNamespace": {
			reason: "A manifest without a namespace keeps it unset, and records the default namespace its live object came from.",
			args:   args{desired: thing(""), live: true},
			want:   want{liveNamespace: "default"},
		},
		"NamedNamespace": {
			reason: "A manifest that names the namespace records it both ways.",
			args:   args{desired: thing("default"), live: true},
			want:   want{namespace: "default", liveNamespace: "default"},
		},
		"Create": {
			reason: "With no live object there is no live namespace.",
			args:   args{desired: thing("")},
			want:   want{},
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			b := fake.NewClientBuilder().WithScheme(s)
			if tc.args.live {
				b = b.WithObjects(thing("default"))
			}
			rp := NewPlanner(b.Build(), rm, noCRDs(t), "default", &fakeRouter{}, time.Second).Plan(ctx, tc.args.desired)
			got := want{namespace: rp.Namespace, liveNamespace: rp.LiveNamespace}
			if diff := cmp.Diff(tc.want, got, cmp.AllowUnexported(want{})); diff != "" {
				t.Errorf("\n%s\nPlan(...): -want, +got:\n%s", tc.reason, diff)
			}
		})
	}
}
