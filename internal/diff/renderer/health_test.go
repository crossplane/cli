package renderer

import (
	"bytes"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/google/go-cmp/cmp"
	corev1 "k8s.io/api/core/v1"
	un "k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	dt "github.com/crossplane/cli/v2/internal/diff/result"
	tu "github.com/crossplane/cli/v2/internal/diff/testutils"
	"github.com/crossplane/cli/v2/internal/health"
)

// liveWith returns d with a live object carrying a Synced=False condition.
func liveWith(d *dt.ResourceDiff, msg string) *dt.ResourceDiff {
	d.Current.Raw = &un.Unstructured{Object: map[string]any{
		"apiVersion": d.Gvk.GroupVersion().String(), "kind": d.Gvk.Kind,
		"metadata": map[string]any{"name": d.ResourceName},
		"status": map[string]any{"conditions": []any{map[string]any{
			"type": "Synced", "status": "False", "reason": "ReconcileError", "message": msg,
			"lastTransitionTime": "2026-01-01T00:00:00Z",
		}}},
	}}

	return d
}

// equalDiffFor returns modifiedDiffFor's diff marked unchanged.
func equalDiffFor(kind, name string) *dt.ResourceDiff {
	d := modifiedDiffFor(kind, name)
	d.DiffType = dt.DiffTypeEqual

	return d
}

// groupsHealth returns the run's health for groups, each a composite, which
// show their diffs themselves, as simulate builds it. An identity-less group
// is an empty composite.
func groupsHealth(groups []dt.XRDiffGroup) *health.Run {
	composites := make([]health.Composite, len(groups))

	var shown []health.Item

	for i, g := range groups {
		if !hasIdentity(g) {
			continue
		}

		composites[i] = health.Composite{Key: refKey(g.XR), Health: g.Health.XR}
		for _, r := range g.Health.Composed {
			composites[i].Composed = append(composites[i].Composed, health.Item{ID: refKey(r.ObjectReference), Health: r.Health})
		}

		for _, d := range g.Diffs {
			shown = append(shown, health.Item{ID: diffKey(d), Health: health.Of(d.Current.Raw)})
		}
	}

	run := health.Build(composites, shown)

	return &run
}

// compHealth returns the run's health for comps: every impact of each
// composition in order, each a composite, which shows its diffs itself.
func compHealth(comps []dt.CompositionDiff) *health.Run {
	var (
		composites []health.Composite
		shown      []health.Item
	)

	for _, comp := range comps {
		for _, impact := range comp.ImpactAnalysis {
			c := health.Composite{Key: refKey(impact.ObjectReference), Health: impact.Health.XR}
			for _, r := range impact.Health.Composed {
				c.Composed = append(c.Composed, health.Item{ID: refKey(r.ObjectReference), Health: r.Health})
			}

			composites = append(composites, c)

			for _, d := range impact.Diffs {
				shown = append(shown, health.Item{ID: diffKey(d), Health: health.Of(d.Current.Raw)})
			}
		}
	}

	run := health.Build(composites, shown)

	return &run
}

