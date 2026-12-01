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

// Package testsuite is a parsed testsuite file and its test cases.
package testsuite

import (
	"k8s.io/apimachinery/pkg/runtime"

	testv1alpha1 "github.com/crossplane/cli/v2/apis/test/v1alpha1"
)

// A TestSuite is a parsed testsuite file.
type TestSuite struct {
	// Path is the path of the testsuite file.
	Path string

	// Object is what the file holds, a *CompositionTest or an *OperationTest.
	Object runtime.Object
}

// New creates the TestSuite of the object that the file at path holds.
func New(path string, obj runtime.Object) *TestSuite {
	return &TestSuite{Path: path, Object: obj}
}

// A TestCase is a test case of a CompositionTest or an OperationTest.
type TestCase struct {
	Name string

	// Inputs is the inputs struct of the test case, such as
	// testv1alpha1.CompositionTestInputs.
	Inputs any
}

// TestCases returns the test cases of the testsuite. It returns false when the
// testsuite is of an unknown type.
func (ts *TestSuite) TestCases() ([]TestCase, bool) {
	var cases []TestCase

	switch t := ts.Object.(type) {
	case *testv1alpha1.CompositionTest:
		for _, tc := range t.Spec.Tests {
			cases = append(cases, TestCase{Name: tc.Name, Inputs: tc.Inputs})
		}
	case *testv1alpha1.OperationTest:
		for _, tc := range t.Spec.Tests {
			cases = append(cases, TestCase{Name: tc.Name, Inputs: tc.Inputs})
		}
	default:
		return nil, false
	}

	return cases, true
}
