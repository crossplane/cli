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

package fromgo

import (
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"sigs.k8s.io/controller-tools/pkg/markers"
)

func TestRegisterMarkers(t *testing.T) {
	reg := &markers.Registry{}
	if err := registerMarkers(reg); err != nil {
		t.Fatalf("registerMarkers() unexpected error: %v", err)
	}

	for _, name := range []string{
		markerDefaultCompositionRef,
		markerEnforcedCompositionRef,
		markerDefaultCompositionUpdatePolicy,
	} {
		if def := reg.Lookup("+"+name+"=value", markers.DescribesType); def == nil {
			t.Errorf("marker %q is not resolvable after registration", name)
		}
	}
}

func TestMarkerValuesFrom(t *testing.T) {
	set := markers.MarkerValues{
		markerDefaultCompositionRef:          []any{"my-composition"},
		markerDefaultCompositionUpdatePolicy: []any{"Manual"},
	}

	got := markerValuesFrom(set)
	want := markerValues{
		defaultCompositionRef:          "my-composition",
		defaultCompositionUpdatePolicy: "Manual",
	}

	if diff := cmp.Diff(want, got, cmp.AllowUnexported(markerValues{})); diff != "" {
		t.Errorf("markerValuesFrom() -want, +got:\n%s", diff)
	}
}

func TestMarkerValuesMerge(t *testing.T) {
	type args struct {
		a markerValues
		b markerValues
	}

	type want struct {
		merged       markerValues
		errSubstring string
	}

	cases := map[string]struct {
		args args
		want want
	}{
		"UnionOfDisjointValues": {
			args: args{
				a: markerValues{defaultCompositionRef: "comp-a"},
				b: markerValues{defaultCompositionUpdatePolicy: "Manual"},
			},
			want: want{
				merged: markerValues{defaultCompositionRef: "comp-a", defaultCompositionUpdatePolicy: "Manual"},
			},
		},
		"SameValuesAgree": {
			args: args{
				a: markerValues{enforcedCompositionRef: "comp-a"},
				b: markerValues{enforcedCompositionRef: "comp-a"},
			},
			want: want{
				merged: markerValues{enforcedCompositionRef: "comp-a"},
			},
		},
		"ConflictingValues": {
			args: args{
				a: markerValues{defaultCompositionRef: "comp-a"},
				b: markerValues{defaultCompositionRef: "comp-b"},
			},
			want: want{
				errSubstring: "versions of kind XDB disagree on +crossplane:xrd:defaultCompositionRef",
			},
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			merged, err := tc.args.a.merge(tc.args.b, "XDB")

			if tc.want.errSubstring != "" {
				if err == nil || !strings.Contains(err.Error(), tc.want.errSubstring) {
					t.Fatalf("merge() error = %v, want substring %q", err, tc.want.errSubstring)
				}
				return
			}
			if err != nil {
				t.Fatalf("merge() unexpected error: %v", err)
			}

			if diff := cmp.Diff(tc.want.merged, merged, cmp.AllowUnexported(markerValues{})); diff != "" {
				t.Errorf("merge() -want, +got:\n%s", diff)
			}
		})
	}
}