func TestRenderDiffsHealth(t *testing.T) {
	failing := &health.Health{State: health.Failing, Synced: &health.Condition{Status: "False", Reason: "ReconcileError", Message: "vpc does not exist"}}
	notReady := &health.Health{State: health.NotReady, Ready: &health.Condition{Status: "False", Reason: "Creating"}}
	ref := func(kind, name string) corev1.ObjectReference {
		return corev1.ObjectReference{APIVersion: "example.org/v1", Kind: kind, Name: name}
	}
	group := func(name string, xr *health.Health, composed []dt.ResourceHealth, diffs ...*dt.ResourceDiff) dt.XRDiffGroup {
		g := xrGroup("XNetwork", name, map[string]*dt.ResourceDiff{})
		for _, d := range diffs {
			g.Diffs[d.GetDiffKey()] = d
		}

		g.Health = dt.CompositeHealth{XR: xr, Composed: composed}

		return g
	}

	type args struct {
		groups []dt.XRDiffGroup
		full   bool
	}
	cases := map[string]struct {
		reason string
		args   args
		want   string
	}{
		"SingleXR": {
			reason: "A single XR prints its health before its diffs, marks a failing resource, lists the unhealthy resources without changes after them, nested by via, and the Health: line after the summary.",
			args: args{groups: []dt.XRDiffGroup{group("net", notReady, []dt.ResourceHealth{
				{ObjectReference: ref("Bucket", "b"), Health: failing},
				{ObjectReference: ref("RouteTable", "rt"), Health: failing},
				{ObjectReference: ref("Subnet", "sn"), Via: new(ref("XSubnet", "x")), Health: notReady},
				{ObjectReference: ref("Healthy", "h"), Health: &health.Health{State: health.Healthy}},
			}, liveWith(modifiedDiffFor("Bucket", "b"), "vpc does not exist"))}},
			want: `XR: XNetwork/net ⚠ not ready (Ready=False, Creating)

~~~ Bucket/b ⚠ failing (Synced=False, ReconcileError): vpc does not exist
- spec:
-   field: old
+ spec:
+   field: new

---

Unhealthy resources without changes:
  RouteTable/rt ⚠ failing (Synced=False, ReconcileError): vpc does not exist
  Subnet/sn (via XSubnet/x) ⚠ not ready (Ready=False, Creating)

Summary: 1 modified

Health: 1 of 1 XR unhealthy before apply; 2 resources failing (Synced=False), 1 not ready.
`,
		},
		"SingleXRNoChanges": {
			reason: "A single XR without changes still prints its unhealthy resources and the Health: line.",
			args: args{groups: []dt.XRDiffGroup{group("net", nil, []dt.ResourceHealth{
				{ObjectReference: ref("RouteTable", "rt"), Health: notReady},
			})}},
			want: `Unhealthy resources without changes:
  RouteTable/rt ⚠ not ready (Ready=False, Creating)

Health: 1 resource not ready.
`,
		},
		"Grouped": {
			reason: "Each XR section carries its health under its header and its unhealthy resources, changed or not, and the Health: line follows the footer. XNetwork/c has no health, so the Health: line counts only XNetwork/a, as plan output does.",
			args: args{groups: []dt.XRDiffGroup{
				group("a", failing, nil, modifiedDiffFor("Bucket", "b")),
				group("c", nil, []dt.ResourceHealth{{ObjectReference: ref("RouteTable", "rt"), Health: notReady}}),
			}},
			want: `=== XNetwork/a ===

⚠ failing (Synced=False, ReconcileError): vpc does not exist

~~~ Bucket/b
- spec:
-   field: old
+ spec:
+   field: new

---

Summary: 1 modified

=== XNetwork/c ===

No changes.

Unhealthy resources without changes:
  RouteTable/rt ⚠ not ready (Ready=False, Creating)

================================================================================
Total: 1 modified across 2 XRs (1 unchanged)
Health: 1 of 1 XR unhealthy before apply; 1 resource not ready.
`,
		},
		"GroupedNestedListsItsOwn": {
			reason: "A nested XR given as an input with health of its own lists what it composes; its parent lists neither, so each resource is listed once, as in plan output.",
			args: args{groups: []dt.XRDiffGroup{
				group("a", nil, []dt.ResourceHealth{
					{ObjectReference: ref("XNetwork", "b"), Health: notReady},
					{ObjectReference: ref("RouteTable", "rt"), Via: new(ref("XNetwork", "b")), Health: failing},
				}),
				group("b", notReady, []dt.ResourceHealth{{ObjectReference: ref("RouteTable", "rt"), Health: failing}}),
			}},
			want: `=== XNetwork/a ===

No changes.

=== XNetwork/b ===

⚠ not ready (Ready=False, Creating)

No changes.

Unhealthy resources without changes:
  RouteTable/rt ⚠ failing (Synced=False, ReconcileError): vpc does not exist

================================================================================
Total: no changes across 2 XRs (2 unchanged)
Health: 1 of 1 XR unhealthy before apply; 1 resource failing (Synced=False).
`,
		},
		"FullMessages": {
			reason: "With full messages, a message prints in full beneath its line.",
			args:   args{full: true, groups: []dt.XRDiffGroup{group("net", nil, nil, liveWith(modifiedDiffFor("Bucket", "b"), "line one\nline two"))}},
			want: `~~~ Bucket/b ⚠ failing (Synced=False, ReconcileError)
    line one
    line two
- spec:
-   field: old
+ spec:
+   field: new

---

Summary: 1 modified

Health: 1 resource failing (Synced=False).
`,
		},
		"XRMessageOnce": {
			reason: "An unhealthy XR's message prints once, on its XR: line, with full messages too, and its own diff entry carries only its tier; a composed resource keeps its whole marker.",
			args: args{full: true, groups: []dt.XRDiffGroup{group("net", failing, nil,
				liveWith(modifiedDiffFor("XNetwork", "net"), "vpc does not exist"),
				liveWith(modifiedDiffFor("Bucket", "b"), "boom"))}},
			want: `XR: XNetwork/net ⚠ failing (Synced=False, ReconcileError)
    vpc does not exist

~~~ Bucket/b ⚠ failing (Synced=False, ReconcileError)
    boom
- spec:
-   field: old
+ spec:
+   field: new

---
~~~ XNetwork/net ⚠ failing
- spec:
-   field: old
+ spec:
+   field: new

---

Summary: 2 modified

Health: 1 of 1 XR unhealthy before apply; 1 resource failing (Synced=False).
`,
		},
		"FlatNested": {
			reason: "A single XR's composed health holds the nested XR and what it composes, flattened with Via set; the nested XR is listed and its resource nests under it. With no diffs, the XR: line is followed by two blank lines (its own and the trailer separator).",
			args: args{groups: []dt.XRDiffGroup{group("a", notReady, []dt.ResourceHealth{
				{ObjectReference: ref("XNetwork", "b"), Health: notReady},
				{ObjectReference: ref("RouteTable", "rt"), Via: new(ref("XNetwork", "b")), Health: failing},
			})}},
			want: `XR: XNetwork/a ⚠ not ready (Ready=False, Creating)


Unhealthy resources without changes:
  XNetwork/b ⚠ not ready (Ready=False, Creating)
    RouteTable/rt ⚠ failing (Synced=False, ReconcileError): vpc does not exist

Health: 1 of 1 XR unhealthy before apply; 1 resource failing (Synced=False), 1 not ready.
`,
		},
		"FlatNestedThreeLevels": {
			reason: "A single XR over a 3-level chain A > B > C lists every level, each resource nested under the XR that composes it.",
			args: args{groups: []dt.XRDiffGroup{group("a", notReady, []dt.ResourceHealth{
				{ObjectReference: ref("XNetwork", "b"), Health: notReady},
				{ObjectReference: ref("XNetwork", "c"), Via: new(ref("XNetwork", "b")), Health: notReady},
				{ObjectReference: ref("RouteTable", "rt"), Via: new(ref("XNetwork", "b")), Health: failing},
				{ObjectReference: ref("Subnet", "sn"), Via: new(ref("XNetwork", "c")), Health: failing},
			})}},
			want: `XR: XNetwork/a ⚠ not ready (Ready=False, Creating)


Unhealthy resources without changes:
  XNetwork/b ⚠ not ready (Ready=False, Creating)
    XNetwork/c ⚠ not ready (Ready=False, Creating)
      Subnet/sn ⚠ failing (Synced=False, ReconcileError): vpc does not exist
    RouteTable/rt ⚠ failing (Synced=False, ReconcileError): vpc does not exist

Health: 1 of 1 XR unhealthy before apply; 2 resources failing (Synced=False), 2 not ready.
`,
		},
		"GroupedNested": {
			reason: "A parent with health of its own and a nested input XR with health: the parent lists only its own resource, the nested XR lists what it composes.",
			args: args{groups: []dt.XRDiffGroup{
				group("a", notReady, []dt.ResourceHealth{
					{ObjectReference: ref("Bucket", "bk"), Health: failing},
					{ObjectReference: ref("XNetwork", "b"), Health: notReady},
					{ObjectReference: ref("RouteTable", "rt"), Via: new(ref("XNetwork", "b")), Health: failing},
				}),
				group("b", notReady, []dt.ResourceHealth{{ObjectReference: ref("RouteTable", "rt"), Health: failing}}),
			}},
			want: `=== XNetwork/a ===

⚠ not ready (Ready=False, Creating)

No changes.

Unhealthy resources without changes:
  Bucket/bk ⚠ failing (Synced=False, ReconcileError): vpc does not exist

=== XNetwork/b ===

⚠ not ready (Ready=False, Creating)

No changes.

Unhealthy resources without changes:
  RouteTable/rt ⚠ failing (Synced=False, ReconcileError): vpc does not exist

================================================================================
Total: no changes across 2 XRs (2 unchanged)
Health: 2 of 2 XRs unhealthy before apply; 2 resources failing (Synced=False).
`,
		},
		"GroupedNestedThreeLevels": {
			reason: "A 3-level chain A > B > C, all inputs with health: each resource is listed once, under the deepest XR that composes it.",
			args: args{groups: []dt.XRDiffGroup{
				group("a", notReady, []dt.ResourceHealth{
					{ObjectReference: ref("XNetwork", "b"), Health: notReady},
					{ObjectReference: ref("XNetwork", "c"), Via: new(ref("XNetwork", "b")), Health: notReady},
					{ObjectReference: ref("RouteTable", "rt"), Via: new(ref("XNetwork", "b")), Health: failing},
					{ObjectReference: ref("Subnet", "sn"), Via: new(ref("XNetwork", "c")), Health: failing},
				}),
				group("b", notReady, []dt.ResourceHealth{
					{ObjectReference: ref("XNetwork", "c"), Health: notReady},
					{ObjectReference: ref("RouteTable", "rt"), Health: failing},
					{ObjectReference: ref("Subnet", "sn"), Via: new(ref("XNetwork", "c")), Health: failing},
				}),
				group("c", notReady, []dt.ResourceHealth{{ObjectReference: ref("Subnet", "sn"), Health: failing}}),
			}},
			want: `=== XNetwork/a ===

⚠ not ready (Ready=False, Creating)

No changes.

=== XNetwork/b ===

⚠ not ready (Ready=False, Creating)

No changes.

Unhealthy resources without changes:
  RouteTable/rt ⚠ failing (Synced=False, ReconcileError): vpc does not exist

=== XNetwork/c ===

⚠ not ready (Ready=False, Creating)

No changes.

Unhealthy resources without changes:
  Subnet/sn ⚠ failing (Synced=False, ReconcileError): vpc does not exist

================================================================================
Total: no changes across 3 XRs (3 unchanged)
Health: 3 of 3 XRs unhealthy before apply; 2 resources failing (Synced=False).
`,
		},
		"GroupedNestedWithoutHealth": {
			reason: "A nested input XR without health is not owned elsewhere, so its parent lists it and what it composes; the nested XR lists RouteTable/rt too, so it prints twice, but counts once.",
			args: args{groups: []dt.XRDiffGroup{
				group("a", notReady, []dt.ResourceHealth{
					{ObjectReference: ref("XNetwork", "b"), Health: failing},
					{ObjectReference: ref("RouteTable", "rt"), Via: new(ref("XNetwork", "b")), Health: failing},
				}),
				group("b", nil, []dt.ResourceHealth{{ObjectReference: ref("RouteTable", "rt"), Health: failing}}),
			}},
			want: `=== XNetwork/a ===

⚠ not ready (Ready=False, Creating)

No changes.

Unhealthy resources without changes:
  XNetwork/b ⚠ failing (Synced=False, ReconcileError): vpc does not exist
    RouteTable/rt ⚠ failing (Synced=False, ReconcileError): vpc does not exist

=== XNetwork/b ===

No changes.

Unhealthy resources without changes:
  RouteTable/rt ⚠ failing (Synced=False, ReconcileError): vpc does not exist

================================================================================
Total: no changes across 2 XRs (2 unchanged)
Health: 1 of 1 XR unhealthy before apply; 2 resources failing (Synced=False).
`,
		},
		"EqualDiffCounted": {
			reason: "An unchanged diff with health prints nothing of its own but counts in the Health: line.",
			args:   args{groups: []dt.XRDiffGroup{group("net", nil, nil, liveWith(equalDiffFor("Bucket", "b"), "vpc does not exist"))}},
			want: `Health: 1 resource failing (Synced=False).
`,
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			var buf bytes.Buffer

			opts := DefaultDiffOptions()
			opts.UseColors = false
			opts.FullMessages = tc.args.full
			opts.Stdout = &buf
			opts.Stderr = &bytes.Buffer{}
			opts.Health = groupsHealth(tc.args.groups)

			if err := NewDiffRenderer(tu.TestLogger(t, false), opts).RenderDiffs(tc.args.groups, nil, nil); err != nil {
				t.Fatalf("\n%s\nRenderDiffs(...): unexpected error: %v", tc.reason, err)
			}

			if diff := cmp.Diff(tc.want, buf.String()); diff != "" {
				t.Errorf("\n%s\nRenderDiffs(...): -want, +got:\n%s", tc.reason, diff)
			}
		})
	}
}

