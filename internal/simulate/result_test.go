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
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"
	corev1 "k8s.io/api/core/v1"

	dt "github.com/crossplane/cli/v2/internal/diff/result"
	"github.com/crossplane/cli/v2/internal/health"
	ht "github.com/crossplane/cli/v2/internal/health/healthtest"
	"github.com/crossplane/cli/v2/internal/plan"
)

func TestRenderPlanGrouped(t *testing.T) {
	xr := plan.ResourceRef{APIVersion: "example.org/v1", Kind: "XNetwork", Name: "prod-network"}
	pinned := plan.ResourceRef{APIVersion: "example.org/v1", Kind: "XNetwork", Name: "staging-network"}
	r := Result{
		Summary: plan.Summary{Update: 1, Destroy: 1, NoOp: 1},
		Plans: []*plan.ResourcePlan{
			// The XR's own no-op plan is not printed.
			{APIVersion: xr.APIVersion, Kind: xr.Kind, Name: xr.Name, Action: plan.ActionNoOp, Composite: &xr},
			{
				APIVersion: "ec2.aws.upbound.io/v1beta1", Kind: "SecurityGroupRule", Name: "prod-network-ssh",
				Action: plan.ActionUpdate, Composite: &xr,
				Changes: []plan.FieldChange{{Path: "spec.forProvider.fromPort", Actual: &plan.Value{Value: 22}, Planned: &plan.Value{Value: 2222}}},
			},
			{
				APIVersion: "ec2.aws.upbound.io/v1beta1", Kind: "Route", Name: "prod-network-default",
				Action: plan.ActionDelete, Composite: &xr,
				Changes: plan.FieldChanges(map[string]any{"spec": map[string]any{"region": "us-west-1"}}, nil),
			},
		},
		Composites: []CompositeResult{
			{Ref: xr, Status: CompositeChanged},
			{Ref: pinned, Status: CompositeDeferred, Reason: "manualPolicy", Detail: "compositionRevisionRef: net-6"},
		},
	}
	want := `XR: XNetwork.example.org prod-network
  [~] SecurityGroupRule.ec2.aws.upbound.io prod-network-ssh (update)
      spec:
        forProvider:
          ~ fromPort: 22 -> 2222

  [-] Route.ec2.aws.upbound.io prod-network-default (delete)

XR: XNetwork.example.org staging-network (deferred)
    Pinned to a composition revision (compositionRevisionRef: net-6); apply changes nothing until the
    revision advances. Rerun with --include-pinned to preview that moment.

Plan: 0 to add, 1 to change, 1 to destroy.
1 composite resource deferred (pinned to a composition revision).
`
	var buf bytes.Buffer
	r2, _ := NewRenderer(plan.FormatPlan, false, 0)
	if err := r2.Render(&buf, r); err != nil {
		t.Fatalf("Render(plan): unexpected error: %v", err)
	}
	if diff := cmp.Diff(want, buf.String()); diff != "" {
		t.Errorf("Render(plan): -want, +got:\n%s", diff)
	}
}

func TestRenderPlanCompositeDetail(t *testing.T) {
	xr := plan.ResourceRef{APIVersion: "example.org/v1", Kind: "XNetwork", Name: "prod-network"}
	r := Result{
		Result:     plan.Result{},
		Composites: []CompositeResult{{Ref: xr, Status: CompositeUnchanged, Pinned: true, Detail: "rendered against pinned revision net-6 with the changed functions"}},
	}
	want := `XR: XNetwork.example.org prod-network
    rendered against pinned revision net-6 with the changed functions

Plan: 0 to add, 0 to change, 0 to destroy.
`
	var buf bytes.Buffer
	r2, _ := NewRenderer(plan.FormatPlan, false, 0)
	if err := r2.Render(&buf, r); err != nil {
		t.Fatalf("Render(plan): unexpected error: %v", err)
	}
	if diff := cmp.Diff(want, buf.String()); diff != "" {
		t.Errorf("Render(plan): -want, +got:\n%s", diff)
	}
}

func TestRenderPlanPinnedHeader(t *testing.T) {
	xr := plan.ResourceRef{APIVersion: "example.org/v1", Kind: "XNetwork", Name: "prod-network"}
	var buf bytes.Buffer
	r, _ := NewRenderer(plan.FormatPlan, false, 0)
	if err := r.Render(&buf, Result{Composites: []CompositeResult{{Ref: xr, Status: CompositeUnchanged, Pinned: true}}}); err != nil {
		t.Fatalf("Render(plan): unexpected error: %v", err)
	}
	if want := "XR: XNetwork.example.org prod-network (pinned)\n"; !strings.HasPrefix(buf.String(), want) {
		t.Errorf("Render(plan): want prefix %q, got %q", want, buf.String())
	}
}

