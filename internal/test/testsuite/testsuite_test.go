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

package testsuite

import (
	"testing"

	"github.com/google/go-cmp/cmp"
	"k8s.io/apimachinery/pkg/runtime"

	testv1alpha1 "github.com/crossplane/cli/v2/apis/test/v1alpha1"
)

func TestTestCases(t *testing.T) {
	in := testv1alpha1.CompositionTestInputs{XR: testv1alpha1.Resource{Path: "xr.yaml"}}

	ts := New("/suites/t.yaml", &testv1alpha1.CompositionTest{
		Spec: testv1alpha1.CompositionTestSpec{Tests: []testv1alpha1.CompositionTestCase{
			{Name: "a", Inputs: in},
			{Name: "b"},
		}},
	})

	got, ok := ts.TestCases()
	if !ok {
		t.Fatal("TestCases(): a CompositionTest is a known type")
	}

	want := []TestCase{
		{Name: "a", Inputs: in},
		{Name: "b", Inputs: testv1alpha1.CompositionTestInputs{}},
	}

	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("TestCases(): -want, +got:\n%s", diff)
	}

	op := New("/suites/o.yaml", &testv1alpha1.OperationTest{
		Spec: testv1alpha1.OperationTestSpec{Tests: []testv1alpha1.OperationTestCase{{Name: "o"}}},
	})

	if got, ok := op.TestCases(); !ok || len(got) != 1 || got[0].Name != "o" {
		t.Errorf("TestCases(): want the one test case of an OperationTest, got %v, %t", got, ok)
	}

	if _, ok := New("t.yaml", &runtime.Unknown{}).TestCases(); ok {
		t.Error("TestCases(): a type that is not known must say so")
	}
}
