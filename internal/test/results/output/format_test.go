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

package output

import "testing"

func TestDisplayPath(t *testing.T) {
	cases := map[string]struct {
		reason string
		wd     string
		path   string
		want   string
	}{
		"Inside":       {reason: "A path inside the working directory is relative.", wd: "/work", path: "/work/tests/a.yaml", want: "tests/a.yaml"},
		"Outside":      {reason: "A path outside the working directory is unchanged.", wd: "/work", path: "/other/a.yaml", want: "/other/a.yaml"},
		"NoWorkingDir": {reason: "Without a working directory the path is unchanged.", wd: "", path: "/work/a.yaml", want: "/work/a.yaml"},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			if got := DisplayPath(tc.wd, tc.path); got != tc.want {
				t.Errorf("\n%s\nDisplayPath(%q, %q) = %q, want %q", tc.reason, tc.wd, tc.path, got, tc.want)
			}
		})
	}
}
