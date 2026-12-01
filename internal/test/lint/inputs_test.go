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

package lint

import (
	"reflect"
	"testing"

	"github.com/google/go-cmp/cmp"
	"k8s.io/apimachinery/pkg/runtime"

	testv1alpha1 "github.com/crossplane/cli/v2/apis/test/v1alpha1"
)

func TestCheckInputs(t *testing.T) {
	raw := runtime.RawExtension{Raw: []byte(`{"a":"b"}`)}

	cases := map[string]struct {
		inputs any
		want   []string
	}{
		"RequiredInputsAreMissing": {
			inputs: testv1alpha1.CompositionTestInputs{},
			want: []string{
				"p.xr is required: set one of .raw or .path",
				"p.composition is required: set one of .raw or .path",
				"p.functions is required: set one of .raw or .path",
			},
		},
		"OptionalInputsAreNotRequired": {
			inputs: testv1alpha1.CompositionTestInputs{
				XR:          testv1alpha1.Resource{Path: "xr.yaml"},
				Composition: testv1alpha1.Resource{Raw: raw},
				Functions:   testv1alpha1.Resources{Path: "fns"},
			},
		},
		"RawAndPathAreExclusive": {
			inputs: testv1alpha1.CompositionTestInputs{
				XR:          testv1alpha1.Resource{Path: "xr.yaml", Raw: raw},
				Composition: testv1alpha1.Resource{Path: "c.yaml"},
				Functions:   testv1alpha1.Resources{Path: "f.yaml"},
				XRD:         testv1alpha1.Resource{Path: "xrd.yaml", Raw: raw},
			},
			want: []string{
				"p.xr: .raw and .path are mutually exclusive",
				"p.xrd: .raw and .path are mutually exclusive",
			},
		},
		"AnOperation": {
			inputs: testv1alpha1.OperationTestInputs{},
			want: []string{
				"p.operation is required: set one of .raw or .path",
				"p.functions is required: set one of .raw or .path",
			},
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			if diff := cmp.Diff(tc.want, checkInputs("p", tc.inputs)); diff != "" {
				t.Errorf("checkInputs(): -want, +got:\n%s", diff)
			}
		})
	}
}

// TestCheckInputsCoversTheAPI makes sure that an input added to the API is
// checked without a change to lint: every input that is a resource or a list of
// them gets an error when both of its .raw and .path are set.
func TestCheckInputsCoversTheAPI(t *testing.T) {
	raw := runtime.RawExtension{Raw: []byte(`{"a":"b"}`)}

	for _, inputs := range []any{testv1alpha1.CompositionTestInputs{}, testv1alpha1.OperationTestInputs{}} {
		v := reflect.New(reflect.TypeOf(inputs)).Elem()
		resources := 0

		for _, field := range v.Fields() {
			switch field.Interface().(type) {
			case testv1alpha1.Resource:
				field.Set(reflect.ValueOf(testv1alpha1.Resource{Path: "p", Raw: raw}))
			case testv1alpha1.Resources:
				field.Set(reflect.ValueOf(testv1alpha1.Resources{Path: "p", Raw: []runtime.RawExtension{raw}}))
			default:
				continue
			}

			resources++
		}

		if got := len(checkInputs("p", v.Interface())); got != resources {
			t.Errorf("checkInputs(%T): got %d errors for %d inputs that are resources", inputs, got, resources)
		}
	}
}
