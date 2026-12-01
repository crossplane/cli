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
	"testing"

	"github.com/google/go-cmp/cmp"
)

func TestParse(t *testing.T) {
	cases := map[string]struct {
		yaml         string
		wantKind     string // Kind of the object; empty when there is no testsuite
		wantProblems []string
	}{
		"CompositionTest": {
			yaml:     "apiVersion: test.crossplane.io/v1alpha1\nkind: CompositionTest\nspec:\n  tests:\n  - name: a\n",
			wantKind: "CompositionTest",
		},
		"OperationTest": {
			yaml:     "apiVersion: test.crossplane.io/v1alpha1\nkind: OperationTest\nspec: {tests: []}\n",
			wantKind: "OperationTest",
		},
		"TheOptionalInputs": {
			yaml: `apiVersion: test.crossplane.io/v1alpha1
kind: CompositionTest
spec:
  tests:
  - name: a
    inputs:
      xrd: {path: xrd.yaml}
      observedResources: {path: observed}
      requiredResources: {path: required}
      functionCredentials: {path: creds.yaml}
`,
			wantKind: "CompositionTest",
		},
		"TheOptionalInputsOfAnOperation": {
			yaml: `apiVersion: test.crossplane.io/v1alpha1
kind: OperationTest
spec:
  tests:
  - name: a
    inputs:
      requiredResources: {path: required}
      functionCredentials: {path: creds.yaml}
`,
			wantKind: "OperationTest",
		},
		"OneProblemForEachUnknownField": {
			yaml:     "apiVersion: test.crossplane.io/v1alpha1\nkind: CompositionTest\nbogus: 1\nspec:\n  tests:\n  - name: a\n    nope: 2\n    inputs:\n      xrdz: {path: x}\n",
			wantKind: "CompositionTest",
			wantProblems: []string{
				`unknown field "bogus"`,
				`unknown field "spec.tests[0].inputs.xrdz"`,
				`unknown field "spec.tests[0].nope"`,
			},
		},
		"WrongType": {
			yaml:         "apiVersion: test.crossplane.io/v1alpha1\nkind: CompositionTest\nspec: {tests: nope}\n",
			wantProblems: []string{"cannot parse YAML: json: cannot unmarshal string into Go struct field CompositionTestSpec.spec.tests of type []v1alpha1.CompositionTestCase"},
		},
		"NotYAML": {
			yaml:         "not: valid: yaml: [",
			wantProblems: []string{"cannot parse YAML: yaml: mapping values are not allowed in this context"},
		},
		"DuplicateKey": {
			yaml:         "apiVersion: test.crossplane.io/v1alpha1\nkind: CompositionTest\nspec: {tests: []}\nspec: {tests: []}\n",
			wantKind:     "CompositionTest",
			wantProblems: []string{`yaml: unmarshal errors: line 4: key "spec" already set in map`},
		},
		"UnsupportedKind": {
			yaml:         "apiVersion: test.crossplane.io/v1alpha1\nkind: Other\n",
			wantProblems: []string{"the apiVersion and kind must be set to a CompositionTest or an OperationTest, and the names of the fields are case sensitive"},
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			ts, problems := parse("/t/a.yaml", []byte(tc.yaml))

			if diff := cmp.Diff(tc.wantProblems, problems); diff != "" {
				t.Errorf("parse() problems: -want, +got:\n%s", diff)
			}

			if tc.wantKind == "" {
				if ts != nil {
					t.Fatalf("parse(): want no testsuite, got %+v", ts)
				}

				return
			}

			if ts == nil {
				t.Fatal("parse(): want a testsuite, got none")
			}

			if got := ts.Object.GetObjectKind().GroupVersionKind().Kind; got != tc.wantKind {
				t.Errorf("parse(): kind = %q, want %q", got, tc.wantKind)
			}

			if ts.Path != "/t/a.yaml" {
				t.Errorf("parse(): path = %q, want /t/a.yaml", ts.Path)
			}
		})
	}
}