func TestRenderPlanCompositions(t *testing.T) {
	comp := plan.ResourceRef{APIVersion: "apiextensions.crossplane.io/v1", Kind: "Composition", Name: "net"}
	same := plan.ResourceRef{APIVersion: comp.APIVersion, Kind: comp.Kind, Name: "same"}
	fed := plan.ResourceRef{APIVersion: comp.APIVersion, Kind: comp.Kind, Name: "fed"}
	unknown := plan.ResourceRef{APIVersion: comp.APIVersion, Kind: comp.Kind, Name: "unknown"}
	xr := plan.ResourceRef{APIVersion: "example.org/v1", Kind: "XNetwork", Name: "prod-network"}
	newXR := plan.ResourceRef{APIVersion: "example.org/v1", Kind: "XNetwork", Name: "new-network"}
	r := Result{
		Summary: plan.Summary{Update: 2, NoOp: 2},
		Plans: []*plan.ResourcePlan{
			{
				APIVersion: comp.APIVersion, Kind: comp.Kind, Name: comp.Name, Action: plan.ActionUpdate,
				Changes: []plan.FieldChange{{Path: "spec.mode", Actual: &plan.Value{Value: "Resources"}, Planned: &plan.Value{Value: "Pipeline"}}},
			},
			{APIVersion: same.APIVersion, Kind: same.Kind, Name: same.Name, Action: plan.ActionNoOp},
			{APIVersion: fed.APIVersion, Kind: fed.Kind, Name: fed.Name, Action: plan.ActionNoOp},
			{APIVersion: unknown.APIVersion, Kind: unknown.Kind, Name: unknown.Name, Action: plan.ActionNoOp},
			{
				APIVersion: "ec2.aws.upbound.io/v1beta1", Kind: "VPC", Name: "prod-network",
				Action: plan.ActionUpdate, Composite: &xr,
				Changes: []plan.FieldChange{{Path: "spec.forProvider.region", Actual: &plan.Value{Value: "us-west-1"}, Planned: &plan.Value{Value: "us-east-1"}}},
			},
		},
		Composites: []CompositeResult{
			{Ref: xr, Status: CompositeChanged},
			// A supplied composite rendered under a skipped Composition.
			{Ref: newXR, Status: CompositeUnchanged, Supplied: true, Composition: &fed},
		},
		Compositions: []CompositionResult{
			{Ref: comp, RevisionImpact: &RevisionImpact{ChangeScope: "spec", CreatesRevision: true, RepointedComposites: 1}},
			{Ref: same, RevisionImpact: &RevisionImpact{ChangeScope: "none"}, ImpactAnalysisSkipped: true},
			{Ref: fed, RevisionImpact: &RevisionImpact{ChangeScope: "none"}, ImpactAnalysisSkipped: true},
			// No determined impact prints no line.
			{Ref: unknown},
		},
		Notes: []string{"Provider plan not run."},
	}
	want := `[~] Composition.apiextensions.crossplane.io net (update)
    Applying this creates a new CompositionRevision, which 1 composite would adopt.
    spec:
      ~ mode: "Resources" -> "Pipeline"

[=] Composition.apiextensions.crossplane.io same (no-op)
    Applying this creates no new CompositionRevision. Impact analysis skipped.

[=] Composition.apiextensions.crossplane.io fed (no-op)
    Applying this creates no new CompositionRevision. Impact analysis skipped for the cluster's composites; 1 composite from --resource-file rendered.

[=] Composition.apiextensions.crossplane.io unknown (no-op)

XR: XNetwork.example.org prod-network
  [~] VPC.ec2.aws.upbound.io prod-network (update)
      spec:
        forProvider:
          ~ region: "us-west-1" -> "us-east-1"

XR: XNetwork.example.org new-network (from --resource-file)

Plan: 0 to add, 2 to change, 0 to destroy.

Note: Provider plan not run.
`
	var buf bytes.Buffer
	pr, _ := NewRenderer(plan.FormatPlan, false, 0)
	if err := pr.Render(&buf, r); err != nil {
		t.Fatalf("Render(plan): unexpected error: %v", err)
	}
	if diff := cmp.Diff(want, buf.String()); diff != "" {
		t.Errorf("Render(plan): -want, +got:\n%s", diff)
	}
}

func TestRenderJSONProjectFields(t *testing.T) {
	xr := plan.ResourceRef{APIVersion: "example.org/v1", Kind: "XNetwork", Name: "prod-network"}
	in := Result{
		Composites: []CompositeResult{{Ref: xr, Status: CompositeDeferred, Reason: "manualPolicy"}},
		Compositions: []CompositionResult{{
			Ref:            plan.ResourceRef{APIVersion: "apiextensions.crossplane.io/v1", Kind: "Composition", Name: "net"},
			RevisionImpact: &RevisionImpact{ChangeScope: "spec", CreatesRevision: true, RepointedComposites: 2, PredictedRevision: "net-abc1234"},
		}},
		Errors: []Error{{
			Ref: &xr, Message: "invalid",
			ValidationFailures: []ValidationFailure{{
				APIVersion: "v1", Kind: "ConfigMap", Name: "cm", Status: "invalid",
				Errors: []FieldValidationError{{Type: "schema", Field: "data", Message: "bad"}},
			}},
		}},
		Warnings: []Warning{{Message: "heads up", Context: map[string]string{"k": "v"}}},
		Notes:    []string{"a note"},

		FormatVersion: plan.ResultFormatVersion,
		Errored:       true,
		Summary:       plan.Summary{Destroy: 1},
		Plans: []*plan.ResourcePlan{{
			APIVersion: "v1", Kind: "ConfigMap", Name: "cm", Action: plan.ActionDelete, Composite: &xr,
			Changes: []plan.FieldChange{{Path: "data.k", Actual: &plan.Value{Value: "v"}}},
			DryRun:  &plan.Verification{SkipReason: "forbidden", Detail: "no create permission"},
		}},
	}
	var buf bytes.Buffer
	r, _ := NewRenderer(plan.FormatJSON, false, 0)
	if err := r.Render(&buf, in); err != nil {
		t.Fatalf("Render(json): unexpected error: %v", err)
	}
	got := Result{}
	if err := json.Unmarshal(buf.Bytes(), &got); err != nil {
		t.Fatalf("Render(json): output is not valid JSON: %v", err)
	}
	if diff := cmp.Diff(in, got, cmpopts.IgnoreUnexported(Result{})); diff != "" {
		t.Errorf("Render(json): -want, +got:\n%s", diff)
	}

	// The top-level keys keep summary, composites and compositions ahead of
	// the plans, and summary carries the deferred count. Summary is not a flat
	// map of counts: the health counts nest under summary.health.
	dec := json.NewDecoder(&buf)
	var keys []string
	if _, err := dec.Token(); err != nil {
		t.Fatalf("Render(json): cannot read opening brace: %v", err)
	}
	for dec.More() {
		k, err := dec.Token()
		if err != nil {
			t.Fatalf("Render(json): cannot read key: %v", err)
		}
		keys = append(keys, k.(string))
		var v json.RawMessage
		if err := dec.Decode(&v); err != nil {
			t.Fatalf("Render(json): cannot read value of %q: %v", k, err)
		}
		if k == "summary" {
			var sum struct {
				Destroy  int            `json:"destroy"`
				Deferred int            `json:"deferred"`
				Health   map[string]int `json:"health"`
			}
			if err := json.Unmarshal(v, &sum); err != nil {
				t.Fatalf("Render(json): summary does not hold counts: %v", err)
			}
			if sum.Deferred != 1 || sum.Destroy != 1 || sum.Health == nil {
				t.Errorf("Render(json): summary: want destroy 1, deferred 1 and health counts, got %+v", sum)
			}
		}
	}
	wantKeys := []string{"formatVersion", "errored", "summary", "composites", "compositions", "plans", "errors", "warnings", "notes"}
	if diff := cmp.Diff(wantKeys, keys); diff != "" {
		t.Errorf("Render(json): top-level keys: -want, +got:\n%s", diff)
	}
}

