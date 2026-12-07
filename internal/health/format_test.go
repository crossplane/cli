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

package health

import (
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/crossplane/cli/v2/internal/objref"
)

func TestLines(t *testing.T) {
	long := strings.Repeat("word ", 40) // 200 runes
	failing := func(msg string) *Health {
		return &Health{State: Failing, Synced: &Condition{Status: "False", Reason: "ReconcileError", Message: msg}}
	}

	type args struct {
		h    *Health
		full bool
	}
	cases := map[string]struct {
		reason string
		args   args
		want   []string
	}{
		"Nil": {
			reason: "No live object prints nothing.",
		},
		"Healthy": {
			reason: "A healthy object prints nothing, so healthy output is unchanged.",
			args:   args{h: &Health{State: Healthy}},
		},
		"Failing": {
			reason: "A failing object names the tier, the Synced condition's reason and its message.",
			args:   args{h: failing("cannot update: denied")},
			want:   []string{"⚠ failing (Synced=False, ReconcileError): cannot update: denied"},
		},
		"NotReady": {
			reason: "A not-ready object is described by its Ready condition.",
			args:   args{h: &Health{State: NotReady, Ready: &Condition{Status: "False", Reason: "Creating"}}},
			want:   []string{"⚠ not ready (Ready=False, Creating)"},
		},
		"Paused": {
			reason: "A paused object's conditions are stale, so it is described by its tier alone.",
			args:   args{h: &Health{State: Paused, Synced: &Condition{Status: "False", Reason: "ReconcileError", Message: "x"}}},
			want:   []string{"⚠ paused"},
		},
		"NoReason": {
			reason: "A condition without a reason prints none.",
			args:   args{h: &Health{State: Failing, Synced: &Condition{Status: "False", Message: "boom"}}},
			want:   []string{"⚠ failing (Synced=False): boom"},
		},
		"Collapsed": {
			reason: "A multi-line message prints on one line, whitespace collapsed.",
			args:   args{h: failing("first line\n  second\tline\n")},
			want:   []string{"⚠ failing (Synced=False, ReconcileError): first line second line"},
		},
		"Truncated": {
			reason: "A message over 120 runes is cut to 120, its ellipsis included.",
			args:   args{h: failing(long)},
			want:   []string{"⚠ failing (Synced=False, ReconcileError): " + strings.Repeat("word ", 23) + "word…"},
		},
		"TruncatedRunes": {
			reason: "Truncation counts runes, not bytes, so a multi-byte message isn't split mid-rune.",
			args:   args{h: failing(strings.Repeat("é", 130))},
			want:   []string{"⚠ failing (Synced=False, ReconcileError): " + strings.Repeat("é", 119) + "…"},
		},
		"Full": {
			reason: "With full, the message follows the first line in full, wrapped at word boundaries, its own line breaks kept.",
			args:   args{h: failing(long + "\nsecond"), full: true},
			want: []string{
				"⚠ failing (Synced=False, ReconcileError)",
				strings.TrimSpace(strings.Repeat("word ", 20)),
				strings.TrimSpace(strings.Repeat("word ", 20)),
				"second",
			},
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			got := Lines(tc.args.h, tc.args.full, DefaultWrapWidth)
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("\n%s\nLines(...): -want, +got:\n%s", tc.reason, diff)
			}
		})
	}
}

func TestTier(t *testing.T) {
	cases := map[string]struct {
		reason string
		h      *Health
		want   string
	}{
		"Nil": {
			reason: "No live object has no tier.",
		},
		"Healthy": {
			reason: "A healthy object has no tier.",
			h:      &Health{State: Healthy},
		},
		"Failing": {
			reason: "A failing object is named by its tier alone, without condition, reason or message.",
			h:      &Health{State: Failing, Synced: &Condition{Status: "False", Reason: "ReconcileError", Message: "cannot update"}},
			want:   "⚠ failing",
		},
		"NotReady": {
			reason: "A not-ready object is named by its tier alone.",
			h:      &Health{State: NotReady, Ready: &Condition{Status: "False", Reason: "Creating"}},
			want:   "⚠ not ready",
		},
		"Paused": {
			reason: "A paused object is named by its tier.",
			h:      &Health{State: Paused},
			want:   "⚠ paused",
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			if diff := cmp.Diff(tc.want, Tier(tc.h)); diff != "" {
				t.Errorf("\n%s\nTier(...): -want, +got:\n%s", tc.reason, diff)
			}
		})
	}
}

