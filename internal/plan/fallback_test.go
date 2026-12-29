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

package plan

import (
	"slices"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

func mr(spec map[string]any) *unstructured.Unstructured {
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "ec2.aws.upbound.io/v1beta1",
		"kind":       "VPC",
		"metadata":   map[string]any{"name": "my-vpc"},
		"spec":       spec,
	}}
}

func managedBy(manager string, op metav1.ManagedFieldsOperationType, fields string) metav1.ManagedFieldsEntry {
	e := metav1.ManagedFieldsEntry{
		Manager:    manager,
		Operation:  op,
		FieldsType: "FieldsV1",
		FieldsV1:   &metav1.FieldsV1{},
	}
	e.FieldsV1.SetRawString(fields)
	return e
}

func TestFallback(t *testing.T) {
	type args struct {
		desired       *unstructured.Unstructured
		live          *unstructured.Unstructured
		managedFields []metav1.ManagedFieldsEntry
		annotations   map[string]string
		applier       Applier
	}
	type want struct {
		action  Action
		changes []FieldChange
	}

	cases := map[string]struct {
		reason string
		args   args
		want   want
	}{
		"Create": {
			reason: "No live counterpart plans as a create listing the desired spec.",
			args: args{
				desired: mr(map[string]any{"forProvider": map[string]any{
					"cidrBlock": "10.0.0.0/16",
					"region":    "us-west-1",
				}}),
			},
			want: want{
				action: ActionCreate,
				changes: []FieldChange{
					{Path: "spec.forProvider.cidrBlock", Planned: &Value{Value: "10.0.0.0/16"}},
					{Path: "spec.forProvider.region", Planned: &Value{Value: "us-west-1"}},
				},
			},
		},
		"NoOp": {
			reason: "An identical spec plans as a no-op, even when numeric types differ between YAML and the API server.",
			args: args{
				desired: mr(map[string]any{"forProvider": map[string]any{"retention": int64(7)}}),
				live:    mr(map[string]any{"forProvider": map[string]any{"retention": float64(7)}}),
			},
			want: want{action: ActionNoOp},
		},
		"Update": {
			reason: "A changed nested field plans as an update with both sides.",
			args: args{
				desired: mr(map[string]any{"forProvider": map[string]any{"cidrBlock": "10.1.0.0/16"}}),
				live:    mr(map[string]any{"forProvider": map[string]any{"cidrBlock": "10.0.0.0/16"}}),
			},
			want: want{
				action: ActionUpdate,
				changes: []FieldChange{{
					Path:    "spec.forProvider.cidrBlock",
					Actual:  &Value{Value: "10.0.0.0/16"},
					Planned: &Value{Value: "10.1.0.0/16"},
				}},
			},
		},
		"AddAndRemove": {
			reason: "Fields only on one side plan as additions and removals.",
			args: args{
				desired: mr(map[string]any{"forProvider": map[string]any{"added": true}}),
				live:    mr(map[string]any{"forProvider": map[string]any{"removed": "gone"}}),
			},
			want: want{
				action: ActionUpdate,
				changes: []FieldChange{
					{Path: "spec.forProvider.added", Planned: &Value{Value: true}},
					{Path: "spec.forProvider.removed", Actual: &Value{Value: "gone"}},
				},
			},
		},
		"ListElementChange": {
			reason: "Same-length lists diff element-wise with indexed paths.",
			args: args{
				desired: mr(map[string]any{"forProvider": map[string]any{"zones": []any{"a", "c"}}}),
				live:    mr(map[string]any{"forProvider": map[string]any{"zones": []any{"a", "b"}}}),
			},
			want: want{
				action: ActionUpdate,
				changes: []FieldChange{{
					Path:    "spec.forProvider.zones[1]",
					Actual:  &Value{Value: "b"},
					Planned: &Value{Value: "c"},
				}},
			},
		},
		"DeepNestedListOfMaps": {
			reason: "Changes inside maps nested in lists diff leaf-wise with indexed paths; untouched siblings stay silent.",
			args: args{
				desired: mr(map[string]any{"forProvider": map[string]any{
					"parentIdRef": map[string]any{"name": "nebius-eu-north", "namespace": "modelplane-system"},
					"template": map[string]any{
						"filesystems": []any{map[string]any{
							"attachMode":         "READ_ONLY",
							"existingFilesystem": map[string]any{"idSelector": map[string]any{"matchControllerRef": true}},
							"mountTag":           "modelplane-cache",
						}},
					},
				}}),
				live: mr(map[string]any{"forProvider": map[string]any{
					"parentIdRef": map[string]any{"name": "nebius-eu-north", "namespace": "modelplane-system"},
					"template": map[string]any{
						"filesystems": []any{map[string]any{
							"attachMode":         "READ_WRITE",
							"existingFilesystem": map[string]any{"idSelector": map[string]any{"matchControllerRef": true}},
							"mountTag":           "modelplane-cache",
						}},
					},
				}}),
			},
			want: want{
				action: ActionUpdate,
				changes: []FieldChange{{
					Path:    "spec.forProvider.template.filesystems[0].attachMode",
					Actual:  &Value{Value: "READ_WRITE"},
					Planned: &Value{Value: "READ_ONLY"},
				}},
			},
		},
		"LateInitializedFieldsAreNotRemovals": {
			reason: "Live-only fields owned by the provider (late-initialized) or by nobody (API server defaults) survive an apply and must not plan as removals.",
			args: args{
				desired: mr(map[string]any{"forProvider": map[string]any{"cidrBlock": "10.0.0.0/16"}}),
				live: mr(map[string]any{
					"forProvider":    map[string]any{"cidrBlock": "10.0.0.0/16", "instanceTenancy": "default"},
					"deletionPolicy": "Delete",
				}),
				managedFields: []metav1.ManagedFieldsEntry{
					managedBy("composed", metav1.ManagedFieldsOperationApply, `{"f:spec":{"f:forProvider":{"f:cidrBlock":{}}}}`),
					managedBy("provider", metav1.ManagedFieldsOperationUpdate, `{"f:spec":{"f:forProvider":{"f:instanceTenancy":{}}}}`),
				},
			},
			want: want{action: ActionNoOp},
		},
		"CoOwnedFieldsAreNotRemovals": {
			reason: "A field the applier and another manager both own survives the apply - Kubernetes retains it while any owner remains - so omitting it is not a removal.",
			args: args{
				desired: mr(map[string]any{"forProvider": map[string]any{"cidrBlock": "10.0.0.0/16"}}),
				live: mr(map[string]any{"forProvider": map[string]any{
					"cidrBlock":       "10.0.0.0/16",
					"instanceTenancy": "default",
				}}),
				managedFields: []metav1.ManagedFieldsEntry{
					managedBy("composed", metav1.ManagedFieldsOperationApply, `{"f:spec":{"f:forProvider":{"f:cidrBlock":{},"f:instanceTenancy":{}}}}`),
					managedBy("provider", metav1.ManagedFieldsOperationUpdate, `{"f:spec":{"f:forProvider":{"f:instanceTenancy":{}}}}`),
				},
			},
			want: want{action: ActionNoOp},
		},
		"ApplierOwnedFieldsAreRemovals": {
			reason: "A live-only field the applier owns really is removed when the manifest omits it.",
			args: args{
				desired: mr(map[string]any{"forProvider": map[string]any{"cidrBlock": "10.0.0.0/16"}}),
				live: mr(map[string]any{"forProvider": map[string]any{
					"cidrBlock":          "10.0.0.0/16",
					"enableDnsHostnames": true,
				}}),
				managedFields: []metav1.ManagedFieldsEntry{
					managedBy("composed", metav1.ManagedFieldsOperationApply, `{"f:spec":{"f:forProvider":{"f:cidrBlock":{},"f:enableDnsHostnames":{}}}}`),
				},
			},
			want: want{
				action:  ActionUpdate,
				changes: []FieldChange{{Path: "spec.forProvider.enableDnsHostnames", Actual: &Value{Value: true}}},
			},
		},
		"ClientSideApplyCountsAsApplier": {
			reason: "kubectl's client-side apply records operation Update, but its fields are declarative intent and their removal is real.",
			args: args{
				desired: mr(map[string]any{"forProvider": map[string]any{}}),
				live:    mr(map[string]any{"forProvider": map[string]any{"cidrBlock": "10.0.0.0/16"}}),
				managedFields: []metav1.ManagedFieldsEntry{
					managedBy("kubectl-client-side-apply", metav1.ManagedFieldsOperationUpdate, `{"f:spec":{"f:forProvider":{"f:cidrBlock":{}}}}`),
				},
			},
			want: want{
				action:  ActionUpdate,
				changes: []FieldChange{{Path: "spec.forProvider.cidrBlock", Actual: &Value{Value: "10.0.0.0/16"}}},
			},
		},
		"AtomicListOwnershipCoversElements": {
			reason: "FieldsV1 owns atomic lists as a whole, so element removals below an applier-owned list are real, and ones below a provider-owned list are not.",
			args: args{
				desired: mr(map[string]any{"forProvider": map[string]any{}}),
				live: mr(map[string]any{
					"forProvider":        map[string]any{"securityGroupIds": []any{"sg-1"}},
					"managementPolicies": []any{"Observe"},
				}),
				managedFields: []metav1.ManagedFieldsEntry{
					managedBy("composed", metav1.ManagedFieldsOperationApply, `{"f:spec":{"f:managementPolicies":{}}}`),
					managedBy("provider", metav1.ManagedFieldsOperationUpdate, `{"f:spec":{"f:forProvider":{"f:securityGroupIds":{}}}}`),
				},
			},
			want: want{
				action:  ActionUpdate,
				changes: []FieldChange{{Path: "spec.managementPolicies[0]", Actual: &Value{Value: "Observe"}}},
			},
		},
		"ServerSideApplyRemovesOnlyItsManagersExclusiveFields": {
			reason: "Server-side apply as one manager removes the fields it alone owns, and keeps those another applier owns or co-owns, which the union of appliers would remove.",
			args: args{
				desired: mr(map[string]any{"forProvider": map[string]any{}}),
				live: mr(map[string]any{"forProvider": map[string]any{
					"cidrBlock":          "10.0.0.0/16",
					"enableDnsHostnames": true,
					"instanceTenancy":    "default",
				}}),
				managedFields: []metav1.ManagedFieldsEntry{
					managedBy("argocd-controller", metav1.ManagedFieldsOperationApply, `{"f:spec":{"f:forProvider":{"f:cidrBlock":{},"f:instanceTenancy":{}}}}`),
					managedBy("kubectl", metav1.ManagedFieldsOperationApply, `{"f:spec":{"f:forProvider":{"f:enableDnsHostnames":{},"f:instanceTenancy":{}}}}`),
				},
				applier: Applier{Mode: ApplyServerSide, FieldManager: "argocd-controller"},
			},
			want: want{
				action:  ActionUpdate,
				changes: []FieldChange{{Path: "spec.forProvider.cidrBlock", Actual: &Value{Value: "10.0.0.0/16"}}},
			},
		},
		"ServerSideApplyAsManagerOwningNothingRemovesNothing": {
			reason: "Server-side apply as a manager live does not record owns nothing, so it removes nothing, even though another applier owns the dropped fields.",
			args: args{
				desired: mr(map[string]any{"forProvider": map[string]any{}}),
				live:    mr(map[string]any{"forProvider": map[string]any{"cidrBlock": "10.0.0.0/16"}}),
				managedFields: []metav1.ManagedFieldsEntry{
					managedBy("kubectl", metav1.ManagedFieldsOperationApply, `{"f:spec":{"f:forProvider":{"f:cidrBlock":{}}}}`),
				},
				applier: Applier{Mode: ApplyServerSide, FieldManager: "argocd-controller"},
			},
			want: want{action: ActionNoOp},
		},
		"ClientSideApplyRemovesDroppedAnnotatedFields": {
			reason: "Client-side apply removes the fields the last-applied annotation has and the manifest drops, whoever owns them, and keeps live-only fields the annotation lacks, even ones kubectl's managedFields entry owns.",
			args: args{
				desired: mr(map[string]any{"forProvider": map[string]any{"cidrBlock": "10.0.0.0/16"}}),
				live: mr(map[string]any{"forProvider": map[string]any{
					"cidrBlock":          "10.0.0.0/16",
					"enableDnsHostnames": true,
					"instanceTenancy":    "default",
					"securityGroupIds":   []any{"sg-1"},
				}}),
				managedFields: []metav1.ManagedFieldsEntry{
					managedBy("kubectl-client-side-apply", metav1.ManagedFieldsOperationUpdate, `{"f:spec":{"f:forProvider":{"f:cidrBlock":{},"f:instanceTenancy":{}}}}`),
					managedBy("provider", metav1.ManagedFieldsOperationUpdate, `{"f:spec":{"f:forProvider":{"f:enableDnsHostnames":{},"f:securityGroupIds":{}}}}`),
				},
				annotations: map[string]string{
					LastAppliedConfigAnnotation: `{"spec":{"forProvider":{"cidrBlock":"10.0.0.0/16","enableDnsHostnames":true,"securityGroupIds":["sg-1"]}}}`,
				},
				applier: Applier{Mode: ApplyClientSide},
			},
			want: want{
				action: ActionUpdate,
				changes: []FieldChange{
					{Path: "spec.forProvider.enableDnsHostnames", Actual: &Value{Value: true}},
					{Path: "spec.forProvider.securityGroupIds[0]", Actual: &Value{Value: "sg-1"}},
				},
			},
		},
		"ClientSideApplyWithoutAnnotationRemovesNothing": {
			reason: "Client-side apply with no last-applied annotation has nothing to remove fields from, so it removes nothing, even fields kubectl's managedFields entry owns.",
			args: args{
				desired: mr(map[string]any{"forProvider": map[string]any{}}),
				live:    mr(map[string]any{"forProvider": map[string]any{"cidrBlock": "10.0.0.0/16"}}),
				managedFields: []metav1.ManagedFieldsEntry{
					managedBy("kubectl-client-side-apply", metav1.ManagedFieldsOperationUpdate, `{"f:spec":{"f:forProvider":{"f:cidrBlock":{}}}}`),
				},
				applier: Applier{Mode: ApplyClientSide},
			},
			want: want{action: ActionNoOp},
		},
		"ClientSideApplyWithUnparseableAnnotationRemovesNothing": {
			reason: "Client-side apply with a last-applied annotation that is not JSON has nothing to remove fields from, so it removes nothing.",
			args: args{
				desired: mr(map[string]any{"forProvider": map[string]any{}}),
				live:    mr(map[string]any{"forProvider": map[string]any{"cidrBlock": "10.0.0.0/16"}}),
				managedFields: []metav1.ManagedFieldsEntry{
					managedBy("kubectl-client-side-apply", metav1.ManagedFieldsOperationUpdate, `{"f:spec":{"f:forProvider":{"f:cidrBlock":{}}}}`),
				},
				annotations: map[string]string{LastAppliedConfigAnnotation: "{not json"},
				applier:     Applier{Mode: ApplyClientSide},
			},
			want: want{action: ActionNoOp},
		},
		"ClientSideApplyRemovesFieldDroppedFromAnnotatedList": {
			// CreateThreeWayJSONMergePatch(original, modified, current) here gives
			// {"spec":{"rules":[{"port":80}]}}: the list is replaced whole.
			reason: "A merge patch replaces a list whole, so a field the annotation's list element has and desired's drops is removed.",
			args: args{
				desired:     mr(map[string]any{"rules": []any{map[string]any{"port": int64(80)}}}),
				live:        mr(map[string]any{"rules": []any{map[string]any{"port": int64(80), "description": "old"}}}),
				annotations: map[string]string{LastAppliedConfigAnnotation: `{"spec":{"rules":[{"port":80,"description":"old"}]}}`},
				applier:     Applier{Mode: ApplyClientSide},
			},
			want: want{
				action:  ActionUpdate,
				changes: []FieldChange{{Path: "spec.rules[0].description", Actual: &Value{Value: "old"}}},
			},
		},
		"ClientSideApplyRemovesLiveOnlyFieldFromReplacedList": {
			// CreateThreeWayJSONMergePatch(original, modified, current) here also
			// gives {"spec":{"rules":[{"port":80}]}}: live's list differs from
			// desired's, so the patch replaces it even though the annotation's
			// list equals desired's.
			reason: "A live-only field inside a list that differs from desired's is removed, since the patch replaces the list, even when the annotation does not track the field.",
			args: args{
				desired:     mr(map[string]any{"rules": []any{map[string]any{"port": int64(80)}}}),
				live:        mr(map[string]any{"rules": []any{map[string]any{"port": int64(80), "description": "old"}}}),
				annotations: map[string]string{LastAppliedConfigAnnotation: `{"spec":{"rules":[{"port":80}]}}`},
				applier:     Applier{Mode: ApplyClientSide},
			},
			want: want{
				action:  ActionUpdate,
				changes: []FieldChange{{Path: "spec.rules[0].description", Actual: &Value{Value: "old"}}},
			},
		},
		"ClientSideApplyWithoutAnnotationStillReplacesLists": {
			// CreateThreeWayJSONMergePatch(nil, modified, current) here gives
			// {"spec":{"rules":[{"port":80}]}}: with no original nothing is
			// deleted, but the list live differs on is still replaced.
			reason: "Client-side apply with no last-applied annotation removes no key, but still replaces a list live differs on, dropping its live-only fields.",
			args: args{
				desired: mr(map[string]any{"rules": []any{map[string]any{"port": int64(80)}}}),
				live:    mr(map[string]any{"rules": []any{map[string]any{"port": int64(80), "description": "old"}}, "region": "eu-west-1"}),
				applier: Applier{Mode: ApplyClientSide},
			},
			want: want{
				action:  ActionUpdate,
				changes: []FieldChange{{Path: "spec.rules[0].description", Actual: &Value{Value: "old"}}},
			},
		},
		"ClientSideApplyKeepsUntrackedFieldBesideUnchangedList": {
			reason: "With live's list equal to desired's there is no patch for it, and a live-only key the annotation lacks survives.",
			args: args{
				desired:     mr(map[string]any{"rules": []any{map[string]any{"port": int64(80)}}}),
				live:        mr(map[string]any{"rules": []any{map[string]any{"port": int64(80)}}, "region": "eu-west-1"}),
				annotations: map[string]string{LastAppliedConfigAnnotation: `{"spec":{"rules":[{"port":80}]}}`},
				applier:     Applier{Mode: ApplyClientSide},
			},
			want: want{action: ActionNoOp},
		},
		"UndeterminedApplierRemovesEveryAppliersExclusiveFields": {
			reason: "With no telling which applier applies the manifest, removals are every applier's exclusively owned fields, as without an applier.",
			args: args{
				desired: mr(map[string]any{"forProvider": map[string]any{}}),
				live: mr(map[string]any{"forProvider": map[string]any{
					"cidrBlock":          "10.0.0.0/16",
					"enableDnsHostnames": true,
					"instanceTenancy":    "default",
				}}),
				managedFields: []metav1.ManagedFieldsEntry{
					managedBy("argocd-controller", metav1.ManagedFieldsOperationApply, `{"f:spec":{"f:forProvider":{"f:cidrBlock":{}}}}`),
					managedBy("kubectl", metav1.ManagedFieldsOperationApply, `{"f:spec":{"f:forProvider":{"f:enableDnsHostnames":{}}}}`),
					managedBy("provider", metav1.ManagedFieldsOperationUpdate, `{"f:spec":{"f:forProvider":{"f:instanceTenancy":{}}}}`),
				},
				applier: Applier{Mode: ApplyUndetermined, Candidates: []string{"argocd-controller", "kubectl"}},
			},
			want: want{
				action: ActionUpdate,
				changes: []FieldChange{
					{Path: "spec.forProvider.cidrBlock", Actual: &Value{Value: "10.0.0.0/16"}},
					{Path: "spec.forProvider.enableDnsHostnames", Actual: &Value{Value: true}},
				},
			},
		},
		"ListLengthChange": {
			reason: "Lists of different lengths diff as one whole-list change.",
			args: args{
				desired: mr(map[string]any{"forProvider": map[string]any{"zones": []any{"a"}}}),
				live:    mr(map[string]any{"forProvider": map[string]any{"zones": []any{"a", "b"}}}),
			},
			want: want{
				action: ActionUpdate,
				changes: []FieldChange{{
					Path:    "spec.forProvider.zones",
					Actual:  &Value{Value: []any{"a", "b"}},
					Planned: &Value{Value: []any{"a"}},
				}},
			},
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			if len(tc.args.managedFields) > 0 {
				tc.args.live.SetManagedFields(tc.args.managedFields)
			}
			if len(tc.args.annotations) > 0 {
				tc.args.live.SetAnnotations(tc.args.annotations)
			}

			got := Fallback(tc.args.desired, tc.args.live, tc.args.applier, "test")

			if !got.Approximate {
				t.Errorf("\n%s\nFallback(...): want Approximate, got exact", tc.reason)
			}
			if got.Action != tc.want.action {
				t.Errorf("\n%s\nFallback(...): want action %q, got %q", tc.reason, tc.want.action, got.Action)
			}
			if diff := cmp.Diff(tc.want.changes, got.Changes, cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("\n%s\nFallback(...): -want changes, +got:\n%s", tc.reason, diff)
			}
		})
	}
}