func TestRenderCompDiffHealth(t *testing.T) {
	failing := &health.Health{State: health.Failing, Synced: &health.Condition{Status: "False", Reason: "ReconcileError", Message: "boom"}}
	notReady := &health.Health{State: health.NotReady, Ready: &health.Condition{Status: "False", Reason: "Creating"}}
	healthy := &health.Health{State: health.Healthy}
	rt := corev1.ObjectReference{APIVersion: "example.org/v1", Kind: "RouteTable", Name: "rt"}
	p := corev1.ObjectReference{APIVersion: "example.org/v1", Kind: "XBucket", Name: "p"}
	c := corev1.ObjectReference{APIVersion: "example.org/v1", Kind: "XBucket", Name: "c"}
	sn := corev1.ObjectReference{APIVersion: "example.org/v1", Kind: "Subnet", Name: "sn"}

	q := corev1.ObjectReference{APIVersion: "example.org/v1", Kind: "XBucket", Name: "q"}
	long := strings.Repeat("abcdefghi ", 15)
	// Expected output is built from long so no literal repeated words sit in the source.
	cut := long[:119] + "…"
	wrap1 := strings.TrimSpace(long[:100])
	wrap2 := strings.TrimSpace(long[100:])
	failingLong := &health.Health{State: health.Failing, Synced: &health.Condition{Status: "False", Reason: "ReconcileError", Message: long}}

	type args struct {
		impacts []dt.XRImpact
		// other, when set, is a second composition's impacts, rendered after the first.
		other []dt.XRImpact
		// affected, when set, replaces the first composition's default summary of 2 unchanged.
		affected *dt.AffectedResourcesSummary
		full     bool
	}
	cases := map[string]struct {
		reason string
		args   args
		want   string
	}{
		"Unhealthy": {
			reason: "An unhealthy XR's affected line carries its health, each XR's unhealthy resources without changes follow the impact analysis under its name, and the Health: line ends the run, counting only XBucket/a since XBucket/b has no health.",
			args: args{impacts: []dt.XRImpact{
				{
					APIVersion: "example.org/v1", Kind: "XBucket", Namespace: "ns", Name: "a",
					Status: dt.XRStatusUnchanged,
					Health: dt.CompositeHealth{XR: failing, Composed: []dt.ResourceHealth{{ObjectReference: rt, Health: notReady}}},
				},
				{
					APIVersion: "example.org/v1", Kind: "XBucket", Name: "b",
					Status: dt.XRStatusUnchanged,
				},
			}},
			want: `=== Composition Changes ===

No changes detected in composition xbuckets.example.org

=== Affected Composite Resources ===

  ✓ XBucket/a (namespace: ns) ⚠ failing (Synced=False, ReconcileError): boom
  ✓ XBucket/b (cluster-scoped)

Summary: 2 resources unchanged

=== Impact Analysis ===

All composite resources are up-to-date. No downstream resource changes detected.

XR: XBucket/ns/a
  Unhealthy resources without changes:
    RouteTable/rt ⚠ not ready (Ready=False, Creating)

Health: 1 of 1 XR unhealthy before apply; 1 resource not ready.
`,
		},
		"NestedListsItsOwn": {
			reason: "A nested XR listed with health of its own lists what it composes; its parent lists neither, so each resource is listed once, as in plan output.",
			args: args{impacts: []dt.XRImpact{
				{
					ObjectReference: p,
					Status:          dt.XRStatusUnchanged,
					Health:          dt.CompositeHealth{XR: healthy, Composed: []dt.ResourceHealth{{ObjectReference: c, Health: notReady}, {ObjectReference: sn, Via: &c, Health: failing}}},
				},
				{
					ObjectReference: c,
					Status:          dt.XRStatusUnchanged,
					ComposedBy:      &p,
					Health:          dt.CompositeHealth{XR: notReady, Composed: []dt.ResourceHealth{{ObjectReference: sn, Health: failing}}},
				},
			}},
			want: `=== Composition Changes ===

No changes detected in composition xbuckets.example.org

=== Affected Composite Resources ===

  ✓ XBucket/p (cluster-scoped)
  ✓ XBucket/c (cluster-scoped) ⚠ not ready (Ready=False, Creating)

Summary: 2 resources unchanged

=== Impact Analysis ===

All composite resources are up-to-date. No downstream resource changes detected.

XR: XBucket/c
  Unhealthy resources without changes:
    Subnet/sn ⚠ failing (Synced=False, ReconcileError): boom

Health: 1 of 2 XRs unhealthy before apply; 1 resource failing (Synced=False).
`,
		},
		"NestedEntryWithoutHealth": {
			reason: "A nested XR whose own entry errored has no health, so it counts as a resource where its parent composes it, and the Health: line shows the failure the run exits 4 for, as plan output does.",
			args: args{impacts: []dt.XRImpact{
				{
					ObjectReference: p,
					Status:          dt.XRStatusUnchanged,
					Health:          dt.CompositeHealth{XR: healthy, Composed: []dt.ResourceHealth{{ObjectReference: c, Health: failing}}},
				},
				{
					ObjectReference: c,
					Status:          dt.XRStatusError,
					ComposedBy:      &p,
				},
			}},
			want: `=== Composition Changes ===

No changes detected in composition xbuckets.example.org

=== Affected Composite Resources ===

  ✓ XBucket/p (cluster-scoped)
  ✗ XBucket/c (cluster-scoped)

Summary: 2 resources unchanged

=== Impact Analysis ===

All composite resources are up-to-date. No downstream resource changes detected.

XR: XBucket/p
  Unhealthy resources without changes:
    XBucket/c ⚠ failing (Synced=False, ReconcileError): boom

Health: 1 resource failing (Synced=False).
`,
		},
		"NestedTwoLevels": {
			reason: "A healthy parent's flattened composed list holds the nested XR and what it composes, with Via set; the nested XR, listed with health of its own, lists its resource and the parent lists nothing.",
			args: args{impacts: []dt.XRImpact{
				{ObjectReference: p, Status: dt.XRStatusUnchanged, Health: dt.CompositeHealth{XR: healthy, Composed: []dt.ResourceHealth{
					{ObjectReference: c, Health: notReady},
					{ObjectReference: rt, Via: &c, Health: failing},
				}}},
				{ObjectReference: c, Status: dt.XRStatusUnchanged, ComposedBy: &p, Health: dt.CompositeHealth{XR: notReady, Composed: []dt.ResourceHealth{
					{ObjectReference: rt, Health: failing},
				}}},
			}},
			want: `=== Composition Changes ===

No changes detected in composition xbuckets.example.org

=== Affected Composite Resources ===

  ✓ XBucket/p (cluster-scoped)
  ✓ XBucket/c (cluster-scoped) ⚠ not ready (Ready=False, Creating)

Summary: 2 resources unchanged

=== Impact Analysis ===

All composite resources are up-to-date. No downstream resource changes detected.

XR: XBucket/c
  Unhealthy resources without changes:
    RouteTable/rt ⚠ failing (Synced=False, ReconcileError): boom

Health: 1 of 2 XRs unhealthy before apply; 1 resource failing (Synced=False).
`,
		},
		"NestedThreeLevels": {
			reason: "Over a 3-level chain p > c > q, each resource is listed once, under the most deeply nested XR that composes it.",
			args: args{impacts: []dt.XRImpact{
				{ObjectReference: p, Status: dt.XRStatusUnchanged, Health: dt.CompositeHealth{XR: healthy, Composed: []dt.ResourceHealth{
					{ObjectReference: c, Health: notReady},
					{ObjectReference: q, Via: &c, Health: notReady},
					{ObjectReference: rt, Via: &c, Health: failing},
					{ObjectReference: sn, Via: &q, Health: failing},
				}}},
				{ObjectReference: c, Status: dt.XRStatusUnchanged, ComposedBy: &p, Health: dt.CompositeHealth{XR: notReady, Composed: []dt.ResourceHealth{
					{ObjectReference: q, Health: notReady},
					{ObjectReference: rt, Health: failing},
					{ObjectReference: sn, Via: &q, Health: failing},
				}}},
				{ObjectReference: q, Status: dt.XRStatusUnchanged, ComposedBy: &c, Health: dt.CompositeHealth{XR: notReady, Composed: []dt.ResourceHealth{
					{ObjectReference: sn, Health: failing},
				}}},
			}},
			want: `=== Composition Changes ===

No changes detected in composition xbuckets.example.org

=== Affected Composite Resources ===

  ✓ XBucket/p (cluster-scoped)
  ✓ XBucket/c (cluster-scoped) ⚠ not ready (Ready=False, Creating)
  ✓ XBucket/q (cluster-scoped) ⚠ not ready (Ready=False, Creating)

Summary: 2 resources unchanged

=== Impact Analysis ===

All composite resources are up-to-date. No downstream resource changes detected.

XR: XBucket/c
  Unhealthy resources without changes:
    RouteTable/rt ⚠ failing (Synced=False, ReconcileError): boom

XR: XBucket/q
  Unhealthy resources without changes:
    Subnet/sn ⚠ failing (Synced=False, ReconcileError): boom

Health: 2 of 3 XRs unhealthy before apply; 2 resources failing (Synced=False).
`,
		},
		"TruncatedMessage": {
			reason: "Without --full-messages, a long message is cut to 119 runes plus an ellipsis on the affected line and in the block.",
			args: args{impacts: []dt.XRImpact{
				{ObjectReference: p, Status: dt.XRStatusUnchanged, Health: dt.CompositeHealth{XR: failingLong, Composed: []dt.ResourceHealth{{ObjectReference: rt, Health: failingLong}}}},
			}},
			want: `=== Composition Changes ===

No changes detected in composition xbuckets.example.org

=== Affected Composite Resources ===

  ✓ XBucket/p (cluster-scoped) ⚠ failing (Synced=False, ReconcileError): ` + cut + `

Summary: 2 resources unchanged

=== Impact Analysis ===

All composite resources are up-to-date. No downstream resource changes detected.

XR: XBucket/p
  Unhealthy resources without changes:
    RouteTable/rt ⚠ failing (Synced=False, ReconcileError): ` + cut + `

Health: 1 of 1 XR unhealthy before apply; 1 resource failing (Synced=False).
`,
		},
		"FullMessages": {
			reason: "With --full-messages, a long message prints in full beneath its line, wrapped at 100 runes, on the affected line and in the block.",
			args: args{full: true, impacts: []dt.XRImpact{
				{ObjectReference: p, Status: dt.XRStatusUnchanged, Health: dt.CompositeHealth{XR: failingLong, Composed: []dt.ResourceHealth{{ObjectReference: rt, Health: failingLong}}}},
			}},
			want: `=== Composition Changes ===

No changes detected in composition xbuckets.example.org

=== Affected Composite Resources ===

  ✓ XBucket/p (cluster-scoped) ⚠ failing (Synced=False, ReconcileError)
        ` + wrap1 + `
        ` + wrap2 + `

Summary: 2 resources unchanged

=== Impact Analysis ===

All composite resources are up-to-date. No downstream resource changes detected.

XR: XBucket/p
  Unhealthy resources without changes:
    RouteTable/rt ⚠ failing (Synced=False, ReconcileError)
        ` + wrap1 + `
        ` + wrap2 + `

Health: 1 of 1 XR unhealthy before apply; 1 resource failing (Synced=False).
`,
		},
		"SharedAcrossCompositions": {
			reason: "A nested XR listed under a second composition still owns its resources: the parent under the first composition skips it, and the Health: line counts it once.",
			args: args{
				impacts: []dt.XRImpact{
					{ObjectReference: p, Status: dt.XRStatusUnchanged, Health: dt.CompositeHealth{XR: healthy, Composed: []dt.ResourceHealth{
						{ObjectReference: c, Health: notReady},
						{ObjectReference: rt, Via: &c, Health: failing},
					}}},
				},
				other: []dt.XRImpact{
					{ObjectReference: c, Status: dt.XRStatusUnchanged, ComposedBy: &p, Health: dt.CompositeHealth{XR: notReady, Composed: []dt.ResourceHealth{
						{ObjectReference: rt, Health: failing},
					}}},
				},
			},
			want: `=== Composition Changes ===

No changes detected in composition xbuckets.example.org

=== Affected Composite Resources ===

  ✓ XBucket/p (cluster-scoped)

Summary: 2 resources unchanged

=== Impact Analysis ===

All composite resources are up-to-date. No downstream resource changes detected.


================================================================================

=== Composition Changes ===

No changes detected in composition xnetworks.example.org

=== Affected Composite Resources ===

  ✓ XBucket/c (cluster-scoped) ⚠ not ready (Ready=False, Creating)

Summary: 1 resource unchanged

=== Impact Analysis ===

All composite resources are up-to-date. No downstream resource changes detected.

XR: XBucket/c
  Unhealthy resources without changes:
    RouteTable/rt ⚠ failing (Synced=False, ReconcileError): boom

Health: 1 of 2 XRs unhealthy before apply; 1 resource failing (Synced=False).
`,
		},
		"ChangedXRMessageRepeats": {
			reason: "A changed unhealthy XR's message prints on its affected line and again in its own diff header. Kept for now by decision; a follow-up will print it once.",
			args: args{affected: &dt.AffectedResourcesSummary{Total: 1, WithChanges: 1}, impacts: []dt.XRImpact{
				{
					ObjectReference: p, Status: dt.XRStatusChanged,
					Health: dt.CompositeHealth{XR: failing},
					Diffs:  map[string]*dt.ResourceDiff{"p": liveWith(modifiedDiffFor("XBucket", "p"), "boom")},
				},
			}},
			want: `=== Composition Changes ===

No changes detected in composition xbuckets.example.org

=== Affected Composite Resources ===

  ⚠ XBucket/p (cluster-scoped) ⚠ failing (Synced=False, ReconcileError): boom

Summary: 1 resource with changes

=== Impact Analysis ===

~~~ XBucket/p ⚠ failing (Synced=False, ReconcileError): boom
- spec:
-   field: old
+ spec:
+   field: new

---

Summary: 1 modified

Health: 1 of 1 XR unhealthy before apply.
`,
		},
		"FilteredImpact": {
			reason: "A filtered impact has no health and no diffs; it adds nothing to the blocks or the Health: line.",
			args: args{impacts: []dt.XRImpact{
				{ObjectReference: p, Status: dt.XRStatusUnchanged, Health: dt.CompositeHealth{XR: failing, Composed: []dt.ResourceHealth{{ObjectReference: rt, Health: notReady}}}},
				{ObjectReference: c, Status: dt.XRStatusFiltered},
			}},
			want: `=== Composition Changes ===

No changes detected in composition xbuckets.example.org

=== Affected Composite Resources ===

  ✓ XBucket/p (cluster-scoped) ⚠ failing (Synced=False, ReconcileError): boom

Summary: 2 resources unchanged

=== Impact Analysis ===

All composite resources are up-to-date. No downstream resource changes detected.

XR: XBucket/p
  Unhealthy resources without changes:
    RouteTable/rt ⚠ not ready (Ready=False, Creating)

Health: 1 of 1 XR unhealthy before apply; 1 resource not ready.
`,
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			var stdout bytes.Buffer

			opts := DefaultDiffOptions()
			opts.Stdout = &stdout
			opts.Stderr = &bytes.Buffer{}
			opts.UseColors = false
			opts.FullMessages = tc.args.full

			comp := dt.CompositionDiff{
				Name:              "xbuckets.example.org",
				AffectedResources: dt.AffectedResourcesSummary{Total: 2, Unchanged: 2},
				ImpactAnalysis:    tc.args.impacts,
			}
			if tc.args.affected != nil {
				comp.AffectedResources = *tc.args.affected
			}

			comps := []dt.CompositionDiff{comp}
			if tc.args.other != nil {
				comps = append(comps, dt.CompositionDiff{
					Name:              "xnetworks.example.org",
					AffectedResources: dt.AffectedResourcesSummary{Total: 1, Unchanged: 1},
					ImpactAnalysis:    tc.args.other,
				})
			}

			inner := NewDiffRenderer(tu.TestLogger(t, false), opts)
			opts.Health = compHealth(comps)
			r := NewDefaultCompDiffRenderer(tu.TestLogger(t, false), inner, opts)

			if err := r.RenderCompDiff(&dt.CompDiffOutput{Compositions: comps}); err != nil {
				t.Fatalf("\n%s\nRenderCompDiff(...): unexpected error: %v", tc.reason, err)
			}

			if diff := cmp.Diff(tc.want, stdout.String()); diff != "" {
				t.Errorf("\n%s\nRenderCompDiff(...): -want, +got:\n%s", tc.reason, diff)
			}
		})
	}
}

