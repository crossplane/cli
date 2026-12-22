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

package clitest

import (
	"fmt"
	"strings"
	"testing"
)

// recorder is a testing.TB that remembers what failed, so that a test can check the
// failures of AssertExit, which a test would otherwise fail on.
type recorder struct {
	testing.TB

	failures []string
}

func (r *recorder) Errorf(format string, args ...any) {
	r.failures = append(r.failures, fmt.Sprintf(format, args...))
}

func TestAssertExit(t *testing.T) {
	cases := map[string]struct {
		reason string
		res    Result
		code   int
		stderr []string
		want   []string // a substring of each failure, in order
	}{
		"Success": {
			reason: "A result with the status, and no error, passes.",
			res:    Result{},
		},
		"Failure": {
			reason: "A result with the status and the error that is expected passes.",
			res:    Result{Code: 2, Stderr: "crossplane: error: some have problems\n"},
			code:   2,
			stderr: []string{"some have problems"},
		},
		"WrongStatus": {
			reason: "Another status fails, and shows the error.",
			res:    Result{Code: 1, Stderr: "crossplane: error: boom\n"},
			code:   2,
			stderr: []string{"boom"},
			want:   []string{"want 2, got 1"},
		},
		"MissingError": {
			reason: "An error that does not have a substring fails.",
			res:    Result{Code: 2, Stderr: "crossplane: error: boom\n"},
			code:   2,
			stderr: []string{"bang"},
			want:   []string{`stderr does not have "bang"`},
		},
		"UnexpectedError": {
			reason: "An error that is not expected fails.",
			res:    Result{Stderr: "crossplane: error: boom\n"},
			want:   []string{"expected to be empty"},
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			r := &recorder{TB: t}

			AssertExit(r, tc.reason, tc.res, tc.code, tc.stderr...)

			if len(r.failures) != len(tc.want) {
				t.Fatalf("%s\nAssertExit(...): want %d failures, got %d: %q", tc.reason, len(tc.want), len(r.failures), r.failures)
			}

			for i, w := range tc.want {
				if !strings.Contains(r.failures[i], w) {
					t.Errorf("%s\nfailure %d: want %q in %q", tc.reason, i, w, r.failures[i])
				}

				if !strings.Contains(r.failures[i], tc.reason) {
					t.Errorf("failure %d does not say the reason: %q", i, r.failures[i])
				}
			}
		})
	}
}
