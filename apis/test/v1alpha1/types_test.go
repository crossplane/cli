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

package v1alpha1

import (
	"encoding/json"
	"testing"

	"github.com/google/go-cmp/cmp"
)

// A test suite that is decoded and encoded again must be the same test suite: an
// input that is not set must not come back as an empty one, which does not have
// exactly one of raw or path.
func TestRoundTrip(t *testing.T) {
	cases := map[string]struct {
		reason string
		in     string
		into   func() any
	}{
		"CompositionTestRequiredInputs": {
			reason: "The optional inputs that are not set are not in the output, and neither is the raw of an input that has a path.",
			in:     `{"metadata":{},"spec":{"tests":[{"name":"a","inputs":{"xr":{"path":"xr.yaml"},"composition":{"path":"composition.yaml"}}}]}}`,
			into:   func() any { return &CompositionTest{} },
		},
		"CompositionTestAllInputs": {
			reason: "Each input, with a path or with raw, is the same after the round trip.",
			in: `{"metadata":{},"spec":{"tests":[{"name":"a","inputs":{` +
				`"xr":{"raw":{"apiVersion":"example.org/v1","kind":"XR"}},` +
				`"composition":{"path":"composition.yaml"},` +
				`"functions":{"path":"functions.yaml"},` +
				`"xrd":{"path":"xrd.yaml"},` +
				`"observedResources":{"raw":[{"apiVersion":"v1","kind":"ConfigMap"}]},` +
				`"requiredResources":{"path":"required"},` +
				`"requiredSchemas":"schemas",` +
				`"contextFiles":{"example.org/key":"context.json"},` +
				`"functionCredentials":{"path":"credentials.yaml"}}}]}}`,
			into: func() any { return &CompositionTest{} },
		},
		"OperationTestRequiredInputs": {
			reason: "The optional inputs that are not set are not in the output.",
			in:     `{"metadata":{},"spec":{"tests":[{"name":"a","inputs":{"operation":{"path":"operation.yaml"}}}]}}`,
			into:   func() any { return &OperationTest{} },
		},
		"OperationTestAllInputs": {
			reason: "Each input, with a path or with raw, is the same after the round trip.",
			in: `{"metadata":{},"spec":{"tests":[{"name":"a","inputs":{` +
				`"operation":{"raw":{"apiVersion":"ops.example.org/v1","kind":"Operation"}},` +
				`"functions":{"path":"functions.yaml"},` +
				`"requiredResources":{"raw":[{"apiVersion":"v1","kind":"ConfigMap"}]},` +
				`"watchedResource":{"path":"watched.yaml"},` +
				`"requiredSchemas":"schemas",` +
				`"contextFiles":{"example.org/key":"context.json"},` +
				`"functionCredentials":{"path":"credentials.yaml"}}}]}}`,
			into: func() any { return &OperationTest{} },
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			obj := tc.into()
			if err := json.Unmarshal([]byte(tc.in), obj); err != nil {
				t.Fatalf("cannot decode the test suite: %v", err)
			}

			out, err := json.Marshal(obj)
			if err != nil {
				t.Fatalf("cannot encode the test suite: %v", err)
			}

			var want, got any
			if err := json.Unmarshal([]byte(tc.in), &want); err != nil {
				t.Fatalf("bad input: %v", err)
			}

			if err := json.Unmarshal(out, &got); err != nil {
				t.Fatalf("bad output: %v", err)
			}

			if diff := cmp.Diff(want, got); diff != "" {
				t.Errorf("%s\nencoding the decoded test suite: -want, +got:\n%s", tc.reason, diff)
			}
		})
	}
}
