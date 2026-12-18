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
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"
	"sigs.k8s.io/yaml"

	"github.com/crossplane/cli/v2/internal/health"
	ht "github.com/crossplane/cli/v2/internal/health/healthtest"
)

func testPlans() []*ResourcePlan {
	return []*ResourcePlan{
		{
			APIVersion: "ec2.aws.upbound.io/v1beta1", Kind: "VPC", Name: "my-vpc",
			Action: ActionCreate,
			Changes: []FieldChange{
				{Path: "spec.forProvider.cidrBlock", Planned: &Value{Value: "10.0.0.0/16"}},
				{Path: "spec.forProvider.region", Planned: &Value{Value: "us-west-1"}},
			},
		},
		{
			APIVersion: "rds.aws.upbound.io/v1beta1", Kind: "Instance", Name: "prod-db",
			Action: ActionReplace,
			Changes: []FieldChange{{
				Path:            "spec.forProvider.engineVersion",
				Actual:          &Value{Value: "14.7"},
				Planned:         &Value{Value: "15.4"},
				RequiresReplace: true,
			}},
			ReplacePaths: []string{"spec.forProvider.engineVersion"},
		},
		{
			APIVersion: "kms.aws.upbound.io/v1beta1", Kind: "Key", Name: "my-key",
			Action: ActionNoOp,
			// A change with no value on either side renders nothing, not even
			// its parent keys.
			Changes: []FieldChange{{Path: "spec.forProvider.tags.cost-center"}},
		},
		{
			APIVersion: "s3.aws.upbound.io/v1beta2", Kind: "Bucket", Name: "my-bucket",
			Action:      ActionUpdate,
			Approximate: true, FallbackReason: "no diff server for Bucket.s3.aws.upbound.io",
			Changes: []FieldChange{{
				Path:    "spec.forProvider.forceDestroy",
				Actual:  &Value{Value: false},
				Planned: &Value{Value: true},
			}},
		},
		{
			APIVersion: "ec2.aws.upbound.io/v1beta1", Kind: "Subnet", Name: "my-subnet",
			Error: "rpc error: code = Internal desc = boom",
		},
	}
}

func TestRenderPlan(t *testing.T) {
	want := `[+] VPC.ec2.aws.upbound.io my-vpc (create)
    spec:
      forProvider:
        + cidrBlock: "10.0.0.0/16"
        + region: "us-west-1"

[-/+] Instance.rds.aws.upbound.io prod-db (replace)
    spec:
      forProvider:
        ~ engineVersion: "14.7" -> "15.4"  # forces replacement

[=] Key.kms.aws.upbound.io my-key (no-op)

[?] Bucket.s3.aws.upbound.io my-bucket (update)
    (approximate: no diff server for Bucket.s3.aws.upbound.io)
    spec:
      forProvider:
        ~ forceDestroy: false -> true

[!] Subnet.ec2.aws.upbound.io my-subnet (error)
    cannot plan: rpc error: code = Internal desc = boom

Plan: 1 to add, 1 to change, 0 to destroy, 1 requires replacement.

Warning: 1 resource has fields that force replacement: engineVersion.
Crossplane providers never destroy and recreate to apply a change.
Applying this leaves the resource unsynced until it is replaced manually.

Warning: 1 result is approximate, computed client-side without a provider diff
server: no replacement detection, no computed values.

Warning: 1 resource could not be planned.
`

	var buf bytes.Buffer
	r, err := NewRenderer(FormatPlan, false, 0)
	if err != nil {
		t.Fatalf("NewRenderer(plan): unexpected error: %v", err)
	}
	if err := r.Render(&buf, testPlans()); err != nil {
		t.Fatalf("Render(plan): unexpected error: %v", err)
	}
	if diff := cmp.Diff(want, buf.String()); diff != "" {
		t.Errorf("Render(plan): -want, +got:\n%s", diff)
	}
}