func TestRenderYAMLSummaryDeferred(t *testing.T) {
	xr := plan.ResourceRef{APIVersion: "example.org/v1", Kind: "XNetwork", Name: "prod-network"}
	in := NewResult(nil, []CompositeResult{{Ref: xr, Status: CompositeDeferred}}, nil)
	var buf bytes.Buffer
	r, _ := NewRenderer(plan.FormatYAML, false, 0)
	if err := r.Render(&buf, in); err != nil {
		t.Fatalf("Render(yaml): unexpected error: %v", err)
	}
	// YAML goes through MarshalJSON, so deferred sits inside summary.
	if want := "summary:\n  approximate: 0\n  create: 0\n  deferred: 1\n"; !strings.Contains(buf.String(), want) {
		t.Errorf("Render(yaml): want %q in:\n%s", want, buf.String())
	}
}

func TestNewResult(t *testing.T) {
	xr := plan.ResourceRef{APIVersion: "example.org/v1", Kind: "XNetwork", Name: "prod-network"}
	pinned := plan.ResourceRef{APIVersion: "example.org/v1", Kind: "XNetwork", Name: "staging-network"}
	plans := []*plan.ResourcePlan{{APIVersion: "v1", Kind: "ConfigMap", Name: "cm", Action: plan.ActionCreate, Composite: &xr}}
	composites := []CompositeResult{
		{Ref: xr, Status: CompositeChanged},
		{Ref: pinned, Status: CompositeDeferred, Reason: CompositeReasonManualPolicy, Pinned: true},
		// Pinned but simulated (--include-pinned) is not deferred.
		{Ref: pinned, Status: CompositeUnchanged, Pinned: true},
	}

	type want struct {
		summary  plan.Summary
		deferred int
		errored  bool
	}
	cases := map[string]struct {
		reason string
		errs   []Error
		want   want
	}{
		"CountsDeferred": {
			reason: "Deferred should count only deferred composites, and Summary the plans.",
			want:   want{summary: plan.Summary{Create: 1}, deferred: 1},
		},
		"ErrorsMarkErrored": {
			reason: "A run-level error should mark the result errored even when every plan succeeded.",
			errs:   []Error{{Ref: &xr, Message: "boom"}},
			want:   want{summary: plan.Summary{Create: 1}, deferred: 1, errored: true},
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			got := NewResult(plans, composites, tc.errs)
			if diff := cmp.Diff(tc.want, want{summary: got.Summary, deferred: got.Deferred(), errored: got.Errored}, cmp.AllowUnexported(want{})); diff != "" {
				t.Errorf("\n%s\nNewResult(...): -want, +got:\n%s", tc.reason, diff)
			}
			if got.FormatVersion != plan.ResultFormatVersion {
				t.Errorf("\n%s\nNewResult(...).FormatVersion: want %q, got %q", tc.reason, plan.ResultFormatVersion, got.FormatVersion)
			}
		})
	}
}

