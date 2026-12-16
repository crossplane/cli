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
	"strings"
	"testing"
)

// AssertExit checks that the result has the exit status, and, if the status is not
// 0, the error that main prints, which has to hold each of the substrings. A result
// that has no error has no output on the standard error: it is a failure if it does.
// reason says why the result is the one that is expected, and is part of each failure.
func AssertExit(tb testing.TB, reason string, res Result, code int, stderr ...string) {
	tb.Helper()

	if res.Code != code {
		tb.Errorf("%s\nthe exit status: want %d, got %d\nstderr:\n%s", reason, code, res.Code, res.Stderr)
	}

	for _, s := range stderr {
		if !strings.Contains(res.Stderr, s) {
			tb.Errorf("%s\nstderr does not have %q:\n%s", reason, s, res.Stderr)
		}
	}

	if len(stderr) == 0 && res.Stderr != "" {
		tb.Errorf("%s\nstderr is expected to be empty:\n%s", reason, res.Stderr)
	}
}
