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

package testharness

import (
	"os"
	"path/filepath"
	"testing"
)

func TestTree(t *testing.T) {
	before, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}

	t.Run("Files", func(t *testing.T) {
		dir := Tree(t, map[string]string{
			"a.yaml":           "a",
			"tests/b/c.yaml":   "c",
			"tests/b/d/e.yaml": "e",
		})

		got, err := os.Getwd()
		if err != nil || filepath.Base(got) != filepath.Base(dir) {
			t.Errorf("Tree(...): the test is not in the directory that it returns: %q, %v", got, err)
		}

		// The paths are relative to the directory that the test is in.
		for name, want := range map[string]string{"a.yaml": "a", "tests/b/c.yaml": "c", "tests/b/d/e.yaml": "e"} {
			content, err := os.ReadFile(name)
			if err != nil || string(content) != want {
				t.Errorf("Tree(...): %s has %q, %v: want %q", name, content, err, want)
			}
		}
	})

	if got, err := os.Getwd(); err != nil || got != before {
		t.Errorf("Tree(...): the directory is not restored when the test ends: %q, %v", got, err)
	}
}
