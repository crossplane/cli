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
	"context"
	"testing"
	"time"

	diffv1alpha1 "github.com/crossplane/upjet/v2/proto/diff/v1alpha1"
	"github.com/google/go-cmp/cmp"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	dt "github.com/crossplane/cli/v2/internal/diff/result"
	"github.com/crossplane/cli/v2/internal/plan"
)

// vpcRouter routes only VPCs, to client.
type vpcRouter struct {
	client diffv1alpha1.PlanServiceClient
}

func (r *vpcRouter) Route(gk schema.GroupKind) (diffv1alpha1.PlanServiceClient, bool) {
	return r.client, gk == vpcGVK.GroupKind()
}

// countingPlanClient answers Plan with rsp or err, counting calls.
type countingPlanClient struct {
	rsp   *diffv1alpha1.PlanResponse
	err   error
	calls int
}

func (c *countingPlanClient) Plan(context.Context, *diffv1alpha1.PlanRequest, ...grpc.CallOption) (*diffv1alpha1.PlanResponse, error) {
	c.calls++
	return c.rsp, c.err
}

// vpcDiff is a VPC diff of type t whose dry-run result is desired.
func vpcDiff(t dt.DiffType, name string) *dt.ResourceDiff {
	d := &dt.ResourceDiff{Gvk: vpcGVK, ResourceName: name, DiffType: t}
	d.Desired.Raw = vpc(name, "10.1.0.0/16")
	if t != dt.DiffTypeAdded {
		d.Current.Raw = vpc(name, "10.0.0.0/16")
	}
	return d
}