func TestBlock(t *testing.T) {
	failing := &Health{State: Failing, Synced: &Condition{Status: "False", Reason: "ReconcileError", Message: "boom"}}
	notReady := &Health{State: NotReady, Ready: &Condition{Status: "False", Reason: "Creating"}}

	type args struct {
		items  []Item
		listed map[objref.Key]string
	}
	cases := map[string]struct {
		reason string
		args   args
		want   []string
	}{
		"None": {
			reason: "No unhealthy resources print no block.",
		},
		"Direct": {
			reason: "Each resource prints on one line under the heading, in order.",
			args: args{items: []Item{
				{ID: id("a"), Name: "RouteTable.ec2 rt", Health: failing},
				{ID: id("b"), Name: "Subnet.ec2 sn", Health: notReady},
			}},
			want: []string{
				"Unhealthy resources without changes:",
				"  RouteTable.ec2 rt ⚠ failing (Synced=False, ReconcileError): boom",
				"  Subnet.ec2 sn ⚠ not ready (Ready=False, Creating)",
			},
		},
		"NestedUnderListedComposite": {
			reason: "A resource a nested composite composes is indented under that composite when the block lists it too.",
			args: args{items: []Item{
				{ID: id("rt"), Name: "RouteTable.ec2 rt", Via: id("x"), ViaName: "XSubnet.example.org x", Health: failing},
				{ID: id("x"), Name: "XSubnet.example.org x", Health: notReady},
			}},
			want: []string{
				"Unhealthy resources without changes:",
				"  XSubnet.example.org x ⚠ not ready (Ready=False, Creating)",
				"    RouteTable.ec2 rt ⚠ failing (Synced=False, ReconcileError): boom",
			},
		},
		"NestedUnderPlannedComposite": {
			reason: "A resource whose nested composite has a plan is indented under a line naming that composite.",
			args: args{
				items:  []Item{{ID: id("rt"), Name: "RouteTable.ec2 rt", Via: id("x"), ViaName: "XSubnet.example.org x", Health: failing}},
				listed: map[objref.Key]string{id("x"): "XSubnet.example.org x"},
			},
			want: []string{
				"Unhealthy resources without changes:",
				"  XSubnet.example.org x",
				"    RouteTable.ec2 rt ⚠ failing (Synced=False, ReconcileError): boom",
			},
		},
		"ViaNotListed": {
			reason: "A resource whose nested composite is not listed names it on its line.",
			args: args{items: []Item{
				{ID: id("rt"), Name: "RouteTable.ec2 rt", Via: id("x"), ViaName: "XSubnet.example.org x", Health: failing},
			}},
			want: []string{
				"Unhealthy resources without changes:",
				"  RouteTable.ec2 rt (via XSubnet.example.org x) ⚠ failing (Synced=False, ReconcileError): boom",
			},
		},
		"DeeplyNested": {
			reason: "Nesting follows each via, however deep.",
			args: args{items: []Item{
				{ID: id("y"), Name: "XInner y", Via: id("x"), ViaName: "XOuter x", Health: notReady},
				{ID: id("rt"), Name: "RouteTable rt", Via: id("y"), ViaName: "XInner y", Health: failing},
				{ID: id("x"), Name: "XOuter x", Health: notReady},
			}},
			want: []string{
				"Unhealthy resources without changes:",
				"  XOuter x ⚠ not ready (Ready=False, Creating)",
				"    XInner y ⚠ not ready (Ready=False, Creating)",
				"      RouteTable rt ⚠ failing (Synced=False, ReconcileError): boom",
			},
		},
		"Cycle": {
			reason: "Resources whose vias loop back on each other are still listed, once each.",
			args: args{items: []Item{
				{ID: id("a"), Name: "A", Via: id("b"), ViaName: "B", Health: failing},
				{ID: id("b"), Name: "B", Via: id("a"), ViaName: "A", Health: notReady},
			}},
			want: []string{
				"Unhealthy resources without changes:",
				"  A ⚠ failing (Synced=False, ReconcileError): boom",
				"    B ⚠ not ready (Ready=False, Creating)",
			},
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			got := Block(tc.args.items, tc.args.listed, false, DefaultWrapWidth)
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("\n%s\nBlock(...): -want, +got:\n%s", tc.reason, diff)
			}
		})
	}
}