func TestRenderJSONHealth(t *testing.T) {
	xr := plan.ResourceRef{APIVersion: "example.org/v1", Kind: "XNetwork", Name: "prod"}
	nested := plan.ResourceRef{APIVersion: "example.org/v1", Kind: "XSubnet", Name: "a"}
	failing := &health.Health{State: health.Failing, Synced: &health.Condition{Status: "False", Reason: "ReconcileError", Message: "boom"}}
	comp := `{"apiVersion":"apiextensions.crossplane.io/v1","kind":"Composition","name":"net"}`
	failingJSON := `{"state":"failing","synced":{"status":"False","reason":"ReconcileError","message":"boom"}}`
	notReadyJSON := `{"state":"notReady","ready":{"status":"False","reason":"Creating"}}`

	type want struct {
		composites string
		plans      string
		summary    string
	}
	type args struct {
		in Result
	}
	cases := map[string]struct {
		reason string
		args   args
		want   want
	}{
		"NoLiveObjects": {
			reason: "Without live objects no health or unhealthy key is written, and every health count is zero.",
			args: args{in: NewResult(
				[]*plan.ResourcePlan{{APIVersion: "v1", Kind: "ConfigMap", Name: "cm", Action: plan.ActionCreate, Composite: &xr}},
				[]CompositeResult{{Ref: xr, Status: CompositeChanged}}, nil)},
			want: want{
				composites: `[{"ref":{"apiVersion":"example.org/v1","kind":"XNetwork","name":"prod"},"status":"changed"}]`,
				plans:      `[{"apiVersion":"v1","kind":"ConfigMap","name":"cm","action":"create","composite":{"apiVersion":"example.org/v1","kind":"XNetwork","name":"prod"}}]`,
				summary:    `{"create":1,"update":0,"destroy":0,"replace":0,"noop":0,"approximate":0,"errored":0,"health":{"unhealthyComposites":0,"failing":0,"notReady":0,"paused":0},"deferred":0}`,
			},
		},
		"Unhealthy": {
			reason: "Composite and plan health, and the unhealthy list with each entry's via, are written under their keys with the conditions they came from.",
			args: args{in: NewResult(
				[]*plan.ResourcePlan{{APIVersion: "v1", Kind: "ConfigMap", Name: "cm", Action: plan.ActionNoOp, Composite: &xr, Health: &health.Health{State: health.Paused}}},
				[]CompositeResult{{
					Ref: xr, Status: CompositeUnchanged, Health: failing,
					Unhealthy: []UnhealthyResource{
						{Ref: plan.ResourceRef{APIVersion: "v1", Kind: "Secret", Name: "s"}, Health: &health.Health{State: health.NotReady, Ready: &health.Condition{Status: "False"}}},
						{Ref: plan.ResourceRef{APIVersion: "v1", Kind: "Secret", Name: "t"}, Via: &nested, Health: &health.Health{State: health.Paused}},
					},
				}}, nil)},
			want: want{
				composites: `[{"ref":{"apiVersion":"example.org/v1","kind":"XNetwork","name":"prod"},"status":"unchanged",` +
					`"health":{"state":"failing","synced":{"status":"False","reason":"ReconcileError","message":"boom"}},` +
					`"unhealthy":[{"ref":{"apiVersion":"v1","kind":"Secret","name":"s"},"health":{"state":"notReady","ready":{"status":"False"}}},` +
					`{"ref":{"apiVersion":"v1","kind":"Secret","name":"t"},"via":{"apiVersion":"example.org/v1","kind":"XSubnet","name":"a"},"health":{"state":"paused"}}]}]`,
				plans:   `[{"apiVersion":"v1","kind":"ConfigMap","name":"cm","action":"no-op","composite":{"apiVersion":"example.org/v1","kind":"XNetwork","name":"prod"},"health":{"state":"paused"}}]`,
				summary: `{"create":0,"update":0,"destroy":0,"replace":0,"noop":1,"approximate":0,"errored":0,"health":{"unhealthyComposites":1,"failing":0,"notReady":1,"paused":2},"deferred":0}`,
			},
		},
		"NestedTwoLevels": {
			reason: "Through the assembler, each unhealthy resource is under the deepest XR with health, and summary.health counts each once.",
			args:   args{in: FromCompReport(nestedCompReport(2), nil, nil)},
			want: want{
				composites: `[` + `{"ref":{"apiVersion":"example.org/v1","kind":"XNetwork","name":"prod"},"status":"unchanged","composition":` + comp + `,"health":{"state":"healthy"},` +
					`"unhealthy":[{"ref":{"apiVersion":"v1","kind":"ConfigMap","name":"a-cm"},"health":` + failingJSON + `}]},` +
					`{"ref":{"apiVersion":"example.org/v1","kind":"XSubnet","name":"child"},"status":"unchanged","composition":` + comp + `,"composedBy":{"apiVersion":"example.org/v1","kind":"XNetwork","name":"prod"},"health":` + notReadyJSON + `,` +
					`"unhealthy":[{"ref":{"apiVersion":"v1","kind":"ConfigMap","name":"b-cm"},"health":` + notReadyJSON + `}]}` + `]`,
				plans:   `[{"apiVersion":"apiextensions.crossplane.io/v1","kind":"Composition","name":"net","action":"no-op"}]`,
				summary: `{"create":0,"update":0,"destroy":0,"replace":0,"noop":1,"approximate":0,"errored":0,"health":{"unhealthyComposites":1,"failing":1,"notReady":1,"paused":0},"deferred":0}`,
			},
		},
		"NestedThreeLevels": {
			reason: "Through the assembler, in a chain of three XRs with health each unhealthy resource is under the deepest XR, and summary.health counts each once.",
			args:   args{in: FromCompReport(nestedCompReport(3), nil, nil)},
			want: want{
				composites: `[` + `{"ref":{"apiVersion":"example.org/v1","kind":"XNetwork","name":"prod"},"status":"unchanged","composition":` + comp + `,"health":{"state":"healthy"},` +
					`"unhealthy":[{"ref":{"apiVersion":"v1","kind":"ConfigMap","name":"a-cm"},"health":` + failingJSON + `}]},` +
					`{"ref":{"apiVersion":"example.org/v1","kind":"XSubnet","name":"child"},"status":"unchanged","composition":` + comp + `,"composedBy":{"apiVersion":"example.org/v1","kind":"XNetwork","name":"prod"},"health":` + notReadyJSON + `,` +
					`"unhealthy":[{"ref":{"apiVersion":"v1","kind":"ConfigMap","name":"b-cm"},"health":` + notReadyJSON + `}]}` + `,` +
					`{"ref":{"apiVersion":"example.org/v1","kind":"XZone","name":"grand"},"status":"unchanged","composition":` + comp + `,"composedBy":{"apiVersion":"example.org/v1","kind":"XSubnet","name":"child"},"health":` + failingJSON + `,` +
					`"unhealthy":[{"ref":{"apiVersion":"v1","kind":"ConfigMap","name":"c-cm"},"health":{"state":"paused"}}]}]`,
				plans:   `[{"apiVersion":"apiextensions.crossplane.io/v1","kind":"Composition","name":"net","action":"no-op"}]`,
				summary: `{"create":0,"update":0,"destroy":0,"replace":0,"noop":1,"approximate":0,"errored":0,"health":{"unhealthyComposites":2,"failing":1,"notReady":1,"paused":1},"deferred":0}`,
			},
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			var buf bytes.Buffer
			r, _ := NewRenderer(plan.FormatJSON, false, 0)
			if err := r.Render(&buf, tc.args.in); err != nil {
				t.Fatalf("%s\nRender(json): unexpected error: %v", tc.reason, err)
			}
			var top map[string]json.RawMessage
			if err := json.Unmarshal(buf.Bytes(), &top); err != nil {
				t.Fatalf("%s\nRender(json): output is not valid JSON: %v", tc.reason, err)
			}
			compact := func(raw json.RawMessage) string {
				var b bytes.Buffer
				_ = json.Compact(&b, raw)
				return b.String()
			}
			got := want{composites: compact(top["composites"]), plans: compact(top["plans"]), summary: compact(top["summary"])}
			if diff := cmp.Diff(tc.want, got, cmp.AllowUnexported(want{})); diff != "" {
				t.Errorf("%s\nRender(json): -want, +got:\n%s", tc.reason, diff)
			}

			// What is written decodes back to what was rendered.
			var back Result
			if err := json.Unmarshal(buf.Bytes(), &back); err != nil {
				t.Fatalf("%s\nRender(json): cannot decode: %v", tc.reason, err)
			}
			if diff := cmp.Diff(tc.args.in, back, cmpopts.IgnoreUnexported(Result{})); diff != "" {
				t.Errorf("%s\nRender(json) round trip: -want, +got:\n%s", tc.reason, diff)
			}
			// The decoded result has no stored run, so it rebuilds the same health.
			if diff := cmp.Diff(tc.args.in.Health(), back.Health()); diff != "" {
				t.Errorf("%s\nRender(json) round trip Health(): -want, +got:\n%s", tc.reason, diff)
			}
			if diff := cmp.Diff(tc.args.in.HealthLine(), back.HealthLine()); diff != "" {
				t.Errorf("%s\nRender(json) round trip HealthLine(): -want, +got:\n%s", tc.reason, diff)
			}
			if diff := cmp.Diff(tc.args.in.Failing(), back.Failing()); diff != "" {
				t.Errorf("%s\nRender(json) round trip Failing(): -want, +got:\n%s", tc.reason, diff)
			}
		})
	}
}