func TestRenderPlanArrayChange(t *testing.T) {
	step := func(fn, name string) any {
		return map[string]any{"functionRef": map[string]any{"name": fn}, "step": name}
	}
	plans := []*ResourcePlan{{
		APIVersion: "apiextensions.crossplane.io/v1", Kind: "Composition", Name: "networks",
		Action: ActionUpdate,
		Changes: []FieldChange{
			{
				// An element inserted in the middle: only the insertion is
				// rendered, not both full copies of the pipeline.
				Path: "spec.pipeline",
				Actual: &Value{Value: []any{
					step("network-fn", "network"),
					step("auto-ready", "ready"),
				}},
				Planned: &Value{Value: []any{
					step("network-fn", "network"),
					step("network-fn", "network-again"),
					step("auto-ready", "ready"),
				}},
			},
			{
				// An element changed in place renders old -> new at its index.
				Path:    "spec.refs",
				Actual:  &Value{Value: []any{"a", "b", "c"}},
				Planned: &Value{Value: []any{"a", "x", "c"}},
			},
		},
	}}

	want := `[~] Composition.apiextensions.crossplane.io networks (update)
    spec:
      ~ pipeline (2 -> 3 items):
        + [1]: {"functionRef":{"name":"network-fn"},"step":"network-again"}
      ~ refs (3 -> 3 items):
        ~ [1]: "b" -> "x"

Plan: 0 to add, 1 to change, 0 to destroy.
`

	var buf bytes.Buffer
	r, err := NewRenderer(FormatPlan, false, 0)
	if err != nil {
		t.Fatalf("NewRenderer(plan): unexpected error: %v", err)
	}
	if err := r.Render(&buf, plans); err != nil {
		t.Fatalf("Render(plan): unexpected error: %v", err)
	}
	if diff := cmp.Diff(want, buf.String()); diff != "" {
		t.Errorf("Render(plan): -want, +got:\n%s", diff)
	}
}

func TestRenderPlanReplaceWithoutReportedCause(t *testing.T) {
	// A diff server can decide on a replacement without flagging any reported
	// change as the cause (the forcing change can be a collection size or an
	// unresolved Secret-backed parameter, which it does not report as fields).
	// The warning must say so instead of listing nothing. A forcing change
	// with no value on either side still renders, so the cause is never
	// silently dropped from the tree.
	plans := []*ResourcePlan{{
		APIVersion: "containerservice.azure.upbound.io/v1beta2", Kind: "KubernetesCluster", Name: "my-aks",
		Action: ActionReplace,
		Changes: []FieldChange{
			{Path: "spec.forProvider.windowsProfile.adminPassword", Actual: &Value{Sensitive: true}, Planned: &Value{Unresolved: true}},
			{Path: "spec.forProvider.defaultNodePool.kubeletConfig", RequiresReplace: true},
		},
		ReplacePaths: []string{"spec.forProvider.defaultNodePool.kubeletConfig"},
	}, {
		APIVersion: "containerservice.azure.upbound.io/v1beta2", Kind: "KubernetesCluster", Name: "other-aks",
		Action: ActionReplace,
		Changes: []FieldChange{
			{Path: "spec.forProvider.windowsProfile.adminPassword", Actual: &Value{Sensitive: true}, Planned: &Value{Unresolved: true}},
		},
	}}

	want := `[-/+] KubernetesCluster.containerservice.azure.upbound.io my-aks (replace)
    spec:
      forProvider:
        defaultNodePool:
          ! kubeletConfig: (value not reported)  # forces replacement
        windowsProfile:
          ~ adminPassword: (sensitive value) -> (unresolved reference)

[-/+] KubernetesCluster.containerservice.azure.upbound.io other-aks (replace)
    spec:
      forProvider:
        windowsProfile:
          ~ adminPassword: (sensitive value) -> (unresolved reference)

Plan: 0 to add, 0 to change, 0 to destroy, 2 require replacement.

Warning: 1 resource has fields that force replacement: kubeletConfig.
Warning: 1 resource requires replacement, but the provider did not report which field forces it.
Crossplane providers never destroy and recreate to apply a change.
Applying this leaves the resource unsynced until it is replaced manually.
`

	var buf bytes.Buffer
	r, _ := NewRenderer(FormatPlan, false, 0)
	if err := r.Render(&buf, plans); err != nil {
		t.Fatalf("Render(plan): unexpected error: %v", err)
	}
	if diff := cmp.Diff(want, buf.String()); diff != "" {
		t.Errorf("Render(plan): -want, +got:\n%s", diff)
	}

	// With no replace path reported anywhere, the warning says the provider
	// did not name the forcing field rather than listing an empty set.
	var buf2 bytes.Buffer
	if err := r.Render(&buf2, plans[1:]); err != nil {
		t.Fatalf("Render(plan): unexpected error: %v", err)
	}
	wantWarning := "Warning: 1 resource requires replacement, but the provider did not report which field forces it.\n"
	if !bytes.Contains(buf2.Bytes(), []byte(wantWarning)) {
		t.Errorf("Render(plan): want output to contain %q, got:\n%s", wantWarning, buf2.String())
	}
}

