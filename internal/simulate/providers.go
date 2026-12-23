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
	"slices"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	xpv2 "github.com/crossplane/crossplane/apis/v2/core/v2"

	dt "github.com/crossplane/cli/v2/internal/diff/result"
	"github.com/crossplane/cli/v2/internal/plan"
)

// PlanDiffs plans the engine's resource diffs against the provider diff
// servers p routes to, keyed by diff key, for FromCompReport
// to merge.
//
// Removals are not planned: a provider plans no deletes, so the engine's
// stands. An equal diff is planned only when keep reports true for it (nil
// keeps none), which leaves out the XR's own diff the engine always stores. A
// kind no diff server serves, or whose cluster CRD is not a managed resource,
// is not planned either, so its engine plan stands and is never approximate.
//
// An update or replacement is dropped, leaving the engine's changes, when the
// resource's managementPolicies don't allow Update: Crossplane makes neither.
func PlanDiffs(ctx context.Context, p *Planner, keep func(*unstructured.Unstructured) bool, diffs map[string]*dt.ResourceDiff) map[string]*plan.ResourcePlan {
	plans := map[string]*plan.ResourcePlan{}

	// Plans run sequentially, like resource simulate.
	// TODO(jcogilvie): plan the compositions in parallel with an errgroup.
	for key, d := range diffs {
		if d.DiffType == dt.DiffTypeRemoved || d.Desired.Raw == nil {
			continue
		}
		if d.DiffType == dt.DiffTypeEqual && (keep == nil || !keep(d.Desired.Raw)) {
			continue
		}
		if !p.CanPlan(ctx, d.Gvk) {
			continue
		}

		// Copies, because PlanWithLive merges external tags into desired.
		// Desired.Raw is the server-side dry run's result, and Current.Raw
		// the live resource the engine matched, nil for a create.
		rp := p.PlanWithLive(ctx, d.Desired.Raw.DeepCopy(), d.Current.Raw.DeepCopy())
		if !allowsUpdate(d.Desired.Raw) {
			dropUpdate(rp)
		}
		plans[key] = rp
	}

	return plans
}

// allowsUpdate reports whether u's managementPolicies let Crossplane update its
// external resource. Unset policies allow every action. An empty list allows
// none: it pauses the resource.
func allowsUpdate(u *unstructured.Unstructured) bool {
	policies, ok, _ := unstructured.NestedStringSlice(u.Object, "spec", "managementPolicies")
	return !ok || slices.Contains(policies, string(xpv2.ManagementActionAll)) || slices.Contains(policies, string(xpv2.ManagementActionUpdate))
}

// dropUpdate turns a planned update or replacement into a no-op. It keeps the
// paths the provider marks sensitive, so the engine's own changes are still
// redacted. It leaves a create alone, even when the policies don't allow
// Create.
func dropUpdate(rp *plan.ResourcePlan) {
	if rp.Action != plan.ActionUpdate && rp.Action != plan.ActionReplace {
		return
	}
	rp.Action, rp.Changes, rp.ReplacePaths = plan.ActionNoOp, sensitivePaths(rp.Changes), nil
}

func isChange(a plan.Action) bool {
	switch a {
	case plan.ActionCreate, plan.ActionUpdate, plan.ActionReplace, plan.ActionDelete:
		return true
	case plan.ActionNoOp:
	}

	return false
}