func TestFieldChanges(t *testing.T) {
	cases := map[string]struct {
		actual, planned map[string]any
		want            []FieldChange
	}{
		"DeleteIsActualOnly": {
			actual: map[string]any{"metadata": map[string]any{"labels": map[string]any{"team": "a"}}, "spec": map[string]any{"size": 1}},
			want: []FieldChange{
				{Path: "metadata.labels.team", Actual: &Value{Value: "a"}},
				{Path: "spec.size", Actual: &Value{Value: 1}},
			},
		},
		"CreateIsPlannedOnly": {
			planned: map[string]any{"spec": map[string]any{"size": 1}},
			want:    []FieldChange{{Path: "spec.size", Planned: &Value{Value: 1}}},
		},
		"Update": {
			actual:  map[string]any{"spec": map[string]any{"size": 1}},
			planned: map[string]any{"spec": map[string]any{"size": 2}},
			want:    []FieldChange{{Path: "spec.size", Actual: &Value{Value: 1}, Planned: &Value{Value: 2}}},
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			if diff := cmp.Diff(tc.want, FieldChanges(tc.actual, tc.planned)); diff != "" {
				t.Errorf("FieldChanges(...): -want, +got:\n%s", diff)
			}
		})
	}
}

// served returns spec as a resource carrying the status and server-managed
// metadata a live object has, alongside the identity a plan keeps.
func served(spec map[string]any) *unstructured.Unstructured {
	u := mr(spec)
	u.Object["metadata"] = map[string]any{
		"name":              "my-vpc",
		"namespace":         "default",
		"labels":            map[string]any{"team": "net"},
		"annotations":       map[string]any{"note": "kept"},
		"uid":               "1234",
		"resourceVersion":   "42",
		"generation":        int64(3),
		"creationTimestamp": "2026-01-01T00:00:00Z",
		"managedFields":     []any{map[string]any{"manager": "kubectl"}},
		"selfLink":          "/apis/x",
		"ownerReferences":   []any{map[string]any{"name": "owner"}},
	}
	u.Object["status"] = map[string]any{"atProvider": map[string]any{"id": "vpc-1"}}
	return u
}

