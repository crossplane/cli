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

// Package testharness has what the tests of the crossplane test commands share:
// the files that a user has, written to a directory, and the test suites that they
// are made of. It is for the tests of test lint, and of test run, so that their cases
// are written the same way. It does not run a command: clitest does.
package testharness

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// Tree writes the files, by their paths relative to a new directory, which it changes
// to for the test, and returns. The files hold what a user would have on disk. A test
// that uses it does not run in parallel, as it changes the directory.
func Tree(t *testing.T, files map[string]string) string {
	t.Helper()

	dir := t.TempDir()

	for name, content := range files {
		path := filepath.Join(dir, name)

		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			t.Fatalf("cannot create the directory of %s: %v", name, err)
		}

		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatalf("cannot write %s: %v", name, err)
		}
	}

	t.Chdir(dir)

	return dir
}

// CompositionTest is a test suite of the kind CompositionTest, named name, with the
// test cases that are given, as the YAML of a list.
func CompositionTest(name, tests string) string {
	return fmt.Sprintf("apiVersion: test.crossplane.io/v1alpha1\nkind: CompositionTest\nmetadata:\n  name: %s\nspec:\n  tests:\n%s", name, tests)
}

// OperationTest is the same for an OperationTest.
func OperationTest(name, tests string) string {
	return fmt.Sprintf("apiVersion: test.crossplane.io/v1alpha1\nkind: OperationTest\nmetadata:\n  name: %s\nspec:\n  tests:\n%s", name, tests)
}

// A valid test case of each kind, with the paths of its inputs, to use as the tests
// of a test suite.
const (
	ValidComposition = "  - name: first\n    inputs:\n      xr:\n        path: xr.yaml\n      composition:\n        path: composition.yaml\n"
	ValidOperation   = "  - name: first\n    inputs:\n      operation:\n        path: operation.yaml\n"
)

// Deployment is a manifest that is not a test suite.
const Deployment = "apiVersion: apps/v1\nkind: Deployment\nmetadata:\n  name: workload\n"
