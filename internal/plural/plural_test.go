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

package plural

import "testing"

func TestFormat(t *testing.T) {
	cases := map[string]struct {
		n    int
		want string
	}{
		"Zero":     {n: 0, want: "0 resources"},
		"One":      {n: 1, want: "1 resource"},
		"Many":     {n: 3, want: "3 resources"},
		"Negative": {n: -1, want: "-1 resources"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			if got := Format(tc.n, "resource", "resources"); got != tc.want {
				t.Errorf("Format(%d): want %q, got %q", tc.n, tc.want, got)
			}
		})
	}
}
