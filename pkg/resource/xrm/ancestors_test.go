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

package xrm

import (
	"fmt"
	"testing"

	"github.com/google/go-cmp/cmp"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/crossplane/cli/v2/pkg/resource"
)

// buildObject returns an unstructured object of the given GVK, name and
// optional namespace.
func buildObject(apiVersion, kind, namespace, name string) *unstructured.Unstructured {
	u := &unstructured.Unstructured{}
	u.SetAPIVersion(apiVersion)
	u.SetKind(kind)
	u.SetNamespace(namespace)
	u.SetName(name)

	return u
}

// controlledBy sets the given owner as the object's controller owner
// reference, the way Crossplane links a composed resource to its XR. The uid
// may be empty for cases where the owner's identity doesn't matter.
func controlledBy(u *unstructured.Unstructured, apiVersion, kind, name string, uid types.UID) *unstructured.Unstructured {
	u.SetOwnerReferences([]metav1.OwnerReference{{
		APIVersion: apiVersion,
		Kind:       kind,
		Name:       name,
		UID:        uid,
		Controller: new(true),
	}})

	return u
}

// withUID sets the object's UID, which the fake client preserves.
func withUID(u *unstructured.Unstructured, uid types.UID) *unstructured.Unstructured {
	u.SetUID(uid)

	return u
}

// boundTo sets the given claim as the object's claim reference, the way the
// claim reconciler records it on a bound legacy XR.
func boundTo(u *unstructured.Unstructured, apiVersion, kind, namespace, name string) *unstructured.Unstructured {
	_ = unstructured.SetNestedMap(u.Object, map[string]any{
		"apiVersion": apiVersion,
		"kind":       kind,
		"namespace":  namespace,
		"name":       name,
	}, "spec", "claimRef")

	return u
}

// chain renders the single-child chain of ancestors down to the first node
// with more than one child, one Kind/name (namespace) [error] per node.
func chain(r *resource.Resource) []string {
	var out []string

	for ; r != nil; r = singleChild(r) {
		s := fmt.Sprintf("%s/%s", r.Unstructured.GetKind(), r.Unstructured.GetName())
		if ns := r.Unstructured.GetNamespace(); ns != "" {
			s += fmt.Sprintf(" (%s)", ns)
		}

		if r.Error != nil {
			s += " error"
		}

		out = append(out, s)
	}

	return out
}

func singleChild(r *resource.Resource) *resource.Resource {
	if len(r.Children) != 1 {
		return nil
	}

	return r.Children[0]
}