func TestRenderHealthMismatch(t *testing.T) {
	g := xrGroup("XNetwork", "net", map[string]*dt.ResourceDiff{})
	impact := dt.XRImpact{APIVersion: "example.org/v1", Kind: "XNetwork", Name: "net", Status: dt.XRStatusUnchanged}

	type args struct {
		groups []dt.XRDiffGroup
		comps  []dt.CompositionDiff
		owned  [][]int
	}
	cases := map[string]struct {
		reason string
		args   args
		want   string
	}{
		"XRDiffFlat": {
			reason: "A run's health for another number of groups is an error, not a panic.",
			args:   args{groups: []dt.XRDiffGroup{g}},
			want:   "run's health has 2 composites, but the report has 1",
		},
		"XRDiffGrouped": {
			reason: "A run's health for another number of groups is an error in the grouped layout too.",
			args:   args{groups: []dt.XRDiffGroup{g, xrGroup("XNetwork", "qa", map[string]*dt.ResourceDiff{}), xrGroup("XNetwork", "dev", map[string]*dt.ResourceDiff{})}},
			want:   "run's health has 2 composites, but the report has 3",
		},
		"CompDiff": {
			reason: "A run's health for another number of impacts is an error, not a panic.",
			args:   args{comps: []dt.CompositionDiff{{Name: "net", ImpactAnalysis: []dt.XRImpact{impact}}, {Name: "other", ImpactAnalysis: []dt.XRImpact{impact, impact}}}},
			want:   "run's health has 2 composites, but the report has 3",
		},
		"XRDiffFlatIndexOutOfRange": {
			reason: "A run's health listing a composed resource the group does not have is an error, not a panic.",
			args:   args{groups: []dt.XRDiffGroup{g}, owned: [][]int{{0}}},
			want:   "run's health lists composed resource 0 of composite 0, but the report has 0",
		},
		"XRDiffGroupedIndexOutOfRange": {
			reason: "A negative composed resource index is an error in the grouped layout too.",
			args:   args{groups: []dt.XRDiffGroup{g, xrGroup("XNetwork", "qa", map[string]*dt.ResourceDiff{})}, owned: [][]int{nil, {-1}}},
			want:   "run's health lists composed resource -1 of composite 1, but the report has 0",
		},
		"CompDiffIndexOutOfRange": {
			reason: "A run's health listing a composed resource the impact does not have is an error, not a panic.",
			args:   args{comps: []dt.CompositionDiff{{Name: "net", ImpactAnalysis: []dt.XRImpact{impact}}, {Name: "other", ImpactAnalysis: []dt.XRImpact{impact}}}, owned: [][]int{nil, {1}}},
			want:   "run's health lists composed resource 1 of composite 1, but the report has 0",
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			opts := DefaultDiffOptions()
			opts.UseColors = false
			opts.Stdout, opts.Stderr = &bytes.Buffer{}, &bytes.Buffer{}
			opts.Health = &health.Run{Owned: make([][]int, 2)}
			if tc.args.owned != nil {
				opts.Health.Owned = tc.args.owned
			}

			var err error
			if tc.args.comps != nil {
				err = NewDefaultCompDiffRenderer(tu.TestLogger(t, false), NewDiffRenderer(tu.TestLogger(t, false), opts), opts).RenderCompDiff(&dt.CompDiffOutput{Compositions: tc.args.comps})
			} else {
				err = NewDiffRenderer(tu.TestLogger(t, false), opts).RenderDiffs(tc.args.groups, nil, nil)
			}

			got := ""
			if err != nil {
				got = err.Error()
			}

			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("\n%s\nRender...(...): -want, +got:\n%s", tc.reason, diff)
			}
		})
	}
}