func TestMessageWidth(t *testing.T) {
	type args struct {
		width, indent int
	}
	cases := map[string]struct {
		reason string
		args   args
		want   int
	}{
		"Default": {
			reason: "A zero width stays zero, the default wrap, whatever the indent.",
			args:   args{width: 0, indent: 8},
			want:   0,
		},
		"Negative": {
			reason: "A negative width is the default wrap too.",
			args:   args{width: -1, indent: 4},
			want:   0,
		},
		"Indent": {
			reason: "The message gets the width less its indent.",
			args:   args{width: 60, indent: 8},
			want:   52,
		},
		"Floor": {
			reason: "A narrow width or deep indent still leaves the message 20 runes.",
			args:   args{width: 24, indent: 8},
			want:   20,
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			if got := MessageWidth(tc.args.width, tc.args.indent); got != tc.want {
				t.Errorf("\n%s\nMessageWidth(%d, %d): want %d, got %d", tc.reason, tc.args.width, tc.args.indent, tc.want, got)
			}
		})
	}
}

func TestBlockFullMessages(t *testing.T) {
	type args struct {
		items  []Item
		listed map[objref.Key]string
		width  int
	}
	cases := map[string]struct {
		reason string
		args   args
		want   []string
	}{
		"Wrapped": {
			reason: "With full messages and a zero width, a message prints in full beneath its resource, indented four more, wrapped to the default width.",
			args: args{items: []Item{{ID: id("rt"), Name: "RouteTable rt", Health: &Health{
				State: Failing, Synced: &Condition{Status: "False", Reason: "ReconcileError", Message: "line one\nline two"},
			}}}},
			want: []string{
				"Unhealthy resources without changes:",
				"  RouteTable rt ⚠ failing (Synced=False, ReconcileError)",
				"      line one",
				"      line two",
			},
		},
		"TotalWidth46": {
			reason: "A message is wrapped at word boundaries so each line, with its six-space indent, fits the given total width.",
			args: args{width: 46, items: []Item{{ID: id("rt"), Name: "RouteTable rt", Health: &Health{
				State: Failing, Synced: &Condition{Status: "False", Reason: "ReconcileError", Message: "the quick brown fox jumps over a lazy dog near the riverbank"},
			}}}},
			want: []string{
				"Unhealthy resources without changes:",
				"  RouteTable rt ⚠ failing (Synced=False, ReconcileError)",
				"      the quick brown fox jumps over a lazy",
				"      dog near the riverbank",
			},
		},
		"FloorLongWord": {
			reason: "A word longer than the width keeps a line to itself.",
			args: args{width: 26, items: []Item{{ID: id("rt"), Name: "RouteTable rt", Health: &Health{
				State: Failing, Synced: &Condition{Status: "False", Reason: "ReconcileError", Message: "alpha beta gamma delta " + strings.Repeat("x", 25) + " end"},
			}}}},
			want: []string{
				"Unhealthy resources without changes:",
				"  RouteTable rt ⚠ failing (Synced=False, ReconcileError)",
				"      alpha beta gamma",
				"      delta",
				"      " + strings.Repeat("x", 25),
				"      end",
			},
		},
		"NestedViaTotalWidth48": {
			reason: "A resource nested under its composite is indented two more, so its message wraps to fit the total width beneath the deeper indent.",
			args: args{width: 48, items: []Item{
				{ID: id("x"), Name: "XNet x", Health: &Health{State: NotReady, Ready: &Condition{Status: "False", Reason: "Creating"}}},
				{ID: id("rt"), Name: "RouteTable rt", Via: id("x"), ViaName: "XNet x", Health: &Health{
					State: Failing, Synced: &Condition{Status: "False", Reason: "ReconcileError", Message: strings.Repeat("abcd ", 18) + "end"},
				}},
				{ID: id("sn"), Name: "Subnet sn", Via: id("rt"), ViaName: "RouteTable rt", Health: &Health{
					State: Failing, Synced: &Condition{Status: "False", Reason: "ReconcileError", Message: strings.Repeat("abcd ", 18) + "end"},
				}},
			}},
			want: []string{
				"Unhealthy resources without changes:",
				"  XNet x ⚠ not ready (Ready=False, Creating)",
				"    RouteTable rt ⚠ failing (Synced=False, ReconcileError)",
				"        " + strings.Repeat("abcd ", 7) + "abcd",
				"        " + strings.Repeat("abcd ", 7) + "abcd",
				"        abcd " + "abcd end",
				"      Subnet sn ⚠ failing (Synced=False, ReconcileError)",
				"          " + strings.Repeat("abcd ", 6) + "abcd",
				"          " + strings.Repeat("abcd ", 6) + "abcd",
				"          " + strings.Repeat("abcd ", 4) + "end",
			},
		},
		"ListedElsewhereTotalWidth48": {
			reason: "A composite listed elsewhere heads its resources at depth 1, so their messages wrap to fit the total width beneath the deeper indent.",
			args: args{width: 48, listed: map[objref.Key]string{id("x"): "XNet x (listed above)"}, items: []Item{
				{ID: id("rt"), Name: "RouteTable rt", Via: id("x"), ViaName: "XNet x", Health: &Health{
					State: Failing, Synced: &Condition{Status: "False", Reason: "ReconcileError", Message: strings.Repeat("abcd ", 18) + "end"},
				}},
			}},
			want: []string{
				"Unhealthy resources without changes:",
				"  XNet x (listed above)",
				"    RouteTable rt ⚠ failing (Synced=False, ReconcileError)",
				"        " + strings.Repeat("abcd ", 7) + "abcd",
				"        " + strings.Repeat("abcd ", 7) + "abcd",
				"        abcd " + "abcd end",
			},
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			got := Block(tc.args.items, tc.args.listed, true, tc.args.width)
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("\n%s\nBlock(...): -want, +got:\n%s", tc.reason, diff)
			}
		})
	}
}

