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

package discovery

import (
	"strings"
	"testing"

	"github.com/spf13/afero"
)

const validCompositionTestYAML = `apiVersion: test.crossplane.io/v1alpha1
kind: CompositionTest
metadata:
  name: test-app
spec:
  tests:
  - name: basic
    inputs:
      xr:
        path: xr.yaml
      composition:
        path: composition.yaml
      functions:
        path: functions.yaml
`

const validOperationTestYAML = `apiVersion: test.crossplane.io/v1alpha1
kind: OperationTest
metadata:
  name: test-op
spec:
  tests:
  - name: basic
    inputs:
      operation:
        path: operation.yaml
      functions:
        path: functions.yaml
`

const validXRYAML = `apiVersion: example.org/v1alpha1
kind: XTestApp
metadata:
  name: test-app
spec: {}
`

func TestLoad(t *testing.T) {
	cases := map[string]struct {
		yaml         *string // nil: the file does not exist
		wantFinding  FindingStatus
		wantMessages string // substring of the message of the finding
	}{
		"ValidCompositionTest": {yaml: new(validCompositionTestYAML), wantFinding: FindingLoaded},
		"ValidOperationTest":   {yaml: new(validOperationTestYAML), wantFinding: FindingLoaded},
		// What the spec says is for lint to judge: discovery only recognises the file.
		"SpecCannotBeParsed": {yaml: new("apiVersion: test.crossplane.io/v1alpha1\nkind: OperationTest\nspec: {tests: nope}\n"), wantFinding: FindingLoaded},
		"WrongGroup": {
			yaml:         new("apiVersion: other.example.com/v1\nkind: CompositionTest\nspec: {}\n"),
			wantFinding:  FindingWarning,
			wantMessages: "is not",
		},
		"WrongVersion": {
			yaml:         new("apiVersion: test.crossplane.io/v1beta1\nkind: CompositionTest\nspec: {}\n"),
			wantFinding:  FindingWarning,
			wantMessages: "is not a known Crossplane test type",
		},
		"UnknownKind": {
			yaml:         new("apiVersion: test.crossplane.io/v1alpha1\nkind: SomethingElse\nspec: {}\n"),
			wantFinding:  FindingWarning,
			wantMessages: "is not a known Crossplane test type",
		},
		"NotATest": {yaml: new(validXRYAML), wantFinding: FindingUnknown},
		"NotYAML": {
			yaml:         new("not: valid: yaml: ["),
			wantFinding:  FindingWarning,
			wantMessages: "failed to parse file",
		},
		"Empty": {yaml: new(""), wantFinding: FindingUnknown},
		"Missing": {
			wantFinding:  FindingWarning,
			wantMessages: "failed to read file",
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			fs := afero.NewMemMapFs()
			if tc.yaml != nil {
				_ = afero.WriteFile(fs, "dir/test.yaml", []byte(*tc.yaml), 0o644)
			}

			finding := load(fs, "dir/test.yaml")

			if finding.Path != "dir/test.yaml" {
				t.Errorf("load(): the finding must keep the path to print, got %q", finding.Path)
			}

			if finding.Status != tc.wantFinding {
				t.Errorf("load(): got finding status %v, want %v", finding.Status, tc.wantFinding)
			}

			// Only a testsuite carries the content of the file.
			if hasData := finding.Data != nil; hasData != (tc.wantFinding == FindingLoaded) {
				t.Errorf("load(): the content of the file is set = %t, want it for a testsuite only", hasData)
			}

			if !strings.Contains(strings.Join(finding.Messages, "\n"), tc.wantMessages) {
				t.Errorf("load(): want a message containing %q, got %v", tc.wantMessages, finding.Messages)
			}
		})
	}
}

//go:fix inline