func TestNewRendererUnknownFormat(t *testing.T) {
	if _, err := NewRenderer("diff", false, 0); err == nil {
		t.Errorf("NewRenderer(diff): want an error for an unsupported format")
	}
}

func TestRenderJSON(t *testing.T) {
	var buf bytes.Buffer
	r, err := NewRenderer(FormatJSON, false, 0)
	if err != nil {
		t.Fatalf("NewRenderer(json): unexpected error: %v", err)
	}
	if err := r.Render(&buf, testPlans()); err != nil {
		t.Fatalf("Render(json): unexpected error: %v", err)
	}

	got := Result{}
	if err := json.Unmarshal(buf.Bytes(), &got); err != nil {
		t.Fatalf("Render(json): output is not valid JSON: %v", err)
	}

	want := Summary{Create: 1, Update: 1, Replace: 1, NoOp: 1, Approximate: 1, Errored: 1}
	if diff := cmp.Diff(want, got.Summary); diff != "" {
		t.Errorf("Render(json): -want summary, +got:\n%s", diff)
	}
	if len(got.Plans) != 5 {
		t.Errorf("Render(json): want 5 plans, got %d", len(got.Plans))
	}
	if got.FormatVersion != ResultFormatVersion {
		t.Errorf("Render(json): want formatVersion %q, got %q", ResultFormatVersion, got.FormatVersion)
	}
	if !got.Errored {
		t.Errorf("Render(json): want errored true with a failed plan in the set")
	}
}

func TestSummarize(t *testing.T) {
	got := Summarize(testPlans())
	want := Summary{Create: 1, Update: 1, Replace: 1, NoOp: 1, Approximate: 1, Errored: 1}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("Summarize(...): -want, +got:\n%s", diff)
	}
}

func TestRenderPlanEmptyReplacePath(t *testing.T) {
	plans := []*ResourcePlan{{APIVersion: "v1", Kind: "ConfigMap", Name: "cm", Action: ActionReplace, ReplacePaths: []string{"", "..", "spec.x"}}}
	var buf bytes.Buffer
	r, _ := NewRenderer(FormatPlan, false, 0)
	if err := r.Render(&buf, plans); err != nil {
		t.Fatalf("Render(plan): unexpected error: %v", err)
	}
}

func TestRenderJSONOmitsProjectFields(t *testing.T) {
	var buf bytes.Buffer
	r, _ := NewRenderer(FormatJSON, false, 0)
	if err := r.Render(&buf, testPlans()); err != nil {
		t.Fatalf("Render(json): unexpected error: %v", err)
	}
	for _, k := range []string{`"composites"`, `"compositions"`, `"errors"`, `"warnings"`, `"notes"`, `"deferred"`, `"composite"`, `"dryRun"`} {
		if bytes.Contains(buf.Bytes(), []byte(k)) {
			t.Errorf("Render(json): resource simulate output should omit %s", k)
		}
	}
}