func TestRenderPlanHealth(t *testing.T) {
	xr := plan.ResourceRef{APIVersion: "aws.platform.upbound.io/v1alpha1", Kind: "Network", Namespace: "crossplane-system", Name: "net"}
	other := plan.ResourceRef{APIVersion: "aws.platform.upbound.io/v1alpha1", Kind: "Network", Namespace: "crossplane-system", Name: "other"}
	nested := plan.ResourceRef{APIVersion: "aws.platform.upbound.io/v1alpha1", Kind: "XSubnet", Namespace: "crossplane-system", Name: "net-sn"}
	rt := plan.ResourceRef{APIVersion: "ec2.aws.m.upbound.io/v1beta1", Kind: "RouteTable", Namespace: "crossplane-system", Name: "net-rt"}
	sn := plan.ResourceRef{APIVersion: "ec2.aws.m.upbound.io/v1beta1", Kind: "Subnet", Namespace: "crossplane-system", Name: "net-sn-a"}
	failing := func(msg string) *health.Health {
		return &health.Health{State: health.Failing, Synced: &health.Condition{Status: "False", Reason: "ReconcileError", Message: msg}}
	}
	notReady := &health.Health{State: health.NotReady, Ready: &health.Condition{Status: "False", Reason: "Creating", Message: "14/15 unready"}}
	update := func(name string, h *health.Health) *plan.ResourcePlan {
		return &plan.ResourcePlan{
			APIVersion: "ec2.aws.m.upbound.io/v1beta1", Kind: "InternetGateway", Namespace: "crossplane-system", Name: name,
			Action: plan.ActionUpdate, Composite: &xr, Health: h,
			Changes: []plan.FieldChange{{Path: "spec.forProvider.region", Actual: &plan.Value{Value: "us-east-1"}, Planned: &plan.Value{Value: "us-west-2"}}},
		}
	}
	vpcMsg := "The vpc ID 'vpc-048777c3b8a8ee173' does not exist\nstatus code: 400"

	type args struct {
		r    Result
		full bool
	}
	cases := map[string]struct {
		reason string
		args   args
		want   string
	}{
		"BrokenXR": {
			reason: "An unhealthy XR's header, a failing plan, and the composed resources that are unhealthy without changes are marked, nested under their nested XR, and summarized.",
			args: args{r: NewResult(
				[]*plan.ResourcePlan{
					// The XR's own no-op plan is not printed; its header carries its health.
					{APIVersion: xr.APIVersion, Kind: xr.Kind, Namespace: xr.Namespace, Name: xr.Name, Action: plan.ActionNoOp, Composite: &xr, Health: notReady},
					update("net-igw", failing("cannot update: "+vpcMsg)),
				},
				[]CompositeResult{
					{Ref: xr, Status: CompositeChanged, Health: notReady, Unhealthy: []UnhealthyResource{
						{Ref: rt, Health: failing(vpcMsg)},
						{Ref: nested, Health: notReady},
						{Ref: sn, Via: &nested, Health: &health.Health{State: health.Paused}},
					}},
					{Ref: other, Status: CompositeUnchanged, Health: &health.Health{State: health.Healthy}},
				}, nil)},
			want: `XR: Network.aws.platform.upbound.io crossplane-system/net ⚠ not ready (Ready=False, Creating): 14/15 unready
  [~] InternetGateway.ec2.aws.m.upbound.io crossplane-system/net-igw (update)
      ⚠ failing (Synced=False, ReconcileError): cannot update: The vpc ID 'vpc-048777c3b8a8ee173' does not exist status code: 400
      spec:
        forProvider:
          ~ region: "us-east-1" -> "us-west-2"

  Unhealthy resources without changes:
    RouteTable.ec2.aws.m.upbound.io crossplane-system/net-rt ⚠ failing (Synced=False, ReconcileError): The vpc ID 'vpc-048777c3b8a8ee173' does not exist status code: 400
    XSubnet.aws.platform.upbound.io crossplane-system/net-sn ⚠ not ready (Ready=False, Creating): 14/15 unready
      Subnet.ec2.aws.m.upbound.io crossplane-system/net-sn-a ⚠ paused

XR: Network.aws.platform.upbound.io crossplane-system/other

Plan: 0 to add, 1 to change, 0 to destroy.
Health: 1 of 2 XRs unhealthy before apply; 2 resources failing (Synced=False), 1 not ready, 1 paused.
`,
		},
		"FullMessages": {
			reason: "With full messages, each message prints in full beneath its line, wrapped and indented.",
			args: args{full: true, r: NewResult(
				[]*plan.ResourcePlan{update("net-igw", failing(vpcMsg))},
				[]CompositeResult{{Ref: xr, Status: CompositeChanged, Health: failing("xr broken"), Unhealthy: []UnhealthyResource{{Ref: rt, Health: failing(vpcMsg)}}}},
				nil)},
			want: `XR: Network.aws.platform.upbound.io crossplane-system/net ⚠ failing (Synced=False, ReconcileError)
    xr broken
  [~] InternetGateway.ec2.aws.m.upbound.io crossplane-system/net-igw (update)
      ⚠ failing (Synced=False, ReconcileError)
          The vpc ID 'vpc-048777c3b8a8ee173' does not exist
          status code: 400
      spec:
        forProvider:
          ~ region: "us-east-1" -> "us-west-2"

  Unhealthy resources without changes:
    RouteTable.ec2.aws.m.upbound.io crossplane-system/net-rt ⚠ failing (Synced=False, ReconcileError)
        The vpc ID 'vpc-048777c3b8a8ee173' does not exist
        status code: 400

Plan: 0 to add, 1 to change, 0 to destroy.
Health: 1 of 1 XR unhealthy before apply; 2 resources failing (Synced=False).
`,
		},
		"NestedUnderPlannedXR": {
			reason: "A resource whose nested XR has a plan of its own is nested under a line naming that XR.",
			args: args{r: NewResult(
				[]*plan.ResourcePlan{{APIVersion: nested.APIVersion, Kind: nested.Kind, Namespace: nested.Namespace, Name: nested.Name, Action: plan.ActionUpdate, Composite: &xr}},
				[]CompositeResult{{Ref: xr, Status: CompositeChanged, Unhealthy: []UnhealthyResource{{Ref: sn, Via: &nested, Health: notReady}}}},
				nil)},
			want: `XR: Network.aws.platform.upbound.io crossplane-system/net
  [~] XSubnet.aws.platform.upbound.io crossplane-system/net-sn (update)

  Unhealthy resources without changes:
    XSubnet.aws.platform.upbound.io crossplane-system/net-sn
      Subnet.ec2.aws.m.upbound.io crossplane-system/net-sn-a ⚠ not ready (Ready=False, Creating): 14/15 unready

Plan: 0 to add, 1 to change, 0 to destroy.
Health: 1 resource not ready.
`,
		},
		"NestedEntryListsItsOwn": {
			reason: "A nested XR with an entry and health of its own is marked on its own header and lists what it composes; it counts as an XR, not a resource.",
			args: args{r: NewResult(nil,
				[]CompositeResult{
					{Ref: xr, Status: CompositeUnchanged, Health: &health.Health{State: health.Healthy}, Unhealthy: []UnhealthyResource{{Ref: rt, Health: failing("gone")}}},
					{Ref: nested, ComposedBy: &xr, Status: CompositeUnchanged, Health: notReady, Unhealthy: []UnhealthyResource{{Ref: sn, Health: notReady}}},
				}, nil)},
			want: `XR: Network.aws.platform.upbound.io crossplane-system/net
  Unhealthy resources without changes:
    RouteTable.ec2.aws.m.upbound.io crossplane-system/net-rt ⚠ failing (Synced=False, ReconcileError): gone

XR: XSubnet.aws.platform.upbound.io crossplane-system/net-sn ⚠ not ready (Ready=False, Creating): 14/15 unready
    ↳ composed by Network.aws.platform.upbound.io crossplane-system/net
  Unhealthy resources without changes:
    Subnet.ec2.aws.m.upbound.io crossplane-system/net-sn-a ⚠ not ready (Ready=False, Creating): 14/15 unready

Plan: 0 to add, 0 to change, 0 to destroy.
Health: 1 of 2 XRs unhealthy before apply; 1 resource failing (Synced=False), 1 not ready.
`,
		},
		"NestedEntryWithoutHealth": {
			reason: "A nested XR whose entry has no health is listed under its parent and counts as a resource, not an XR.",
			args: args{r: NewResult(nil,
				[]CompositeResult{
					{Ref: xr, Status: CompositeUnchanged, Health: notReady, Unhealthy: []UnhealthyResource{
						{Ref: nested, Health: failing("broken")},
						{Ref: sn, Via: &nested, Health: notReady},
					}},
					{Ref: nested, ComposedBy: &xr, Status: CompositeError},
				}, nil)},
			want: `XR: Network.aws.platform.upbound.io crossplane-system/net ⚠ not ready (Ready=False, Creating): 14/15 unready
  Unhealthy resources without changes:
    XSubnet.aws.platform.upbound.io crossplane-system/net-sn ⚠ failing (Synced=False, ReconcileError): broken
      Subnet.ec2.aws.m.upbound.io crossplane-system/net-sn-a ⚠ not ready (Ready=False, Creating): 14/15 unready

XR: XSubnet.aws.platform.upbound.io crossplane-system/net-sn
    ↳ composed by Network.aws.platform.upbound.io crossplane-system/net

Plan: 0 to add, 0 to change, 0 to destroy.
Health: 1 of 1 XR unhealthy before apply; 1 resource failing (Synced=False), 1 not ready.
`,
		},
		"NestedTwoLevels": {
			reason: "Through the assembler, a nested XR with health lists what it composes and its parent lists only its own.",
			args:   args{r: FromCompReport(nestedCompReport(2), nil, nil)},
			want: `[=] Composition.apiextensions.crossplane.io net (no-op)

XR: XNetwork.example.org prod
  Unhealthy resources without changes:
    ConfigMap. a-cm ⚠ failing (Synced=False, ReconcileError): boom

XR: XSubnet.example.org child ⚠ not ready (Ready=False, Creating)
    ↳ composed by XNetwork.example.org prod
  Unhealthy resources without changes:
    ConfigMap. b-cm ⚠ not ready (Ready=False, Creating)

Plan: 0 to add, 0 to change, 0 to destroy.
Health: 1 of 2 XRs unhealthy before apply; 1 resource failing (Synced=False), 1 not ready.

Note: Provider plan not run.
`,
		},
		"NestedThreeLevels": {
			reason: "Through the assembler, in a chain of three XRs with health each unhealthy resource is listed once, under the deepest XR.",
			args:   args{r: FromCompReport(nestedCompReport(3), nil, nil)},
			want: `[=] Composition.apiextensions.crossplane.io net (no-op)

XR: XNetwork.example.org prod
  Unhealthy resources without changes:
    ConfigMap. a-cm ⚠ failing (Synced=False, ReconcileError): boom

XR: XSubnet.example.org child ⚠ not ready (Ready=False, Creating)
    ↳ composed by XNetwork.example.org prod
  Unhealthy resources without changes:
    ConfigMap. b-cm ⚠ not ready (Ready=False, Creating)

XR: XZone.example.org grand ⚠ failing (Synced=False, ReconcileError): boom
    ↳ composed by XSubnet.example.org child
  Unhealthy resources without changes:
    ConfigMap. c-cm ⚠ paused

Plan: 0 to add, 0 to change, 0 to destroy.
Health: 2 of 3 XRs unhealthy before apply; 1 resource failing (Synced=False), 1 not ready, 1 paused.

Note: Provider plan not run.
`,
		},
		"UngroupedDelete": {
			reason: "A failing resource the plan deletes is marked like any other.",
			args: args{r: NewResult(
				[]*plan.ResourcePlan{{APIVersion: rt.APIVersion, Kind: rt.Kind, Namespace: rt.Namespace, Name: rt.Name, Action: plan.ActionDelete, Health: failing("gone")}},
				nil, nil)},
			want: `[-] RouteTable.ec2.aws.m.upbound.io crossplane-system/net-rt (delete)
    ⚠ failing (Synced=False, ReconcileError): gone

Plan: 0 to add, 0 to change, 1 to destroy.
Health: 1 resource failing (Synced=False).
`,
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			r, _ := NewRenderer(plan.FormatPlan, tc.args.full, 0)
			var buf bytes.Buffer
			if err := r.Render(&buf, tc.args.r); err != nil {
				t.Fatalf("\n%s\nRender(plan): unexpected error: %v", tc.reason, err)
			}
			if diff := cmp.Diff(tc.want, buf.String()); diff != "" {
				t.Errorf("\n%s\nRender(plan): -want, +got:\n%s", tc.reason, diff)
			}
			// Exit bit 4 is set exactly when the Health: line counts a failing item.
			if got, want := tc.args.r.Failing(), anyFailing(tc.args.r); got != want {
				t.Errorf("\n%s\nFailing(): want %t, got %t; HealthLine() is %q", tc.reason, want, got, tc.args.r.HealthLine())
			}
		})
	}
}