func TestTally(t *testing.T) {
	failing := &Health{State: Failing}
	notReady := &Health{State: NotReady}

	type args struct {
		add func(*tally)
	}
	cases := map[string]struct {
		reason string
		args   args
		want   Counts
	}{
		"Empty": {
			reason: "Nothing added counts nothing.",
			args:   args{add: func(*tally) {}},
		},
		"EachOnce": {
			reason: "A resource added twice counts once, under the health it was first added with.",
			args: args{add: func(t *tally) {
				t.Resource(id("a"), failing)
				t.Resource(id("a"), notReady)
				t.Resource(id("b"), &Health{State: Paused})
				t.Resource(id("c"), nil)
			}},
			want: Counts{Failing: 1, Paused: 1},
		},
		"CompositesCountedAsComposites": {
			reason: "Composites count once each, the unhealthy ones apart, and not again as resources, whichever is added first.",
			args: args{add: func(t *tally) {
				t.Resource(id("x"), failing)
				t.Composite(id("x"), failing)
				t.Composite(id("y"), nil)
				t.Composite(id("y"), failing)
				t.Resource(id("y"), failing)
				t.Resource(id("r"), notReady)
			}},
			want: Counts{Composites: 2, UnhealthyComposites: 1, NotReady: 1},
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			var tl tally
			tc.args.add(&tl)
			if diff := cmp.Diff(tc.want, tl.Counts()); diff != "" {
				t.Errorf("\n%s\nCounts(): -want, +got:\n%s", tc.reason, diff)
			}
		})
	}
}

func TestSummaryLine(t *testing.T) {
	type args struct {
		c Counts
	}
	cases := map[string]struct {
		reason string
		args   args
		want   string
	}{
		"AllHealthy": {
			reason: "With nothing unhealthy there is no line.",
			args:   args{c: Counts{Composites: 2}},
		},
		"Everything": {
			reason: "Every non-zero part prints, in the documented wording.",
			args:   args{c: Counts{Composites: 2, UnhealthyComposites: 1, Failing: 12, NotReady: 2, Paused: 1}},
			want:   "Health: 1 of 2 XRs unhealthy before apply; 12 resources failing (Synced=False), 2 not ready, 1 paused.",
		},
		"OnlyResources": {
			reason: "Healthy composites are left out, and one resource is singular.",
			args:   args{c: Counts{Composites: 1, NotReady: 1}},
			want:   "Health: 1 resource not ready.",
		},
		"OnlyComposite": {
			reason: "One composite is singular, and zero resource counts are left out.",
			args:   args{c: Counts{Composites: 1, UnhealthyComposites: 1}},
			want:   "Health: 1 of 1 XR unhealthy before apply.",
		},
		"PausedOnly": {
			reason: "The first non-zero resource count carries the noun.",
			args:   args{c: Counts{Paused: 3}},
			want:   "Health: 3 resources paused.",
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			if diff := cmp.Diff(tc.want, SummaryLine(tc.args.c)); diff != "" {
				t.Errorf("\n%s\nSummaryLine(...): -want, +got:\n%s", tc.reason, diff)
			}
		})
	}
}

