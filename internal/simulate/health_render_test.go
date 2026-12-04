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
	"testing"

	"github.com/google/go-cmp/cmp"
	corev1 "k8s.io/api/core/v1"

	"github.com/crossplane/cli/v2/internal/diff/renderer"
	dt "github.com/crossplane/cli/v2/internal/diff/result"
	tu "github.com/crossplane/cli/v2/internal/diff/testutils"
	"github.com/crossplane/cli/v2/internal/health"
	ht "github.com/crossplane/cli/v2/internal/health/healthtest"
)

// TestRenderDiffHealth renders reports through the production path: the
// assembler, then the Run it stored, then the human diff renderer.
func TestRenderDiffHealth(t *testing.T) {
	failing := ht.NewHealth(health.Failing).WithSynced(corev1.ConditionFalse, "ReconcileError", "boom").Build()
	notReady := ht.NewHealth(health.NotReady).WithReady(corev1.ConditionFalse, "Creating", "").Build()
	cm := func(name string) corev1.ObjectReference {
		return corev1.ObjectReference{APIVersion: "v1", Kind: "ConfigMap", Name: name}
	}
	qaRef := corev1.ObjectReference{APIVersion: "example.org/v1", Kind: "XNetwork", Name: "qa"}
	child := corev1.ObjectReference{APIVersion: "example.org/v1", Kind: "XSubnet", Name: "child"}

	// Composition net reaches three nested XRs; composition other reaches the
	// same top XR, and filters qa.
	comp := nestedCompReport(3)
	comp.Compositions = append(comp.Compositions, dt.CompositionDiff{Name: "other", ImpactAnalysis: []dt.XRImpact{
		{ObjectReference: qaRef, Status: dt.XRStatusFiltered, FilterReason: dt.FilterReasonDeleting},
		{ObjectReference: xrRef, Status: dt.XRStatusUnchanged, Health: comp.Compositions[0].ImpactAnalysis[0].Health},
	}})

	xr := &dt.XRReport{Groups: []dt.XRDiffGroup{
		{XR: xrRef, Diffs: map[string]*dt.ResourceDiff{}, Health: dt.CompositeHealth{XR: failing, Composed: []dt.ResourceHealth{
			{ObjectReference: cm("a-cm"), Health: failing},
			{ObjectReference: child, Health: notReady},
			{ObjectReference: cm("b-cm"), Via: &child, Health: notReady},
		}}},
		{XR: qaRef, Diffs: map[string]*dt.ResourceDiff{}, Health: dt.CompositeHealth{Composed: []dt.ResourceHealth{
			{ObjectReference: cm("q-cm"), Health: notReady},
		}}},
	}}

	type args struct {
		xr   *dt.XRReport
		comp *dt.CompDiffOutput
	}
	cases := map[string]struct {
		reason string
		args   args
		want   string
	}{
		"CompDiff": {
			reason: "Each impact, nested, filtered or shared across compositions, lists the unhealthy resources the stored Run gives it, and the Health: line counts the run once.",
			args:   args{comp: comp},
			want: `=== Composition Changes ===

No changes detected in composition net

=== Affected Composite Resources ===

  ✓ XNetwork/prod (cluster-scoped)
  ✓ XSubnet/child (cluster-scoped) ⚠ not ready (Ready=False, Creating)
  ✓ XZone/grand (cluster-scoped) ⚠ failing (Synced=False, ReconcileError): boom

=== Impact Analysis ===

All composite resources are up-to-date. No downstream resource changes detected.

XR: XNetwork/prod
  Unhealthy resources without changes:
    ConfigMap/a-cm ⚠ failing (Synced=False, ReconcileError): boom

XR: XSubnet/child
  Unhealthy resources without changes:
    ConfigMap/b-cm ⚠ not ready (Ready=False, Creating)

XR: XZone/grand
  Unhealthy resources without changes:
    ConfigMap/c-cm ⚠ paused

================================================================================

=== Composition Changes ===

No changes detected in composition other

=== Affected Composite Resources ===

  ✓ XNetwork/prod (cluster-scoped)

=== Impact Analysis ===

All composite resources are up-to-date. No downstream resource changes detected.

XR: XNetwork/prod
  Unhealthy resources without changes:
    ConfigMap/a-cm ⚠ failing (Synced=False, ReconcileError): boom

Health: 2 of 3 XRs unhealthy before apply; 1 resource failing (Synced=False), 1 not ready, 1 paused.
`,
		},
		"XRDiffGrouped": {
			reason: "Each XR section lists the unhealthy resources the stored Run gives it, and the Health: line counts the run.",
			args:   args{xr: xr},
			want: `=== XNetwork/prod ===

⚠ failing (Synced=False, ReconcileError): boom

No changes.

Unhealthy resources without changes:
  ConfigMap/a-cm ⚠ failing (Synced=False, ReconcileError): boom
  XSubnet/child ⚠ not ready (Ready=False, Creating)
    ConfigMap/b-cm ⚠ not ready (Ready=False, Creating)

=== XNetwork/qa ===

No changes.

Unhealthy resources without changes:
  ConfigMap/q-cm ⚠ not ready (Ready=False, Creating)

================================================================================
Total: no changes across 2 XRs (2 unchanged)
Health: 1 of 1 XR unhealthy before apply; 1 resource failing (Synced=False), 3 not ready.
`,
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			var buf bytes.Buffer
			opts := renderer.DefaultDiffOptions()
			opts.UseColors = false
			opts.Stdout, opts.Stderr = &buf, &bytes.Buffer{}

			var err error
			if tc.args.comp != nil {
				err = renderCompDiff(tu.TestLogger(t, false), opts, tc.args.comp, nil, FromCompReport(tc.args.comp, nil, nil))
			} else {
				err = renderXRDiff(tu.TestLogger(t, false), opts, tc.args.xr, nil, FromXRReport(tc.args.xr, nil, nil))
			}
			if err != nil {
				t.Fatalf("%s\nrender...Diff(...): unexpected error: %v", tc.reason, err)
			}
			if diff := cmp.Diff(tc.want, buf.String()); diff != "" {
				t.Errorf("%s\nrender...Diff(...): -want, +got:\n%s", tc.reason, diff)
			}
		})
	}
}