func TestPlanDiffs(t *testing.T) {
	ctx := context.Background()

	s := runtime.NewScheme()
	s.AddKnownTypeWithName(vpcGVK, &unstructured.Unstructured{})
	s.AddKnownTypeWithName(vpcGVK.GroupVersion().WithKind("VPCList"), &unstructured.UnstructuredList{})
	rm := meta.NewDefaultRESTMapper([]schema.GroupVersion{vpcGVK.GroupVersion()})
	rm.Add(vpcGVK, meta.RESTScopeRoot)

	keepAll := func(*unstructured.Unstructured) bool { return true }
	// An update with no visible change is a no-op, so this one has a change.
	update := &diffv1alpha1.PlanResponse{
		Action:  diffv1alpha1.Action_ACTION_UPDATE,
		Changes: []*diffv1alpha1.FieldChange{{Field: "spec.forProvider.cidrBlock", Actual: fieldValue("10.0.0.0/16"), Planned: fieldValue("10.1.0.0/16")}},
	}

	replace := &diffv1alpha1.PlanResponse{
		Action: diffv1alpha1.Action_ACTION_REPLACE,
		Changes: []*diffv1alpha1.FieldChange{
			{Field: "spec.forProvider.cidrBlock", Actual: fieldValue("10.0.0.0/16"), Planned: fieldValue("10.1.0.0/16"), RequiresReplace: true},
			{Field: "spec.forProvider.key", Actual: &diffv1alpha1.FieldValue{Kind: &diffv1alpha1.FieldValue_Absence{Absence: diffv1alpha1.Absence_ABSENCE_SENSITIVE}}},
		},
	}
	setPolicies := func(u *unstructured.Unstructured, policies ...string) {
		_ = unstructured.SetNestedStringSlice(u.Object, policies, "spec", "managementPolicies")
	}
	// withPolicies sets the desired policies. The live ones stay unset, which
	// allows an update.
	withPolicies := func(t dt.DiffType, name string, policies ...string) *dt.ResourceDiff {
		d := vpcDiff(t, name)
		setPolicies(d.Desired.Raw, policies...)
		return d
	}
	observe := withPolicies(dt.DiffTypeEqual, "observe", "Observe")
	lateInit := withPolicies(dt.DiffTypeEqual, "late-init", "Observe", "LateInitialize")
	noUpdate := withPolicies(dt.DiffTypeEqual, "no-update", "Create", "Delete", "Observe")
	paused := withPolicies(dt.DiffTypeEqual, "paused")
	all := withPolicies(dt.DiffTypeEqual, "all", "*")
	canUpdate := withPolicies(dt.DiffTypeEqual, "can-update", "Observe", "Update")
	observeModified := withPolicies(dt.DiffTypeModified, "observe-modified", "Observe")
	observeToAll := withPolicies(dt.DiffTypeModified, "observe-to-all", "*")
	setPolicies(observeToAll.Current.Raw, "Observe")
	allToObserve := withPolicies(dt.DiffTypeModified, "all-to-observe", "Observe")
	setPolicies(allToObserve.Current.Raw, "*")

	cm := &dt.ResourceDiff{Gvk: cmGVK, ResourceName: "cm", DiffType: dt.DiffTypeModified}
	cm.Desired.Raw = obj(cmGVK, "cm", nil)
	cmEqual := &dt.ResourceDiff{Gvk: cmGVK, ResourceName: "cm-eq", DiffType: dt.DiffTypeEqual}
	cmEqual.Desired.Raw = obj(cmGVK, "cm-eq", nil)

	cases := map[string]struct {
		reason    string
		crds      []runtime.Object
		rsp       *diffv1alpha1.PlanResponse
		err       error
		keep      func(*unstructured.Unstructured) bool
		diffs     map[string]*dt.ResourceDiff
		want      map[string]plan.Action
		wantCalls int
		check     func(t *testing.T, got map[string]*plan.ResourcePlan)
	}{
		"Routed": {
			reason:    "A routed modified diff is planned by its diff server.",
			rsp:       update,
			diffs:     diffs(vpcDiff(dt.DiffTypeModified, "a")),
			want:      map[string]plan.Action{vpcDiff(dt.DiffTypeModified, "a").GetDiffKey(): plan.ActionUpdate},
			wantCalls: 1,
		},
		"Unrouted": {
			reason: "A kind no diff server serves gets no entry, kept equal or not, so its engine plan stands.",
			keep:   keepAll,
			diffs:  diffs(cm, cmEqual),
			want:   map[string]plan.Action{},
		},
		"RoutedNonManagedCRD": {
			reason: "A routed kind whose cluster CRD is not a managed resource gets no entry, so its engine plan stands and is never approximate.",
			crds:   []runtime.Object{providerConfigLikeCRD()},
			rsp:    update,
			diffs:  diffs(vpcDiff(dt.DiffTypeModified, "a")),
			want:   map[string]plan.Action{},
		},
		"Removed": {
			reason: "A removal is not planned: providers plan no deletes.",
			rsp:    update,
			diffs:  diffs(vpcDiff(dt.DiffTypeRemoved, "a")),
			want:   map[string]plan.Action{},
		},
		"EqualNotKept": {
			reason: "An equal diff keep declines, such as the XR's own, is not planned.",
			rsp:    update,
			diffs:  diffs(vpcDiff(dt.DiffTypeEqual, "a")),
			want:   map[string]plan.Action{},
		},
		"UpdateNeedsPolicy": {
			reason: "An update is planned only when the policies allow Update.",
			rsp:    update,
			keep:   keepAll,
			diffs:  diffs(observe, lateInit, noUpdate, paused, all, canUpdate, observeModified),
			want: map[string]plan.Action{
				observe.GetDiffKey():         plan.ActionNoOp,
				lateInit.GetDiffKey():        plan.ActionNoOp,
				noUpdate.GetDiffKey():        plan.ActionNoOp,
				paused.GetDiffKey():          plan.ActionNoOp,
				all.GetDiffKey():             plan.ActionUpdate,
				canUpdate.GetDiffKey():       plan.ActionUpdate,
				observeModified.GetDiffKey(): plan.ActionNoOp,
			},
			wantCalls: 7,
		},
		"DesiredPoliciesDecide": {
			reason: "When the policies change, the desired ones decide, not the live ones.",
			rsp:    update,
			diffs:  diffs(observeToAll, allToObserve),
			want: map[string]plan.Action{
				observeToAll.GetDiffKey(): plan.ActionUpdate,
				allToObserve.GetDiffKey(): plan.ActionNoOp,
			},
			wantCalls: 2,
		},
		"ReplaceNeedsPolicy": {
			reason:    "A replacement the policies don't allow leaves only the sensitive paths, for redaction.",
			rsp:       replace,
			diffs:     diffs(observeModified),
			want:      map[string]plan.Action{observeModified.GetDiffKey(): plan.ActionNoOp},
			wantCalls: 1,
			check: func(t *testing.T, got map[string]*plan.ResourcePlan) {
				t.Helper()
				p := got[observeModified.GetDiffKey()]
				want := plan.ResourcePlan{
					Action:  plan.ActionNoOp,
					Changes: []plan.FieldChange{{Path: "spec.forProvider.key", Actual: &plan.Value{Sensitive: true}}},
				}
				if diff := cmp.Diff(want, plan.ResourcePlan{Action: p.Action, Changes: p.Changes, ReplacePaths: p.ReplacePaths}); diff != "" {
					t.Errorf("PlanDiffs(...): -want, +got:\n%s", diff)
				}
			},
		},
		"CreateKept": {
			reason:    "A create the policies allow stands without Update: the external resource can be missing although the managed resource exists.",
			rsp:       &diffv1alpha1.PlanResponse{Action: diffv1alpha1.Action_ACTION_CREATE},
			keep:      keepAll,
			diffs:     diffs(noUpdate),
			want:      map[string]plan.Action{noUpdate.GetDiffKey(): plan.ActionCreate},
			wantCalls: 1,
		},
		"KeptEqualNoOp": {
			reason:    "A kept equal diff is planned; the provider's no-op is returned for the merge to drop.",
			rsp:       &diffv1alpha1.PlanResponse{Action: diffv1alpha1.Action_ACTION_NO_OP},
			keep:      keepAll,
			diffs:     diffs(vpcDiff(dt.DiffTypeEqual, "a")),
			want:      map[string]plan.Action{vpcDiff(dt.DiffTypeEqual, "a").GetDiffKey(): plan.ActionNoOp},
			wantCalls: 1,
		},
		"NotSupported": {
			reason:    "DIFF_COMPUTATION_NOT_SUPPORTED is an approximate plan, not an error.",
			err:       notSupportedErr(t),
			diffs:     diffs(vpcDiff(dt.DiffTypeModified, "a")),
			want:      map[string]plan.Action{vpcDiff(dt.DiffTypeModified, "a").GetDiffKey(): plan.ActionUpdate},
			wantCalls: 1,
			check: func(t *testing.T, got map[string]*plan.ResourcePlan) {
				t.Helper()
				if p := got[vpcDiff(dt.DiffTypeModified, "a").GetDiffKey()]; !p.Approximate || p.Error != "" {
					t.Errorf("PlanDiffs(...): want an approximate plan, got %+v", p)
				}
			},
		},
		"Error": {
			reason:    "A diff server error is a per-resource error plan.",
			err:       status.Error(codes.Internal, "boom"),
			diffs:     diffs(vpcDiff(dt.DiffTypeAdded, "a")),
			want:      map[string]plan.Action{vpcDiff(dt.DiffTypeAdded, "a").GetDiffKey(): ""},
			wantCalls: 1,
			check: func(t *testing.T, got map[string]*plan.ResourcePlan) {
				t.Helper()
				if p := got[vpcDiff(dt.DiffTypeAdded, "a").GetDiffKey()]; p.Error == "" {
					t.Errorf("PlanDiffs(...): want an error plan, got %+v", p)
				}
			},
		},
		"MixedKinds": {
			reason: "Each routed diff in the map is planned once; an unrouted one alongside gets no entry.",
			rsp:    update,
			diffs:  diffs(vpcDiff(dt.DiffTypeModified, "a"), vpcDiff(dt.DiffTypeModified, "b"), cm),
			want: map[string]plan.Action{
				vpcDiff(dt.DiffTypeModified, "a").GetDiffKey(): plan.ActionUpdate,
				vpcDiff(dt.DiffTypeModified, "b").GetDiffKey(): plan.ActionUpdate,
			},
			wantCalls: 2,
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			pc := &countingPlanClient{rsp: tc.rsp, err: tc.err}
			crds, _ := newCRDs(t, tc.crds...)
			kube := fake.NewClientBuilder().WithScheme(s).Build()
			p := NewPlanner(kube, rm, crds, "default", &vpcRouter{client: pc}, time.Second)

			got := PlanDiffs(ctx, p, tc.keep, tc.diffs)

			actions := map[string]plan.Action{}
			for k, rp := range got {
				actions[k] = rp.Action
			}
			if len(actions) != len(tc.want) {
				t.Errorf("%s\nPlanDiffs(...): want %v, got %v", tc.reason, tc.want, actions)
			}
			for k, a := range tc.want {
				if g, ok := actions[k]; !ok || g != a {
					t.Errorf("%s\nPlanDiffs(...)[%q]: want %q, got %q (present %t)", tc.reason, k, a, g, ok)
				}
			}
			if pc.calls != tc.wantCalls {
				t.Errorf("%s\nPlanDiffs(...): want %d Plan calls, got %d", tc.reason, tc.wantCalls, pc.calls)
			}
			if tc.check != nil {
				tc.check(t, got)
			}
		})
	}
}