func TestResultFailing(t *testing.T) {
	xr := plan.ResourceRef{APIVersion: "example.org/v1", Kind: "XNetwork", Name: "prod"}
	failing := &health.Health{State: health.Failing}
	notReady := &health.Health{State: health.NotReady}

	type args struct {
		r Result
	}
	cases := map[string]struct {
		reason string
		args   args
		want   bool
	}{
		"Healthy": {
			reason: "A run with nothing failing sets no exit bit.",
			args:   args{r: NewResult([]*plan.ResourcePlan{{Kind: "ConfigMap", Name: "cm", Action: plan.ActionUpdate}}, []CompositeResult{{Ref: xr}}, nil)},
		},
		"NotReadyAndPaused": {
			reason: "Only failing counts: not ready and paused resources don't.",
			args: args{r: NewResult(
				[]*plan.ResourcePlan{{Kind: "ConfigMap", Name: "cm", Health: notReady}},
				[]CompositeResult{{Ref: xr, Health: notReady, Unhealthy: []UnhealthyResource{{Ref: xr, Health: &health.Health{State: health.Paused}}}}}, nil)},
		},
		"FailingComposite": {
			reason: "A failing composite counts.",
			args:   args{r: NewResult(nil, []CompositeResult{{Ref: xr, Health: failing}}, nil)},
			want:   true,
		},
		"FailingUnchanged": {
			reason: "A failing resource without changes counts.",
			args:   args{r: NewResult(nil, []CompositeResult{{Ref: xr, Unhealthy: []UnhealthyResource{{Ref: xr, Health: failing}}}}, nil)},
			want:   true,
		},
		"FailingDelete": {
			reason: "A failing resource the plan deletes counts.",
			args:   args{r: NewResult([]*plan.ResourcePlan{{Kind: "ConfigMap", Name: "cm", Action: plan.ActionDelete, Health: failing}}, nil, nil)},
			want:   true,
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			if got := tc.args.r.Failing(); got != tc.want {
				t.Errorf("\n%s\nFailing(): want %t, got %t", tc.reason, tc.want, got)
			}
		})
	}
}