func TestRenderPlanHealth(t *testing.T) {
	failing := func(msg string) *health.Health {
		return &health.Health{State: health.Failing, Synced: &health.Condition{Status: "False", Reason: "ReconcileError", Message: msg}}
	}
	longMsg := strings.Repeat("creating VPC: operation error EC2: CreateVpc, https response error StatusCode: 400, ", 3) + "api error"
	vpcMsg := "The vpc ID 'vpc-048777c3b8a8ee173' does not exist\nstatus code: 400"
	update := &ResourcePlan{
		APIVersion: "ec2.aws.upbound.io/v1beta1", Kind: "Subnet", Name: "my-subnet", Action: ActionUpdate,
		Changes: []FieldChange{{Path: "spec.forProvider.cidrBlock", Actual: &Value{Value: "10.0.1.0/24"}, Planned: &Value{Value: "10.0.2.0/24"}}},
		Health:  failing(vpcMsg),
	}
	noop := func(name string, h *health.Health) *ResourcePlan {
		return &ResourcePlan{APIVersion: "ec2.aws.upbound.io/v1beta1", Kind: "VPC", Name: name, Action: ActionNoOp, Health: h}
	}

	type args struct {
		plans []*ResourcePlan
		full  bool
	}
	cases := map[string]struct {
		reason string
		args   args
		want   string
	}{
		"Healthy": {
			reason: "Healthy resources and creates print no health line and no Health: line.",
			args: args{plans: []*ResourcePlan{
				noop("my-vpc", &health.Health{State: health.Healthy}),
				{APIVersion: "ec2.aws.upbound.io/v1beta1", Kind: "VPC", Name: "new-vpc", Action: ActionCreate},
			}},
			want: `[=] VPC.ec2.aws.upbound.io my-vpc (no-op)

[+] VPC.ec2.aws.upbound.io new-vpc (create)

Plan: 1 to add, 0 to change, 0 to destroy.
`,
		},
		"Unhealthy": {
			reason: "Each unhealthy resource, unchanged ones included, gets a ⚠ line with its message cut to one line, and the Health: line counts them.",
			args: args{plans: []*ResourcePlan{
				update,
				noop("my-vpc", &health.Health{State: health.NotReady, Ready: &health.Condition{Status: "False", Reason: "Creating"}}),
				noop("paused-vpc", &health.Health{State: health.Paused}),
			}},
			want: `[~] Subnet.ec2.aws.upbound.io my-subnet (update)
    ⚠ failing (Synced=False, ReconcileError): The vpc ID 'vpc-048777c3b8a8ee173' does not exist status code: 400
    spec:
      forProvider:
        ~ cidrBlock: "10.0.1.0/24" -> "10.0.2.0/24"

[=] VPC.ec2.aws.upbound.io my-vpc (no-op)
    ⚠ not ready (Ready=False, Creating)

[=] VPC.ec2.aws.upbound.io paused-vpc (no-op)
    ⚠ paused

Plan: 0 to add, 1 to change, 0 to destroy.
Health: 1 resource failing (Synced=False), 1 not ready, 1 paused.
`,
		},
		"FullMessages": {
			reason: "With full messages, the message prints in full beneath the ⚠ line, wrapped and indented.",
			args:   args{plans: []*ResourcePlan{update}, full: true},
			want: `[~] Subnet.ec2.aws.upbound.io my-subnet (update)
    ⚠ failing (Synced=False, ReconcileError)
        The vpc ID 'vpc-048777c3b8a8ee173' does not exist
        status code: 400
    spec:
      forProvider:
        ~ cidrBlock: "10.0.1.0/24" -> "10.0.2.0/24"

Plan: 0 to add, 1 to change, 0 to destroy.
Health: 1 resource failing (Synced=False).
`,
		},
		"EveryState": {
			reason: "Healthy, failing, not ready, paused and unknown resources: only the unhealthy ones get a ⚠ line; Unknown conditions are healthy and print nothing.",
			args: args{plans: []*ResourcePlan{
				noop("healthy-vpc", ht.NewHealth(health.Healthy).WithSynced("True", "ReconcileSuccess", "").WithReady("True", "Available", "").Build()),
				noop("failing-vpc", ht.NewHealth(health.Failing).WithSynced("False", "ReconcileError", "boom").Build()),
				noop("other-failing-vpc", ht.NewHealth(health.Failing).WithSynced("False", "ReconcileError", "bang").Build()),
				noop("notready-vpc", ht.NewHealth(health.NotReady).WithReady("False", "Creating", "").Build()),
				noop("paused-vpc", ht.NewHealth(health.Paused).WithSynced("False", "ReconcileError", "ignored").Build()),
				noop("unknown-vpc", ht.NewHealth(health.Healthy).WithSynced("Unknown", "", "").WithReady("Unknown", "", "").Build()),
			}},
			want: `[=] VPC.ec2.aws.upbound.io healthy-vpc (no-op)

[=] VPC.ec2.aws.upbound.io failing-vpc (no-op)
    ⚠ failing (Synced=False, ReconcileError): boom

[=] VPC.ec2.aws.upbound.io other-failing-vpc (no-op)
    ⚠ failing (Synced=False, ReconcileError): bang

[=] VPC.ec2.aws.upbound.io notready-vpc (no-op)
    ⚠ not ready (Ready=False, Creating)

[=] VPC.ec2.aws.upbound.io paused-vpc (no-op)
    ⚠ paused

[=] VPC.ec2.aws.upbound.io unknown-vpc (no-op)

Plan: 0 to add, 0 to change, 0 to destroy.
Health: 2 resources failing (Synced=False), 1 not ready, 1 paused.
`,
		},
		"OnlyNotReady": {
			reason: "With nothing failing, the plural noun goes on the first non-zero part.",
			args: args{plans: []*ResourcePlan{
				noop("a-vpc", ht.NewHealth(health.NotReady).WithReady("False", "Creating", "").Build()),
				noop("b-vpc", ht.NewHealth(health.NotReady).WithReady("False", "Creating", "").Build()),
			}},
			want: `[=] VPC.ec2.aws.upbound.io a-vpc (no-op)
    ⚠ not ready (Ready=False, Creating)

[=] VPC.ec2.aws.upbound.io b-vpc (no-op)
    ⚠ not ready (Ready=False, Creating)

Plan: 0 to add, 0 to change, 0 to destroy.
Health: 2 resources not ready.
`,
		},
		"FullMessagesLong": {
			reason: "With full messages, a message longer than the wrap width wraps at the wrap width beneath the ⚠ line, indented 8.",
			args:   args{plans: []*ResourcePlan{noop("long-vpc", ht.NewHealth(health.Failing).WithSynced("False", "ReconcileError", longMsg).Build())}, full: true},
			want: `[=] VPC.ec2.aws.upbound.io long-vpc (no-op)
    ⚠ failing (Synced=False, ReconcileError)
        creating VPC: operation error EC2: CreateVpc, https response error StatusCode: 400, creating VPC:
        operation error EC2: CreateVpc, https response error StatusCode: 400, creating VPC: operation error
        EC2: CreateVpc, https response error StatusCode: 400, api error

Plan: 0 to add, 0 to change, 0 to destroy.
Health: 1 resource failing (Synced=False).
`,
		},
		"LongCut": {
			reason: "Without full messages, a long message is cut to one line with an ellipsis.",
			args:   args{plans: []*ResourcePlan{noop("long-vpc", ht.NewHealth(health.Failing).WithSynced("False", "ReconcileError", longMsg).Build())}},
			want: `[=] VPC.ec2.aws.upbound.io long-vpc (no-op)
    ⚠ failing (Synced=False, ReconcileError): creating VPC: operation error EC2: CreateVpc, https response error StatusCode: 400, creating VPC: operation error EC2: …

Plan: 0 to add, 0 to change, 0 to destroy.
Health: 1 resource failing (Synced=False).
`,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			r, _ := NewRenderer(FormatPlan, tc.args.full, 0)
			var buf bytes.Buffer
			if err := r.Render(&buf, tc.args.plans); err != nil {
				t.Fatalf("\n%s\nRender(plan): unexpected error: %v", tc.reason, err)
			}
			if diff := cmp.Diff(tc.want, buf.String()); diff != "" {
				t.Errorf("\n%s\nRender(plan): -want, +got:\n%s", tc.reason, diff)
			}
			if run := HealthRun(tc.args.plans); run.Failing != (run.Counts.Failing > 0) {
				t.Errorf("\n%s\nHealthRun(...).Failing = %t, but the Health: line counts failing = %t", tc.reason, run.Failing, run.Counts.Failing > 0)
			}
		})
	}
}

