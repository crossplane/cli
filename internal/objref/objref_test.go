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

package objref

import (
	"testing"

	"github.com/google/go-cmp/cmp"
)

type displayCase struct {
	reason string
	ref    Ref
	want   string
}

func runDisplay(t *testing.T, cases map[string]displayCase, f func(Ref) string) {
	t.Helper()
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			if diff := cmp.Diff(tc.want, f(tc.ref)); diff != "" {
				t.Errorf("\n%s\n-want, +got:\n%s", tc.reason, diff)
			}
		})
	}
}

func TestKey(t *testing.T) {
	got := RefOf("example.org/v1", "XR", "ns", "name").Key()
	if diff := cmp.Diff(KeyOf("example.org/v2", "XR", "ns", "name"), got); diff != "" {
		t.Errorf("Key should ignore the version, as KeyOf does.\n-want, +got:\n%s", diff)
	}
}

func TestDiffKey(t *testing.T) {
	runDisplay(t, map[string]displayCase{
		"Namespaced":  {"A namespaced object joins all four fields.", RefOf("example.org/v1", "XR", "ns", "name"), "example.org/v1/XR/ns/name"},
		"CoreGroup":   {"A core object's apiVersion has no group.", RefOf("v1", "ConfigMap", "ns", "cm"), "v1/ConfigMap/ns/cm"},
		"NoNamespace": {"An empty namespace leaves a double slash.", RefOf("example.org/v1", "XR", "", "name"), "example.org/v1/XR//name"},
		"NoName":      {"An empty name leaves a trailing slash.", RefOf("example.org/v1", "XR", "ns", ""), "example.org/v1/XR/ns/"},
	}, Ref.DiffKey)
}

func TestKindGroupName(t *testing.T) {
	runDisplay(t, map[string]displayCase{
		"Namespaced":  {"A namespaced object prints ns/name.", RefOf("example.org/v1", "XNetwork", "prod", "network"), "XNetwork.example.org prod/network"},
		"CoreGroup":   {"The core group leaves a bare dot.", RefOf("v1", "ConfigMap", "", "cm"), "ConfigMap. cm"},
		"NoNamespace": {"An empty namespace prints only the name.", RefOf("example.org/v1", "XNetwork", "", "network"), "XNetwork.example.org network"},
		"NoName":      {"An empty name leaves a trailing slash after the namespace.", RefOf("example.org/v1", "XNetwork", "prod", ""), "XNetwork.example.org prod/"},
	}, Ref.KindGroupName)
}

func TestKindNamespacedName(t *testing.T) {
	runDisplay(t, map[string]displayCase{
		"Namespaced":  {"A namespaced object prints Kind/ns/name.", RefOf("example.org/v1", "XR", "ns", "name"), "XR/ns/name"},
		"CoreGroup":   {"The group is left out.", RefOf("v1", "ConfigMap", "ns", "cm"), "ConfigMap/ns/cm"},
		"NoNamespace": {"An empty namespace falls back to Kind/name.", RefOf("example.org/v1", "XR", "", "name"), "XR/name"},
		"NoName":      {"An empty name leaves a trailing slash.", RefOf("example.org/v1", "XR", "ns", ""), "XR/ns/"},
	}, Ref.KindNamespacedName)
}

func TestKindName(t *testing.T) {
	runDisplay(t, map[string]displayCase{
		"Namespaced":  {"The namespace is left out.", RefOf("example.org/v1", "XR", "ns", "name"), "XR/name"},
		"CoreGroup":   {"The group is left out.", RefOf("v1", "ConfigMap", "", "cm"), "ConfigMap/cm"},
		"NoNamespace": {"An empty namespace changes nothing.", RefOf("example.org/v1", "XR", "", "name"), "XR/name"},
		"NoName":      {"An empty name leaves a trailing slash.", RefOf("example.org/v1", "XR", "", ""), "XR/"},
	}, Ref.KindName)
}

func TestAPIVersionKindName(t *testing.T) {
	runDisplay(t, map[string]displayCase{
		"Namespaced":  {"A namespaced object prints ns/name.", RefOf("example.org/v1", "XR", "ns", "name"), "example.org/v1/XR ns/name"},
		"CoreGroup":   {"A core object's apiVersion has no group.", RefOf("v1", "ConfigMap", "ns", "cm"), "v1/ConfigMap ns/cm"},
		"NoNamespace": {"An empty namespace prints only the name.", RefOf("example.org/v1", "XR", "", "name"), "example.org/v1/XR name"},
		"NoName":      {"An empty name prints only apiVersion/Kind, even with a namespace.", RefOf("example.org/v1", "XR", "ns", ""), "example.org/v1/XR"},
	}, Ref.APIVersionKindName)
}