// cleaned is what a plan should carry for a served object: spec and identity
// metadata only.
func cleaned(u *unstructured.Unstructured) *unstructured.Unstructured {
	out := u.DeepCopy()
	delete(out.Object, "status")
	md, _ := out.Object["metadata"].(map[string]any)
	for _, f := range []string{"uid", "resourceVersion", "generation", "creationTimestamp", "managedFields", "selfLink", "ownerReferences"} {
		delete(md, f)
	}
	return out
}

func TestFallbackObjects(t *testing.T) {
	desired := served(map[string]any{"forProvider": map[string]any{"cidrBlock": "10.1.0.0/16"}})
	live := served(map[string]any{"forProvider": map[string]any{"cidrBlock": "10.0.0.0/16"}})
	desiredIn, liveIn := desired.DeepCopy(), live.DeepCopy()

	t.Run("Update", func(t *testing.T) {
		got := Fallback(desired, live, Applier{}, "test")
		if diff := cmp.Diff(cleaned(live), got.Before); diff != "" {
			t.Errorf("Fallback(...).Before: -want cleaned live, +got:\n%s", diff)
		}
		if diff := cmp.Diff(cleaned(desired), got.After); diff != "" {
			t.Errorf("Fallback(...).After: -want cleaned desired, +got:\n%s", diff)
		}
		if diff := cmp.Diff(liveIn, live); diff != "" {
			t.Errorf("Fallback(...) mutated live: -want, +got:\n%s", diff)
		}
		if diff := cmp.Diff(desiredIn, desired); diff != "" {
			t.Errorf("Fallback(...) mutated desired: -want, +got:\n%s", diff)
		}
	})

	t.Run("Create", func(t *testing.T) {
		if got := Fallback(desired, nil, Applier{}, "test"); got.Before != nil {
			t.Errorf("Fallback(...).Before: want nil for a create, got %v", got.Before)
		}
	})
}

