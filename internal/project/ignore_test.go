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

package project

import "testing"

func TestIgnoreMatcher(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		reason   string
		patterns []string
		path     string
		isDir    bool
		want     bool
	}{
		"NilMatcherMatchesNothing": {
			reason: "No patterns must mean no ignores.",
			path:   "apis/definition.yaml",
		},
		"FileByExtension": {
			reason:   "A *.bak pattern must match files anywhere in the tree, per gitignore semantics.",
			patterns: []string{"*.bak"},
			path:     "apis/nested/definition.yaml.bak",
			want:     true,
		},
		"DirectoryPattern": {
			reason:   "A trailing-slash pattern must match the directory itself.",
			patterns: []string{"examples/wip/"},
			path:     "examples/wip",
			isDir:    true,
			want:     true,
		},
		"AnchoredPatternDoesNotMatchElsewhere": {
			reason:   "A root-anchored pattern must not match the same name deeper in the tree.",
			patterns: []string{"/examples"},
			path:     "apis/examples",
			isDir:    true,
		},
		"NegationReincludes": {
			reason:   "A later negation must re-include a path an earlier pattern ignored.",
			patterns: []string{"*.yaml", "!apis/keep.yaml"},
			path:     "apis/keep.yaml",
		},
		"LeadingSlashNormalized": {
			reason:   "Paths with a leading slash must match the same as relative ones.",
			patterns: []string{"examples/wip/"},
			path:     "/examples/wip",
			isDir:    true,
			want:     true,
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			m := NewIgnoreMatcher(tc.patterns)
			if got := m.Match(tc.path, tc.isDir); got != tc.want {
				t.Errorf("\n%s\nMatch(%q, %v) = %v, want %v", tc.reason, tc.path, tc.isDir, got, tc.want)
			}
		})
	}
}