// longestMessageLine returns the rune count of the longest line of s, indent
// included, holding a wrapped message made of "word" repeated.
func longestMessageLine(s string) int {
	longest := 0

	for l := range strings.Lines(s) {
		l = strings.TrimSuffix(l, "\n")
		if strings.HasPrefix(strings.TrimSpace(l), "word") {
			longest = max(longest, utf8.RuneCountInString(l))
		}
	}

	return longest
}

func TestRenderHealthWrapWidth(t *testing.T) {
	msg := strings.Repeat("word ", 40)
	failing := &health.Health{State: health.Failing, Synced: &health.Condition{Status: "False", Reason: "ReconcileError", Message: msg}}
	rt := corev1.ObjectReference{APIVersion: "example.org/v1", Kind: "RouteTable", Name: "rt"}
	group := func(name string) dt.XRDiffGroup {
		g := xrGroup("XNetwork", name, map[string]*dt.ResourceDiff{})
		d := liveWith(modifiedDiffFor("Bucket", name+"-b"), msg)
		g.Diffs[d.GetDiffKey()] = d
		g.Health = dt.CompositeHealth{XR: failing, Composed: []dt.ResourceHealth{{ObjectReference: rt, Health: failing}}}

		return g
	}
	// Each path prints messages under indents of 4 (an XR or diff line) and 6
	// (a block item) runes, or, in composition diffs, 4 and 8.
	render := map[string]func(opts DiffOptions) error{
		"Flat": func(opts DiffOptions) error {
			groups := []dt.XRDiffGroup{group("a")}
			opts.Health = groupsHealth(groups)

			return NewDiffRenderer(tu.TestLogger(t, false), opts).RenderDiffs(groups, nil, nil)
		},
		"Grouped": func(opts DiffOptions) error {
			groups := []dt.XRDiffGroup{group("a"), group("c")}
			opts.Health = groupsHealth(groups)

			return NewDiffRenderer(tu.TestLogger(t, false), opts).RenderDiffs(groups, nil, nil)
		},
		"Composition": func(opts DiffOptions) error {
			comps := []dt.CompositionDiff{{
				Name:              "xbuckets.example.org",
				AffectedResources: dt.AffectedResourcesSummary{Total: 1, Unchanged: 1},
				ImpactAnalysis: []dt.XRImpact{{
					APIVersion: "example.org/v1", Kind: "XBucket", Name: "a", Status: dt.XRStatusUnchanged,
					Health: dt.CompositeHealth{XR: failing, Composed: []dt.ResourceHealth{{ObjectReference: rt, Health: failing}}},
				}},
			}}
			opts.Health = compHealth(comps)
			r := NewDefaultCompDiffRenderer(tu.TestLogger(t, false), NewDiffRenderer(tu.TestLogger(t, false), opts), opts)

			return r.RenderCompDiff(&dt.CompDiffOutput{Compositions: comps})
		},
	}

	type args struct {
		path  string
		width int
	}
	cases := map[string]struct {
		reason string
		args   args
		// want is the longest a message line may be; each path fills it to
		// within a word.
		want int
	}{
		"FlatWidth60": {
			reason: "Flat xr diff output fits each wrapped line, indent included, in 60 runes.",
			args:   args{path: "Flat", width: 60},
			want:   60,
		},
		"FlatFloor": {
			reason: "A width too narrow for the indent still leaves the message 20 runes.",
			args:   args{path: "Flat", width: 10},
			want:   6 + 20,
		},
		"FlatDefault": {
			reason: "A zero width wraps the message at 100 runes whatever its indent.",
			args:   args{path: "Flat", width: 0},
			want:   6 + 100,
		},
		"GroupedWidth60": {
			reason: "Grouped xr diff output fits each wrapped line, indent included, in 60 runes.",
			args:   args{path: "Grouped", width: 60},
			want:   60,
		},
		"CompositionWidth60": {
			reason: "Composition diff output fits each wrapped line, indent included, in 60 runes.",
			args:   args{path: "Composition", width: 60},
			want:   60,
		},
		"CompositionDefault": {
			reason: "A zero width wraps the message at 100 runes whatever its indent.",
			args:   args{path: "Composition", width: 0},
			want:   8 + 100,
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			var stdout bytes.Buffer

			opts := DefaultDiffOptions()
			opts.UseColors = false
			opts.FullMessages = true
			opts.WrapWidth = tc.args.width
			opts.Stdout = &stdout
			opts.Stderr = &bytes.Buffer{}

			if err := render[tc.args.path](opts); err != nil {
				t.Fatalf("\n%s\nrender: unexpected error: %v", tc.reason, err)
			}

			if got := longestMessageLine(stdout.String()); got > tc.want || got <= tc.want-len("word ") {
				t.Errorf("\n%s\nlongest message line: want at most %d runes, within a word, got %d in:\n%s", tc.reason, tc.want, got, stdout.String())
			}
		})
	}
}