// nestedCompReport returns a composition run whose one composition reaches
// the XR xrRef composing a nested XR XSubnet "child", which at depth 3
// composes XZone "grand". Each XR has an impact with health of its own, and
// each composes one unhealthy ConfigMap named for it. A parent's composed
// health holds every level below it, with Via naming the XR between.
func nestedCompReport(depth int) *dt.CompDiffOutput {
	failing := ht.NewHealth(health.Failing).WithSynced(corev1.ConditionFalse, "ReconcileError", "boom").Build()
	notReady := ht.NewHealth(health.NotReady).WithReady(corev1.ConditionFalse, "Creating", "").Build()
	paused := ht.NewHealth(health.Paused).Build()
	cm := func(name string) corev1.ObjectReference {
		return corev1.ObjectReference{APIVersion: "v1", Kind: "ConfigMap", Name: name}
	}
	child := corev1.ObjectReference{APIVersion: "example.org/v1", Kind: "XSubnet", Name: "child"}
	grand := corev1.ObjectReference{APIVersion: "example.org/v1", Kind: "XZone", Name: "grand"}

	top := []dt.ResourceHealth{{ObjectReference: cm("a-cm"), Health: failing}, {ObjectReference: child, Health: notReady}, {ObjectReference: cm("b-cm"), Via: &child, Health: notReady}}
	mid := []dt.ResourceHealth{{ObjectReference: cm("b-cm"), Health: notReady}}
	if depth == 3 {
		top = append(top, dt.ResourceHealth{ObjectReference: grand, Via: &child, Health: failing}, dt.ResourceHealth{ObjectReference: cm("c-cm"), Via: &grand, Health: paused})
		mid = append(mid, dt.ResourceHealth{ObjectReference: grand, Health: failing}, dt.ResourceHealth{ObjectReference: cm("c-cm"), Via: &grand, Health: paused})
	}
	impacts := []dt.XRImpact{
		{ObjectReference: xrRef, Status: dt.XRStatusUnchanged, Health: dt.CompositeHealth{XR: ht.NewHealth(health.Healthy).Build(), Composed: top}},
		{ObjectReference: child, ComposedBy: &xrRef, Status: dt.XRStatusUnchanged, Health: dt.CompositeHealth{XR: notReady, Composed: mid}},
	}
	if depth == 3 {
		impacts = append(impacts, dt.XRImpact{ObjectReference: grand, ComposedBy: &child, Status: dt.XRStatusUnchanged, Health: dt.CompositeHealth{XR: failing, Composed: []dt.ResourceHealth{{ObjectReference: cm("c-cm"), Health: paused}}}})
	}
	return &dt.CompDiffOutput{Compositions: []dt.CompositionDiff{{Name: "net", ImpactAnalysis: impacts}}}
}