func TestWithAncestors(t *testing.T) {
	gvks := map[schema.GroupVersionKind]meta.RESTScope{
		{Group: "nop.example.org", Kind: "NopResource", Version: "v1alpha1"}: meta.RESTScopeRoot,
		{Group: "trace.example.org", Kind: "XNop", Version: "v1alpha1"}:      meta.RESTScopeRoot,
		{Group: "trace.example.org", Kind: "NopClaim", Version: "v1alpha1"}:  meta.RESTScopeNamespace,
		{Group: "modern.example.org", Kind: "Composed", Version: "v1"}:       meta.RESTScopeNamespace,
		{Group: "modern.example.org", Kind: "XModern", Version: "v1"}:        meta.RESTScopeNamespace,
	}

	s := runtime.NewScheme()
	rm := meta.NewDefaultRESTMapper(nil)

	for gvk, scope := range gvks {
		s.AddKnownTypeWithName(gvk, &unstructured.Unstructured{})
		s.AddKnownTypeWithName(gvk.GroupVersion().WithKind(gvk.Kind+"List"), &unstructured.UnstructuredList{})
		rm.Add(gvk, scope)
	}

	type args struct {
		objects []client.Object
		root    *resource.Resource
	}

	cases := map[string]struct {
		reason string
		args   args
		want   []string
	}{
		"NoAncestors": {
			reason: "A resource with no controller owner and no claim reference should be returned as is.",
			args: args{
				root: &resource.Resource{Unstructured: *buildObject("trace.example.org/v1alpha1", "XNop", "", "standalone")},
			},
			want: []string{"XNop/standalone"},
		},
		"OwnerChainAndClaim": {
			reason: "A composed resource should climb to its XR through the controller owner reference, matching the owner's UID, and on to the claim through the XR's claim reference.",
			args: args{
				objects: []client.Object{
					withUID(boundTo(buildObject("trace.example.org/v1alpha1", "XNop", "", "my-xr"),
						"trace.example.org/v1alpha1", "NopClaim", "my-ns", "my-claim"), "uid-my-xr"),
					buildObject("trace.example.org/v1alpha1", "NopClaim", "my-ns", "my-claim"),
				},
				root: &resource.Resource{Unstructured: *controlledBy(
					buildObject("nop.example.org/v1alpha1", "NopResource", "", "my-mr"),
					"trace.example.org/v1alpha1", "XNop", "my-xr", "uid-my-xr")},
			},
			want: []string{"NopClaim/my-claim (my-ns)", "XNop/my-xr", "NopResource/my-mr"},
		},
		"NamespacedOwner": {
			reason: "A namespaced owner, per its REST mapping, should be read from the child's namespace, which the owner reference does not carry.",
			args: args{
				objects: []client.Object{
					buildObject("modern.example.org/v1", "XModern", "my-ns", "my-xr"),
				},
				root: &resource.Resource{Unstructured: *controlledBy(
					buildObject("modern.example.org/v1", "Composed", "my-ns", "my-composed"),
					"modern.example.org/v1", "XModern", "my-xr", "")},
			},
			want: []string{"XModern/my-xr (my-ns)", "Composed/my-composed (my-ns)"},
		},
		"MissingOwner": {
			reason: "An owner that cannot be fetched should still top the chain, carrying the error.",
			args: args{
				root: &resource.Resource{Unstructured: *controlledBy(
					buildObject("modern.example.org/v1", "Composed", "my-ns", "my-composed"),
					"modern.example.org/v1", "XModern", "gone", "")},
			},
			want: []string{"XModern/gone (my-ns) error", "Composed/my-composed (my-ns)"},
		},
		"ReplacedOwner": {
			reason: "An object reusing a deleted owner's name is not the owner, which the owner reference identifies by UID, so it should top the chain as an unavailable ancestor, not impersonate it.",
			args: args{
				objects: []client.Object{
					withUID(buildObject("modern.example.org/v1", "XModern", "my-ns", "my-xr"), "uid-new"),
				},
				root: &resource.Resource{Unstructured: *controlledBy(
					buildObject("modern.example.org/v1", "Composed", "my-ns", "my-composed"),
					"modern.example.org/v1", "XModern", "my-xr", "uid-old")},
			},
			want: []string{"XModern/my-xr (my-ns) error", "Composed/my-composed (my-ns)"},
		},
		"UnknownOwnerKind": {
			reason: "An owner whose kind the mapper does not know cannot be fetched, so the climb should end at the resource itself.",
			args: args{
				root: &resource.Resource{Unstructured: *controlledBy(
					buildObject("nop.example.org/v1alpha1", "NopResource", "", "my-mr"),
					"unknown.example.org/v1", "Mystery", "who-knows", "")},
			},
			want: []string{"NopResource/my-mr"},
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			c := fake.NewClientBuilder().WithScheme(s).WithObjects(tc.args.objects...).Build()

			got := WithAncestors(t.Context(), c, rm, tc.args.root)

			if diff := cmp.Diff(tc.want, chain(got)); diff != "" {
				t.Errorf("\n%s\nWithAncestors(...): -want, +got:\n%s", tc.reason, diff)
			}
		})
	}
}

// TestWithAncestorsCycle ensures an owner reference cycle, which Kubernetes
// does not prevent, ends the climb instead of hanging it.
func TestWithAncestorsCycle(t *testing.T) {
	gvk := schema.GroupVersionKind{Group: "modern.example.org", Version: "v1", Kind: "XModern"}

	s := runtime.NewScheme()
	s.AddKnownTypeWithName(gvk, &unstructured.Unstructured{})
	s.AddKnownTypeWithName(gvk.GroupVersion().WithKind(gvk.Kind+"List"), &unstructured.UnstructuredList{})

	rm := meta.NewDefaultRESTMapper(nil)
	rm.Add(gvk, meta.RESTScopeNamespace)

	// Two XRs owning each other.
	a := controlledBy(buildObject("modern.example.org/v1", "XModern", "my-ns", "a"), "modern.example.org/v1", "XModern", "b", "")
	b := controlledBy(buildObject("modern.example.org/v1", "XModern", "my-ns", "b"), "modern.example.org/v1", "XModern", "a", "")

	c := fake.NewClientBuilder().WithScheme(s).WithObjects(a, b).Build()

	got := WithAncestors(t.Context(), c, rm, &resource.Resource{Unstructured: *a})

	if depth := len(chain(got)); depth != maxAncestorDepth+1 {
		t.Errorf("WithAncestors(...): cycle should stop at maxAncestorDepth ancestors, got a chain of %d", depth)
	}
}