func TestOwnedElsewhere(t *testing.T) {
	type args struct {
		entries []entry
	}
	cases := map[string]struct {
		reason string
		args   args
		want   []map[objref.Key]bool
	}{
		"Single": {
			reason: "A lone entry lists everything it composes.",
			args:   args{entries: []entry{{Key: id("a"), HasHealth: true, Composes: []objref.Key{id("r")}}}},
			want:   []map[objref.Key]bool{{}},
		},
		"ChildWithHealth": {
			reason: "A parent doesn't list a child with health, nor what the child composes.",
			args: args{entries: []entry{
				{Key: id("a"), HasHealth: true, Composes: []objref.Key{id("b"), id("r1")}},
				{Key: id("b"), HasHealth: true, Composes: []objref.Key{id("r2")}},
			}},
			want: []map[objref.Key]bool{{id("b"): true, id("r2"): true}, {}},
		},
		"ChildWithoutHealth": {
			reason: "A child without health stays listed by its parent, with what it composes.",
			args: args{entries: []entry{
				{Key: id("a"), HasHealth: true, Composes: []objref.Key{id("b")}},
				{Key: id("b"), Composes: []objref.Key{id("r")}},
			}},
			want: []map[objref.Key]bool{{}, {}},
		},
		"ThreeLevels": {
			reason: "Each entry drops its child and the child's direct compositions only, not the grandchild's.",
			args: args{entries: []entry{
				{Key: id("a"), HasHealth: true, Composes: []objref.Key{id("b")}},
				{Key: id("b"), HasHealth: true, Composes: []objref.Key{id("c")}},
				{Key: id("c"), HasHealth: true, Composes: []objref.Key{id("r")}},
			}},
			want: []map[objref.Key]bool{{id("b"): true, id("c"): true}, {id("c"): true, id("r"): true}, {}},
		},
		"MiddleHasNoEntry": {
			reason: "With no entry for the middle level, the top lists it and the bottom entry is owned by nobody.",
			args: args{entries: []entry{
				{Key: id("a"), HasHealth: true, Composes: []objref.Key{id("b")}},
				{Key: id("c"), HasHealth: true, Composes: []objref.Key{id("r")}},
			}},
			want: []map[objref.Key]bool{{}, {}},
		},
		"DuplicateKeys": {
			reason: "Entries sharing a key with health have their compositions merged.",
			args: args{entries: []entry{
				{Key: id("a"), HasHealth: true, Composes: []objref.Key{id("b")}},
				{Key: id("b"), HasHealth: true, Composes: []objref.Key{id("r1")}},
				{Key: id("b"), HasHealth: true, Composes: []objref.Key{id("r2")}},
			}},
			want: []map[objref.Key]bool{{id("b"): true, id("r1"): true, id("r2"): true}, {}, {}},
		},
		"ComposesItself": {
			reason: "An entry that composes itself drops itself and everything it composes.",
			args:   args{entries: []entry{{Key: id("a"), HasHealth: true, Composes: []objref.Key{id("a"), id("r")}}}},
			want:   []map[objref.Key]bool{{id("a"): true, id("r"): true}},
		},
		"OrderIndependent": {
			reason: "The child listed before its parent gives the same result, by position.",
			args: args{entries: []entry{
				{Key: id("b"), HasHealth: true, Composes: []objref.Key{id("r2")}},
				{Key: id("a"), HasHealth: true, Composes: []objref.Key{id("b"), id("r1")}},
			}},
			want: []map[objref.Key]bool{{}, {id("b"): true, id("r2"): true}},
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			got := ownedElsewhere(tc.args.entries)
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("\n%s\nOwnedElsewhere(...): -want, +got:\n%s", tc.reason, diff)
			}
		})
	}
}

// id returns an ID named name, for tests that only need IDs to differ.
func id(name string) objref.Key {
	return objref.Key{Name: name}
}