func TestRenderPlanWrapWidth(t *testing.T) {
	xr := plan.ResourceRef{APIVersion: "example.org/v1", Kind: "XNetwork", Name: "net"}
	rt := plan.ResourceRef{APIVersion: "example.org/v1", Kind: "RouteTable", Name: "rt"}
	failing := &health.Health{State: health.Failing, Synced: &health.Condition{Status: "False", Reason: "ReconcileError", Message: strings.Repeat("word ", 40)}}
	update := &plan.ResourcePlan{
		APIVersion: "example.org/v1", Kind: "Bucket", Name: "b", Action: plan.ActionUpdate, Health: failing,
		Changes: []plan.FieldChange{{Path: "spec.region", Actual: &plan.Value{Value: "a"}, Planned: &plan.Value{Value: "b"}}},
	}
	grouped := *update
	grouped.Composite = &xr

	type args struct {
		r     Result
		width int
	}
	cases := map[string]struct {
		reason string
		args   args
		// want is the longest a message line may be; it is filled to within a word.
		want int
	}{
		"UngroupedWidth60": {
			reason: "An ungrouped plan fits each wrapped line, indent included, in 60 runes.",
			args:   args{width: 60, r: NewResult([]*plan.ResourcePlan{update}, nil, nil)},
			want:   60,
		},
		"GroupedWidth60": {
			reason: "A composite's header, its plans and its unhealthy resources, each indented differently, fit each wrapped line in 60 runes.",
			args: args{width: 60, r: NewResult([]*plan.ResourcePlan{&grouped}, []CompositeResult{
				{Ref: xr, Status: CompositeChanged, Health: failing, Unhealthy: []UnhealthyResource{{Ref: rt, Health: failing}}},
			}, nil)},
			want: 60,
		},
		"GroupedFloor": {
			reason: "A width too narrow for the deepest indent, ten runes under a composite's plan, still leaves the message 20 runes.",
			args: args{width: 10, r: NewResult([]*plan.ResourcePlan{&grouped}, []CompositeResult{
				{Ref: xr, Status: CompositeChanged, Health: failing},
			}, nil)},
			want: 10 + 20,
		},
		"GroupedDefault": {
			reason: "A zero width wraps every message at 100 runes whatever its indent.",
			args: args{r: NewResult([]*plan.ResourcePlan{&grouped}, []CompositeResult{
				{Ref: xr, Status: CompositeChanged, Health: failing},
			}, nil)},
			want: 10 + 100,
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			r, _ := NewRenderer(plan.FormatPlan, true, tc.args.width)
			var buf bytes.Buffer
			if err := r.Render(&buf, tc.args.r); err != nil {
				t.Fatalf("\n%s\nRender(plan): unexpected error: %v", tc.reason, err)
			}
			longest := 0
			for l := range strings.Lines(buf.String()) {
				if strings.HasPrefix(strings.TrimSpace(l), "word") {
					longest = max(longest, len(strings.TrimSuffix(l, "\n")))
				}
			}
			if longest > tc.want || longest <= tc.want-len("word ") {
				t.Errorf("\n%s\nlongest message line: want at most %d runes, within a word, got %d in:\n%s", tc.reason, tc.want, longest, buf.String())
			}
		})
	}
}