func TestRenderJSONHealth(t *testing.T) {
	failing := &health.Health{State: health.Failing, Synced: &health.Condition{Status: "False", Reason: "ReconcileError", Message: "boom"}}

	type want struct {
		plans   string
		summary string
	}
	type args struct {
		plans []*ResourcePlan
	}
	cases := map[string]struct {
		reason string
		args   args
		want   want
	}{
		"NoLiveObject": {
			reason: "A create writes no health, and every health count is zero.",
			args:   args{plans: []*ResourcePlan{{APIVersion: "v1", Kind: "ConfigMap", Name: "cm", Action: ActionCreate}}},
			want: want{
				plans:   `[{"apiVersion":"v1","kind":"ConfigMap","name":"cm","action":"create"}]`,
				summary: `{"create":1,"update":0,"destroy":0,"replace":0,"noop":0,"approximate":0,"errored":0,"health":{"unhealthyComposites":0,"failing":0,"notReady":0,"paused":0}}`,
			},
		},
		"Unhealthy": {
			reason: "Each plan's health is written with the conditions it came from, and summary.health counts each resource once.",
			args: args{plans: []*ResourcePlan{
				{APIVersion: "v1", Kind: "ConfigMap", Name: "cm", Action: ActionNoOp, Health: failing},
				{APIVersion: "v1", Kind: "ConfigMap", Name: "pm", Action: ActionNoOp, Health: &health.Health{State: health.Paused}},
			}},
			want: want{
				plans: `[{"apiVersion":"v1","kind":"ConfigMap","name":"cm","action":"no-op","health":{"state":"failing","synced":{"status":"False","reason":"ReconcileError","message":"boom"}}},` +
					`{"apiVersion":"v1","kind":"ConfigMap","name":"pm","action":"no-op","health":{"state":"paused"}}]`,
				summary: `{"create":0,"update":0,"destroy":0,"replace":0,"noop":2,"approximate":0,"errored":0,"health":{"unhealthyComposites":0,"failing":1,"notReady":0,"paused":1}}`,
			},
		},
		"OneLiveObjectTwoSpellings": {
			reason: "Manifests that leave the namespace to the default and ones that name it reach one live object, which counts once, while each plan keeps the namespace its manifest wrote.",
			args: args{plans: []*ResourcePlan{
				{APIVersion: "v1", Kind: "ConfigMap", Name: "cm", Action: ActionNoOp, Health: failing, LiveNamespace: "default"},
				{APIVersion: "v1", Kind: "ConfigMap", Name: "cm", Namespace: "default", Action: ActionNoOp, Health: failing, LiveNamespace: "default"},
				{APIVersion: "v1", Kind: "Namespace", Name: "ns", Action: ActionNoOp, Health: &health.Health{State: health.Paused}},
			}},
			want: want{
				plans: `[{"apiVersion":"v1","kind":"ConfigMap","name":"cm","action":"no-op","health":{"state":"failing","synced":{"status":"False","reason":"ReconcileError","message":"boom"}}},` +
					`{"apiVersion":"v1","kind":"ConfigMap","name":"cm","namespace":"default","action":"no-op","health":{"state":"failing","synced":{"status":"False","reason":"ReconcileError","message":"boom"}}},` +
					`{"apiVersion":"v1","kind":"Namespace","name":"ns","action":"no-op","health":{"state":"paused"}}]`,
				summary: `{"create":0,"update":0,"destroy":0,"replace":0,"noop":3,"approximate":0,"errored":0,"health":{"unhealthyComposites":0,"failing":1,"notReady":0,"paused":1}}`,
			},
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			r, _ := NewRenderer(FormatJSON, false, 0)
			var buf bytes.Buffer
			if err := r.Render(&buf, tc.args.plans); err != nil {
				t.Fatalf("\n%s\nRender(json): unexpected error: %v", tc.reason, err)
			}
			var top map[string]json.RawMessage
			if err := json.Unmarshal(buf.Bytes(), &top); err != nil {
				t.Fatalf("\n%s\nRender(json): output is not valid JSON: %v", tc.reason, err)
			}
			compact := func(raw json.RawMessage) string {
				var b bytes.Buffer
				_ = json.Compact(&b, raw)
				return b.String()
			}
			got := want{plans: compact(top["plans"]), summary: compact(top["summary"])}
			if diff := cmp.Diff(tc.want, got, cmp.AllowUnexported(want{})); diff != "" {
				t.Errorf("\n%s\nRender(json): -want, +got:\n%s", tc.reason, diff)
			}

			// What is written decodes back to what was rendered, except
			// LiveNamespace, which is never written.
			var back Result
			if err := json.Unmarshal(buf.Bytes(), &back); err != nil {
				t.Fatalf("\n%s\nRender(json): cannot decode: %v", tc.reason, err)
			}
			if diff := cmp.Diff(NewResult(tc.args.plans), back, cmpopts.IgnoreFields(ResourcePlan{}, "LiveNamespace")); diff != "" {
				t.Errorf("\n%s\nRender(json) round trip: -want, +got:\n%s", tc.reason, diff)
			}
		})
	}
}