func TestRedactSecret(t *testing.T) {
	secret := func(data, stringData any) *unstructured.Unstructured {
		u := &unstructured.Unstructured{Object: map[string]any{"apiVersion": "v1", "kind": "Secret", "metadata": map[string]any{"name": "s"}}}
		if data != nil {
			u.Object["data"] = data
		}
		if stringData != nil {
			u.Object["stringData"] = stringData
		}
		return u
	}

	cases := map[string]struct {
		reason string
		in     *unstructured.Unstructured
		want   *unstructured.Unstructured
	}{
		"Nil": {
			reason: "Nil stays nil.",
		},
		"NotASecret": {
			reason: "Any other kind is returned as is.",
			in:     mr(map[string]any{"data": map[string]any{"k": "v"}}),
			want:   mr(map[string]any{"data": map[string]any{"k": "v"}}),
		},
		"Secret": {
			reason: "Each data and stringData value is redacted; keys and other fields stay.",
			in:     secret(map[string]any{"a": "x", "b": "y"}, map[string]any{"c": "z"}),
			want:   secret(map[string]any{"a": "(sensitive value)", "b": "(sensitive value)"}, map[string]any{"c": "(sensitive value)"}),
		},
		"MalformedData": {
			reason: "A data field that is not a map is redacted whole.",
			in:     secret("raw", nil),
			want:   secret("(sensitive value)", nil),
		},
		"Wrapped": {
			reason: "A Secret another resource wraps is redacted, in a list too; its siblings are not.",
			in: mr(map[string]any{
				"manifest": secret(map[string]any{"a.b": "x"}, nil).Object,
				"items": []any{
					map[string]any{"apiVersion": "v1", "kind": "ConfigMap", "data": map[string]any{"k": "v"}},
					secret(nil, map[string]any{"k": "x"}).Object,
				},
			}),
			want: mr(map[string]any{
				"manifest": secret(map[string]any{"a.b": "(sensitive value)"}, nil).Object,
				"items": []any{
					map[string]any{"apiVersion": "v1", "kind": "ConfigMap", "data": map[string]any{"k": "v"}},
					secret(nil, map[string]any{"k": "(sensitive value)"}).Object,
				},
			}),
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			var before *unstructured.Unstructured
			if tc.in != nil {
				before = tc.in.DeepCopy()
			}
			got := RedactSecret(tc.in)
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("\n%s\nRedactSecret(...): -want, +got:\n%s", tc.reason, diff)
			}
			if diff := cmp.Diff(before, tc.in); diff != "" {
				t.Errorf("\n%s\nRedactSecret(...): must not modify its input: -before, +after:\n%s", tc.reason, diff)
			}
		})
	}
}

