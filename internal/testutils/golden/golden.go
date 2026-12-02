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

// Package golden compares what a test produced with a golden file, and rewrites
// the file on request.
package golden

import (
	"os"
	"path/filepath"
	"testing"
)

// updateEnv is the environment variable that makes Assert write the golden
// files, instead of comparing with them. The update-golden nix app sets it.
const updateEnv = "UPDATE_GOLDEN"

// Assert compares got with the golden file at path, which is relative to the
// directory of the test. When UPDATE_GOLDEN=1 it writes the file instead, and
// its diff is to be reviewed before it is committed.
func Assert(t *testing.T, path, got string) {
	t.Helper()

	if os.Getenv(updateEnv) == "1" {
		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			t.Fatalf("cannot create the directory of %s: %v", path, err)
		}

		if err := os.WriteFile(path, []byte(got), 0o600); err != nil {
			t.Fatalf("cannot write %s: %v", path, err)
		}

		return
	}

	want, err := os.ReadFile(path) //nolint:gosec // The path is a golden file of the test, given by it.
	if err != nil {
		t.Fatalf("cannot read the golden file %s (%s=1 creates it): %v", path, updateEnv, err)
	}

	if string(want) != got {
		t.Errorf("the output does not match %s (%s=1 rewrites it)\n--- want\n%s\n--- got\n%s", path, updateEnv, want, got)
	}
}