func TestRenderYAMLHealth(t *testing.T) {
	type args struct {
		plans []*ResourcePlan
	}
	cases := map[string]struct {
		reason string
		args   args
		want   map[string]any
	}{
		"Unhealthy": {
			reason: "summary.health counts each unhealthy resource in YAML output as it does in JSON.",
			args: args{plans: []*ResourcePlan{
				{APIVersion: "v1", Kind: "ConfigMap", Name: "cm", Action: ActionNoOp, Health: &health.Health{State: health.Failing}},
				{APIVersion: "v1", Kind: "ConfigMap", Name: "pm", Action: ActionNoOp, Health: &health.Health{State: health.Paused}},
			}},
			want: map[string]any{"unhealthyComposites": float64(0), "failing": float64(1), "notReady": float64(0), "paused": float64(1)},
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			r, _ := NewRenderer(FormatYAML, false, 0)
			var buf bytes.Buffer
			if err := r.Render(&buf, tc.args.plans); err != nil {
				t.Fatalf("\n%s\nRender(yaml): unexpected error: %v", tc.reason, err)
			}
			var got struct {
				Summary struct {
					Health map[string]any `json:"health"`
				} `json:"summary"`
			}
			if err := yaml.Unmarshal(buf.Bytes(), &got); err != nil {
				t.Fatalf("\n%s\nRender(yaml): output is not valid YAML: %v", tc.reason, err)
			}
			if diff := cmp.Diff(tc.want, got.Summary.Health); diff != "" {
				t.Errorf("\n%s\nRender(yaml) summary.health: -want, +got:\n%s", tc.reason, diff)
			}
		})
	}
}