func TestRedactSecretChanges(t *testing.T) {
	secret := schema.GroupVersionKind{Version: "v1", Kind: "Secret"}
	sens := &Value{Sensitive: true}
	val := func(s string) *Value { return &Value{Value: s} }
	wrapped := func(v string) map[string]any {
		return map[string]any{"apiVersion": "v1", "kind": "Secret", "data": map[string]any{"k": v}}
	}

	cases := map[string]struct {
		reason string
		gvk    schema.GroupVersionKind
		us     []*unstructured.Unstructured
		in     []FieldChange
		want   []FieldChange
	}{
		"SecretValues": {
			reason: "Both sides of data and stringData changes, including the whole field, become sensitive, keeping nil sides nil.",
			gvk:    secret,
			in: []FieldChange{
				{Path: "data.k", Actual: val("a"), Planned: val("b")},
				{Path: "stringData[a.b]", Planned: val("b")},
				{Path: "metadata.name", Actual: val("a"), Planned: val("b")},
				{Path: "database", Actual: val("a")},
				{Path: "data", Planned: val("x")},
			},
			want: []FieldChange{
				{Path: "data.k", Actual: sens, Planned: sens},
				{Path: "stringData[a.b]", Planned: sens},
				{Path: "metadata.name", Actual: val("a"), Planned: val("b")},
				{Path: "database", Actual: val("a")},
				{Path: "data", Planned: sens},
			},
		},
		"OtherKind": {
			reason: "Only core Secrets are redacted.",
			gvk:    schema.GroupVersionKind{Group: "example.org", Version: "v1", Kind: "Secret"},
			in:     []FieldChange{{Path: "data.k", Actual: val("a")}},
			want:   []FieldChange{{Path: "data.k", Actual: val("a")}},
		},
		"Wrapped": {
			reason: "Changes to a wrapped Secret's values become sensitive, whichever view holds it.",
			us:     []*unstructured.Unstructured{nil, mr(map[string]any{"manifest": wrapped("b")})},
			in: []FieldChange{
				{Path: "spec.manifest.data.k", Actual: val("a"), Planned: val("b")},
				{Path: "spec.manifest.metadata.name", Planned: val("b")},
				{Path: "spec.other.data.k", Planned: val("b")},
			},
			want: []FieldChange{
				{Path: "spec.manifest.data.k", Actual: sens, Planned: sens},
				{Path: "spec.manifest.metadata.name", Planned: val("b")},
				{Path: "spec.other.data.k", Planned: val("b")},
			},
		},
		"WholeSecret": {
			reason: "A change whose value holds a Secret, as when a list changes length, keeps it redacted.",
			in:     []FieldChange{{Path: "spec.items", Actual: &Value{Value: []any{}}, Planned: &Value{Value: []any{wrapped("b")}}}},
			want:   []FieldChange{{Path: "spec.items", Actual: &Value{Value: []any{}}, Planned: &Value{Value: []any{wrapped("(sensitive value)")}}}},
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			before := slices.Clone(tc.in)
			got := RedactSecretChanges(tc.gvk, tc.in, tc.us...)
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("\n%s\nRedactSecretChanges(...): -want, +got:\n%s", tc.reason, diff)
			}
			if diff := cmp.Diff(before, tc.in); diff != "" {
				t.Errorf("\n%s\nRedactSecretChanges(...): must not modify its input: -before, +after:\n%s", tc.reason, diff)
			}
		})
	}
}

