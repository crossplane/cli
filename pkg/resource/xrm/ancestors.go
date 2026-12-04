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
	"context"

	v1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/crossplane/crossplane-runtime/v2/pkg/errors"
	"github.com/crossplane/crossplane-runtime/v2/pkg/resource/unstructured/composite"

	"github.com/crossplane/cli/v2/pkg/resource"
)

// maxAncestorDepth caps the climb towards the topmost ancestor, so that owner
// references forming a cycle, which Kubernetes does not prevent, cannot hang
// the trace.
const maxAncestorDepth = 16

// WithAncestors returns the given resource tree re-rooted at the resource's
// topmost ancestor: the chain of owners climbed through controller owner
// references (a composed resource is owned by its XR) and, at the top, the
// claim a legacy XR is bound to (through its claim reference). Each ancestor
// holds the next resource as its only child, so the result shows the path up
// without the ancestors' other children. A resource with no ancestors is
// returned as is; an ancestor that cannot be fetched, or whose UID no longer
// matches the owner reference, still tops the chain, carrying the error.
func WithAncestors(ctx context.Context, c client.Client, rm meta.RESTMapper, r *resource.Resource) *resource.Resource {
	cur := r
	for range maxAncestorDepth {
		ref := parentRef(&cur.Unstructured, rm)
		if ref == nil {
			break
		}

		parent := getParent(ctx, c, ref)
		parent.Children = []*resource.Resource{cur}
		cur = parent

		if parent.Error != nil {
			break
		}
	}

	return cur
}

// getParent fetches the parent the reference points at. An owner reference
// identifies its owner by UID, so when the reference carries one, a fetched
// object with another UID is a replacement reusing the owner's name, e.g.
// after the owner was deleted and recreated, not the owner itself. Rather
// than show the replacement as the ancestor, it is reported like an owner
// that cannot be fetched: a bare node carrying the error. A claim reference
// carries no UID, so claims are fetched by name alone.
func getParent(ctx context.Context, c client.Client, ref *v1.ObjectReference) *resource.Resource {
	parent := resource.GetResource(ctx, c, ref)
	if parent.Error != nil || ref.UID == "" || parent.Unstructured.GetUID() == ref.UID {
		return parent
	}

	gone := unstructured.Unstructured{}
	gone.SetGroupVersionKind(ref.GroupVersionKind())
	gone.SetName(ref.Name)
	gone.SetNamespace(ref.Namespace)

	return &resource.Resource{
		Unstructured: gone,
		Error:        errors.Errorf("owner UID mismatch: %s %q has UID %q, the owner reference expects %q", ref.Kind, ref.Name, parent.Unstructured.GetUID(), ref.UID),
	}
}

// parentRef returns the reference to the resource's parent: its controller
// owner, or the claim bound to it, or nil when it has neither. An owner
// reference does not carry a namespace, so a namespaced owner, per its REST
// mapping, is read from the child's namespace. An owner whose kind the mapper
// does not know cannot be fetched, so it ends the climb.
func parentRef(u *unstructured.Unstructured, rm meta.RESTMapper) *v1.ObjectReference {
	if owner := metav1.GetControllerOf(u); owner != nil {
		gv, err := schema.ParseGroupVersion(owner.APIVersion)
		if err != nil {
			return nil
		}

		mapping, err := rm.RESTMapping(schema.GroupKind{Group: gv.Group, Kind: owner.Kind}, gv.Version)
		if err != nil {
			return nil
		}

		ref := &v1.ObjectReference{APIVersion: owner.APIVersion, Kind: owner.Kind, Name: owner.Name, UID: owner.UID}
		if mapping.Scope.Name() == meta.RESTScopeNameNamespace {
			ref.Namespace = u.GetNamespace()
		}

		return ref
	}

	// A bound legacy XR has no owner reference to its claim, a namespaced
	// resource cannot own a cluster-scoped one, but it records the claim in
	// its claim reference. Modern XRs have no claims, so this is a no-op for
	// them.
	xr := composite.Unstructured{Schema: composite.SchemaLegacy, Unstructured: *u}
	if ref := xr.GetClaimReference(); ref != nil {
		return &v1.ObjectReference{APIVersion: ref.APIVersion, Kind: ref.Kind, Name: ref.Name, Namespace: ref.Namespace}
	}

	return nil
}
