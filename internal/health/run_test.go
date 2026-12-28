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
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/crossplane/cli/v2/internal/objref"
)

func TestBuild(t *testing.T) {
	failing := &Health{State: Failing}
	notReady := &Health{State: NotReady}
	healthy := &Health{State: Healthy}

	xr := objref.KeyOf("example.org/v1", "XR", "", "xr")
	child := objref.KeyOf("example.org/v1", "Child", "", "child")
	grand := objref.KeyOf("example.org/v1", "Grand", "", "grand")
	a := objref.KeyOf("v1", "ConfigMap", "ns", "a")
	b := objref.KeyOf("v1", "ConfigMap", "ns", "b")
	unnamedNs := objref.KeyOf("", "", "ns", "")

	type args struct {
		composites []Composite
		shown      []Item
	}
	cases := map[string]struct {
		reason string
		args   args
		want   Run
	}{
		"Nil": {
			reason: "No composites and nothing shown is an empty run.",
			want:   Run{Owned: [][]int{}},
		},
		"Empty": {
			reason: "Empty input is an empty run.",
			args:   args{composites: []Composite{}, shown: []Item{}},
			want:   Run{Owned: [][]int{}},
		},
		"CompositeWinsOverResource": {
			reason: "A composite also shown as a resource counts only as a composite.",
			args: args{
				composites: []Composite{{Key: xr, Health: notReady}},
				shown:      []Item{{ID: xr, Health: failing}},
			},
			want: Run{Owned: [][]int{nil}, Counts: Counts{Composites: 1, UnhealthyComposites: 1}, Failing: true},
		},
		"CompositeWithoutHealthNotCounted": {
			reason: "A composite with no health of its own is not counted as a composite.",
			args:   args{composites: []Composite{{Key: xr}}},
			want:   Run{Owned: [][]int{nil}},
		},
		"FirstShownWins": {
			reason: "A resource shown twice counts once, under the health it was first shown with.",
			args:   args{shown: []Item{{ID: a, Health: notReady}, {ID: a, Health: failing}}},
			want:   Run{Owned: [][]int{}, Counts: Counts{NotReady: 1}, Failing: true},
		},
		"FailingFromComposite": {
			reason: "A failing composite sets Failing.",
			args:   args{composites: []Composite{{Key: xr, Health: failing}}},
			want:   Run{Owned: [][]int{nil}, Counts: Counts{Composites: 1, UnhealthyComposites: 1}, Failing: true},
		},
		"FailingFromOwned": {
			reason: "A failing owned resource sets Failing and counts.",
			args: args{composites: []Composite{{Key: xr, Health: healthy, Composed: []Item{
				{ID: a, Health: healthy},
				{ID: b, Health: failing},
			}}}},
			want: Run{Owned: [][]int{{1}}, Counts: Counts{Composites: 1, Failing: 1}, Failing: true},
		},
		"OwnedMinusShownCountedOnce": {
			reason: "An owned resource that is also shown counts once, with its shown health, and its owned health is not tallied, as simulate lists it only on its plan.",
			args: args{
				composites: []Composite{{Key: xr, Health: healthy, Composed: []Item{{ID: a, Health: failing}}}},
				shown:      []Item{{ID: a, Health: notReady}},
			},
			want: Run{Owned: [][]int{{0}}, Counts: Counts{Composites: 1, NotReady: 1}},
		},
		"NestedOwnership": {
			reason: "A resource is owned by the most deeply nested composite with health that composes it, three levels down.",
			args: args{composites: []Composite{
				{Key: xr, Health: healthy, Composed: []Item{
					{ID: child, Health: notReady},
					{ID: grand, Via: child, Health: notReady},
					{ID: a, Via: grand, Health: failing},
				}},
				{Key: child, Health: notReady, Composed: []Item{
					{ID: grand, Health: notReady},
					{ID: a, Via: grand, Health: failing},
				}},
				{Key: grand, Health: notReady, Composed: []Item{{ID: a, Health: failing}}},
			}},
			want: Run{
				Owned:   [][]int{nil, nil, {0}},
				Counts:  Counts{Composites: 3, UnhealthyComposites: 2, Failing: 1},
				Failing: true,
			},
		},
		"IdempotentOnResolved": {
			reason: "Already resolved composites resolve to themselves: a nested entry without health stays with its parent.",
			args: args{composites: []Composite{
				{Key: xr, Health: healthy, Composed: []Item{{ID: child, Health: notReady}}},
				{Key: child, Composed: []Item{{ID: a, Health: failing}}},
			}},
			want: Run{Owned: [][]int{{0}, {0}}, Counts: Counts{Composites: 1, NotReady: 1, Failing: 1}, Failing: true},
		},
		"UnnamedShownEachCount": {
			reason: "Shown resources with no kind and no name never share a key, so the failing count agrees with Failing.",
			args: args{shown: []Item{
				{ID: unnamedNs, Health: notReady},
				{ID: unnamedNs, Health: failing},
				{Health: failing},
			}},
			want: Run{Owned: [][]int{}, Counts: Counts{NotReady: 1, Failing: 2}, Failing: true},
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			got := Build(tc.args.composites, tc.args.shown)
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("\n%s\nBuild(...): -want, +got:\n%s", tc.reason, diff)
			}
		})
	}
}