func TestSortedChanges(t *testing.T) {
	in := []FieldChange{{Path: "b", RequiresReplace: true}, {Path: "a"}, {Path: "b"}}
	want := []FieldChange{{Path: "a"}, {Path: "b", RequiresReplace: true}, {Path: "b"}}
	if diff := cmp.Diff(want, SortedChanges(in)); diff != "" {
		t.Errorf("SortedChanges(...): -want, +got:\n%s", diff)
	}
	if in[0].Path != "b" || in[1].Path != "a" {
		t.Errorf("SortedChanges(...): must not modify its input, got %v", in)
	}
}

func TestSummaryChanges(t *testing.T) {
	cases := map[string]struct {
		in   Summary
		want int
	}{
		"None":     {in: Summary{NoOp: 2, Approximate: 1, Errored: 1}, want: 0},
		"Each":     {in: Summary{Create: 1, Update: 2, Destroy: 3, Replace: 4}, want: 10},
		"Replaced": {in: Summary{Replace: 1}, want: 1},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			if got := tc.in.Changes(); got != tc.want {
				t.Errorf("Changes(): want %d, got %d", tc.want, got)
			}
		})
	}
}

func TestFallbackInfersKubectlClientSideApplyWithoutAnnotation(t *testing.T) {
	desired := mr(map[string]any{"forProvider": map[string]any{}})
	live := mr(map[string]any{"forProvider": map[string]any{"cidrBlock": "10.0.0.0/16"}})
	live.SetManagedFields([]metav1.ManagedFieldsEntry{
		managedBy("kubectl-client-side-apply", metav1.ManagedFieldsOperationUpdate, `{"f:spec":{"f:forProvider":{"f:cidrBlock":{}}}}`),
	})

	got := Fallback(desired, live, ResolveApplier(live, ApplierFlags{}), "test")
	if got.Action != ActionNoOp || len(got.Changes) != 0 {
		t.Errorf("kubectl's client-side apply of an object without the last-applied annotation removes nothing: want a no-op, got %q with changes %+v", got.Action, got.Changes)
	}
}
