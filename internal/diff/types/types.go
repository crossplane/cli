/*
Copyright 2025 The Crossplane Authors.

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

// Package types defines shared type definitions and interfaces used across the crossplane-diff application.
package types

import (
	"cmp"
	"context"
	"maps"
	"slices"

	corev1 "k8s.io/api/core/v1"
	un "k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	k8stypes "k8s.io/apimachinery/pkg/types"

	apiextensionsv1 "github.com/crossplane/crossplane/apis/v2/apiextensions/v1"

	dt "github.com/crossplane/cli/v2/internal/diff/result"
	"github.com/crossplane/cli/v2/internal/health"
	"github.com/crossplane/cli/v2/internal/objref"
)

// Verb is a Kubernetes API verb, as it appears in a SelfSubjectAccessReview's
// resourceAttributes. See kubernetes.AccessChecker.
//
// It is a named string rather than a validated enum on purpose, and there is
// nothing upstream to adopt: authorizationv1.ResourceAttributes.Verb is a plain
// string, and the only verb constant in k8s.io/api is rbac's VerbAll ("*").
// That is because the verb space is genuinely open — subresources, plus
// escalate, bind, impersonate, use, and whatever an aggregated API server
// defines — so this type deliberately does not restrict the value.
//
// What it buys is narrow but real. AccessChecker.Can takes a namespace and a
// verb adjacently; while both were plain strings, transposing them compiled
// cleanly and asked the apiserver "may I 'create' in namespace 'create'?",
// which comes back denied and would then be reported as a permission
// limitation — the exact false degradation that authorization check exists to
// prevent. Distinct types make that transposition a compile error. Note it does
// NOT prevent an empty verb, since an untyped "" converts implicitly; that is
// left to tests rather than a runtime guard, there being two call sites and both
// passing a constant below.
//
// It lives in this leaf package rather than beside AccessChecker because
// testutils must name it to implement the mock, and testutils cannot import
// client/kubernetes — that package's tests are internal (package kubernetes)
// and import testutils, so the edge would close a cycle. Same reason
// result is a leaf package. Do not "tidy" this back next to the interface.
type Verb string

const (
	// VerbCreate authorizes a dry-run create, for resources that do not yet exist.
	VerbCreate Verb = "create"

	// VerbPatch authorizes a dry-run server-side apply against a resource that
	// already exists.
	VerbPatch Verb = "patch"
)

// CompositionProvider resolves the composition a composite is rendered against, and the
// CompositionRevision that composition comes from.
type CompositionProvider func(ctx context.Context, res *un.Unstructured) (ResolvedComposition, error)

// ResolvedComposition is what a CompositionProvider resolves for one composite.
type ResolvedComposition struct {
	// Composition is the composition to render the composite against.
	Composition *apiextensionsv1.Composition

	// RevisionName is the name of the CompositionRevision Composition comes from. Crossplane's composite
	// reconciler writes the revision it selects to the composite's compositionRevisionRef before it
	// composes, so the composite is rendered with its ref set to this name, and a template reading the
	// revision name sees the revision that rendered it (#536). Empty means unknown, for example a
	// composition with no revisions yet. The composite then keeps the ref it has; a name is never made up.
	RevisionName string
}

// ValidatedInput is one input an input validator hands back for rendering: the resource, and the error
// that rejected it before rendering, if any. Lives here (not in diffprocessor, beside the InputValidator
// interface that returns it) so the validator's mock in cmd/diff/testutils can name it without an import
// cycle.
type ValidatedInput struct {
	Resource *un.Unstructured
	Err      error // non-nil if rejected before rendering
}

// FindCompositesOptions narrows what CompositionClient.FindComposites returns.
// Lives here (not in the crossplane client package) so test mocks in cmd/diff/testutils
// can implement the interface without creating an import cycle with cmd/diff/client/crossplane.
type FindCompositesOptions struct {
	// Namespace scopes default discovery to a single namespace. Empty = all namespaces.
	// Ignored when Refs is non-empty (refs carry their own namespace).
	Namespace string
	// Refs limits the result to specific user-named composites. When non-empty, a ref is included
	// in the result only if (a) the named resource exists at the ref's [namespace/]name and (b) it
	// references the supplied composition. Refs that don't satisfy both are silently omitted; the
	// caller derives "unmatched" from the diff between input refs and returned objects.
	Refs []k8stypes.NamespacedName
}

// CredentialFetchResult reports the outcome of fetching a composition's function-credential secrets
// from the cluster. Lives here for the same reason as FindCompositesOptions: so test mocks in
// cmd/diff/testutils can implement CredentialClient without an import cycle.
//
// Absent secrets are reported rather than warned about at the point of discovery, because whether an
// absent secret is a problem depends on something the client cannot see: the caller may have supplied
// it via --function-credentials. Only the caller, after merging its own credentials in, can tell which
// shortfalls actually remain.
type CredentialFetchResult struct {
	// Secrets are the credential secrets successfully read from the cluster, in pipeline order.
	Secrets []corev1.Secret

	// Absent identifies the credential secrets a pipeline step references that do not exist on the
	// cluster, in pipeline order and deduplicated. A NotFound is the only fetch failure recorded here;
	// every other failure is returned as an error, because it leaves the credential state unknown
	// rather than known-empty.
	Absent []k8stypes.NamespacedName
}

// RenderedResources records what the render of a composite, and the renders of the XRs nested beneath
// it, produced: what removal detection and input validation need to know about them. The zero value is
// empty and ready to use. Lives here (not in diffprocessor, beside the DiffCalculator interface that
// returns it) so the calculator's mock in cmd/diff/testutils can name it without an import cycle.
//
// It holds the rendered resources under two identities, because the two consumers mean different things
// by "the same resource":
//
//   - Kubernetes identity, as a diff key: the object a rendering would be applied to. Input validation
//     compares it across inputs, since two inputs reaching one object conflict whatever composed them.
//   - Crossplane identity: the composition resource name (the crossplane.io/composition-resource-name
//     annotation), which is unique only within the composite that desired it. Crossplane's garbage
//     collector deletes a resource a composite composed exactly when the composite no longer desires a
//     resource of that name, whatever API version or object the desired one would be applied as, so
//     removal detection asks this one.
//
// It also holds, by diff key, the diff of each unchanged rendering the calculator did not keep among
// the diffs it returns, so input validation sees every rendering whether or not equal diffs are kept.
//
// Finally it holds, for health reporting, the health of the live objects the render already fetched,
// classified as they are recorded so the objects themselves are not retained: the composite's own, and
// by diff key that of every composed resource observed beneath it, with the nested composite that
// directly composes each.
type RenderedResources struct {
	keys      map[objref.Ref]bool
	desired   map[string]map[string]bool // composite identity -> composition resource names it desired
	unchanged map[objref.Ref]*dt.ResourceDiff
	composite *dt.ResourceHealth
	composed  map[objref.Ref]dt.ResourceHealth
}

// SetComposite records the cluster object of the composite rendered: the XR itself or, for a claim, its
// backing XR. A nil object, for a composite the cluster does not have yet, records nothing.
func (r *RenderedResources) SetComposite(live *un.Unstructured) {
	if live == nil {
		return
	}

	h := resourceHealth(live)
	r.composite = &h
}

// AddObserved records a composed resource's cluster copy, which the composite rendered composes
// directly. A resource recorded twice keeps its first record.
func (r *RenderedResources) AddObserved(res *un.Unstructured) {
	r.addComposed(resourceHealth(res))
}

func (r *RenderedResources) addComposed(h dt.ResourceHealth) {
	key := objref.RefOf(h.APIVersion, h.Kind, h.Namespace, h.Name)
	if _, ok := r.composed[key]; ok {
		return
	}

	if r.composed == nil {
		r.composed = make(map[objref.Ref]dt.ResourceHealth)
	}

	r.composed[key] = h
}

// Health returns the health SetComposite and AddObserved recorded, and Merge carried.
func (r *RenderedResources) Health() dt.CompositeHealth {
	var h dt.CompositeHealth
	if r.composite != nil {
		h.XR = r.composite.Health
	}

	for _, key := range slices.SortedFunc(maps.Keys(r.composed), func(a, b objref.Ref) int { return cmp.Compare(a.DiffKey(), b.DiffKey()) }) {
		h.Composed = append(h.Composed, r.composed[key])
	}

	return h
}

func resourceHealth(u *un.Unstructured) dt.ResourceHealth {
	return dt.ResourceHealth{
		APIVersion: u.GetAPIVersion(),
		Kind:       u.GetKind(),
		Name:       u.GetName(),
		Namespace:  u.GetNamespace(),
		Health:     health.Of(u),
	}
}

// AddUnchanged records the diff of an unchanged rendering that is not among the returned diffs.
func (r *RenderedResources) AddUnchanged(key objref.Ref, d *dt.ResourceDiff) {
	if r.unchanged == nil {
		r.unchanged = make(map[objref.Ref]*dt.ResourceDiff)
	}

	r.unchanged[key] = d
}

// Unchanged returns, by diff key, the diffs AddUnchanged recorded. The caller must not modify it.
func (r *RenderedResources) Unchanged() map[objref.Ref]*dt.ResourceDiff {
	return r.unchanged
}

// AddKey records the diff key of a rendered composed resource, changed or not.
func (r *RenderedResources) AddKey(key objref.Ref) {
	if r.keys == nil {
		r.keys = make(map[objref.Ref]bool)
	}

	r.keys[key] = true
}

// AddDesired records that the render of the composite with the given identity desired a composed resource
// under compositionResourceName. The identity is the composite's version-independent one (group, kind,
// namespace and name), so that what a removal check derives from the composite's cluster copy matches it.
func (r *RenderedResources) AddDesired(composite, compositionResourceName string) {
	if r.desired == nil {
		r.desired = make(map[string]map[string]bool)
	}

	if r.desired[composite] == nil {
		r.desired[composite] = make(map[string]bool)
	}

	r.desired[composite][compositionResourceName] = true
}

// Merge adds everything other records to r.
func (r *RenderedResources) Merge(other RenderedResources) {
	for key := range other.keys {
		r.AddKey(key)
	}

	for composite, names := range other.desired {
		for name := range names {
			r.AddDesired(composite, name)
		}
	}

	for key, d := range other.unchanged {
		r.AddUnchanged(key, d)
	}

	// What other's composite composed directly, it composed via that composite; and the composite
	// itself is composed by r's, which records it already when it observed it (but not when the
	// composite was found by name instead).
	for _, h := range other.composed {
		if h.Via == nil && other.composite != nil {
			via := other.composite.ObjectReference
			h.Via = &via
		}

		r.addComposed(h)
	}

	if other.composite != nil {
		r.addComposed(*other.composite)
	}
}

// Keys returns the diff keys of every rendered composed resource. The caller must not modify it.
func (r *RenderedResources) Keys() map[objref.Ref]bool {
	return r.keys
}

// Desires reports whether the render of the composite with the given identity desired a composed resource
// under compositionResourceName. A composite that was not rendered desires nothing.
func (r *RenderedResources) Desires(composite, compositionResourceName string) bool {
	return r.desired[composite][compositionResourceName]
}