func TestHealthRunFailing(t *testing.T) {
	type args struct {
		plans []*ResourcePlan
	}
	cases := map[string]struct {
		reason string
		args   args
		want   bool
	}{
		"NoHealth": {
			reason: "Plans without health are not failing.",
			args:   args{plans: []*ResourcePlan{{Action: ActionCreate}}},
			want:   false,
		},
		"NotReadyAndPaused": {
			reason: "Not ready and paused resources don't set the failing bit.",
			args:   args{plans: []*ResourcePlan{{Health: &health.Health{State: health.NotReady}}, {Health: &health.Health{State: health.Paused}}}},
			want:   false,
		},
		"Healthy": {
			reason: "A healthy resource is not failing.",
			args:   args{plans: []*ResourcePlan{{Health: ht.NewHealth(health.Healthy).Build()}}},
			want:   false,
		},
		"Unknown": {
			reason: "A resource whose conditions are Unknown is healthy, so not failing.",
			args:   args{plans: []*ResourcePlan{{Health: ht.NewHealth(health.Healthy).WithSynced("Unknown", "", "").Build()}}},
			want:   false,
		},
		"NotReady": {
			reason: "A not ready resource is not failing.",
			args:   args{plans: []*ResourcePlan{{Health: ht.NewHealth(health.NotReady).WithReady("False", "Creating", "").Build()}}},
			want:   false,
		},
		"Paused": {
			reason: "A paused resource is not failing, even with Synced=False.",
			args:   args{plans: []*ResourcePlan{{Health: ht.NewHealth(health.Paused).WithSynced("False", "ReconcileError", "boom").Build()}}},
			want:   false,
		},
		"Failing": {
			reason: "A failing resource is failing.",
			args:   args{plans: []*ResourcePlan{{Action: ActionNoOp, Health: ht.NewHealth(health.Failing).WithSynced("False", "ReconcileError", "boom").Build()}}},
			want:   true,
		},
		"FailingAmongHealthy": {
			reason: "One failing resource among healthy ones makes the plans failing.",
			args: args{plans: []*ResourcePlan{
				{Kind: "VPC", Name: "a", Health: ht.NewHealth(health.Healthy).Build()},
				{Kind: "VPC", Name: "b", Health: ht.NewHealth(health.Failing).Build()},
			}},
			want: true,
		},
		"FailingDelete": {
			reason: "A failing resource sets the bit, even one the plan deletes.",
			args:   args{plans: []*ResourcePlan{{Action: ActionDelete, Health: &health.Health{State: health.Failing}}}},
			want:   true,
		},
		"FailingAmongUnnamed": {
			reason: "Plans with no kind and no name each get their own key, so one failing among healthy ones is counted and failing.",
			args: args{plans: []*ResourcePlan{
				{Health: ht.NewHealth(health.Healthy).Build()},
				{Health: ht.NewHealth(health.Failing).Build()},
			}},
			want: true,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			if diff := cmp.Diff(tc.want, HealthRun(tc.args.plans).Failing); diff != "" {
				t.Errorf("\n%s\nHealthRun(...).Failing: -want, +got:\n%s", tc.reason, diff)
			}
			if line := HealthRun(tc.args.plans).Counts.Failing > 0; line != tc.want {
				t.Errorf("\n%s\nthe Health: line counts failing = %t, want %t", tc.reason, line, tc.want)
			}
		})
	}
}

func TestRenderPlanWrapWidth(t *testing.T) {
	msg := strings.Repeat("word ", 40)
	p := &ResourcePlan{
		APIVersion: "v1", Kind: "ConfigMap", Name: "cm", Action: ActionNoOp,
		Health: &health.Health{State: health.Failing, Synced: &health.Condition{Status: "False", Reason: "ReconcileError", Message: msg}},
	}

	type args struct {
		width int
	}
	cases := map[string]struct {
		reason string
		args   args
		// want is the longest a message line may be; it is filled to within a word.
		want int
	}{
		"Width60": {
			reason: "Each wrapped line, with its eight-space indent, fits a width of 60.",
			args:   args{width: 60},
			want:   60,
		},
		"Floor": {
			reason: "A width too narrow for the indent still leaves the message 20 runes.",
			args:   args{width: 10},
			want:   8 + 20,
		},
		"Default": {
			reason: "A zero width wraps the message at 100 runes whatever its indent.",
			args:   args{width: 0},
			want:   8 + 100,
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			r, err := NewRenderer(FormatPlan, true, tc.args.width)
			if err != nil {
				t.Fatalf("\n%s\nNewRenderer(...): unexpected error: %v", tc.reason, err)
			}
			var buf bytes.Buffer
			if err := r.Render(&buf, []*ResourcePlan{p}); err != nil {
				t.Fatalf("\n%s\nRender(...): unexpected error: %v", tc.reason, err)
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
