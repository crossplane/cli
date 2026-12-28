package crossplane

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	un "k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/crossplane/crossplane-runtime/v2/pkg/errors"
	ucomposite "github.com/crossplane/crossplane-runtime/v2/pkg/resource/unstructured/composite"
)

// The fields SelectComposition passes ByName, naming where the Composition name came from.
const (
	fieldEnforcedCompositionRef = "XRD enforcedCompositionRef"
	fieldCompositionRef         = "compositionRef"
	fieldDefaultCompositionRef  = "XRD defaultCompositionRef"
)

// CompositionLookup finds the Composition one of SelectComposition's steps picks, from the caller's
// own source of Compositions of the composite's type.
type CompositionLookup[C any] interface {
	// ByName returns the Composition called name. field names where the name came from: the XRD's
	// enforcedCompositionRef, the composite's compositionRef, or the XRD's defaultCompositionRef.
	ByName(ctx context.Context, name, field string) (C, error)
	// ByLabels returns the only Composition carrying every label sel selects, as LabelsSelect does.
	ByLabels(ctx context.Context, sel map[string]string) (C, error)
	// ByType returns the only Composition.
	ByType(ctx context.Context) (C, error)
	// Malformed returns the error for the composite's field, at subpath below it, not being typeName;
	// err is the read's error.
	Malformed(err error, typeName, field string, subpath ...string) error
}

// SelectionRefs are the Compositions an XRD names for its composites.
type SelectionRefs struct {
	// Enforced is spec.enforcedCompositionRef.name, if set.
	Enforced string
	// Default is spec.defaultCompositionRef.name, if set.
	Default string
}

// XRDSelectionRefs returns the Compositions xrd names for its composites. v1 and v2 XRDs both keep
// them under spec.
func XRDSelectionRefs(xrd *un.Unstructured) SelectionRefs {
	enforced, _, _ := un.NestedString(xrd.Object, "spec", "enforcedCompositionRef", "name")

	return SelectionRefs{Enforced: enforced, Default: XRDDefaultCompositionRef(xrd)}
}

// XRDDefaultCompositionRef returns the name in xrd's spec.defaultCompositionRef, if set. v1 and v2
// XRDs both keep it under spec.
func XRDDefaultCompositionRef(xrd *un.Unstructured) string {
	name, _, _ := un.NestedString(xrd.Object, "spec", "defaultCompositionRef", "name")
	return name
}

// HasCompositionSelector reports whether obj, a composite whose fields are at apiVersion's paths (see
// SelectionAPIVersion), has a compositionSelector that is not null, so that SelectComposition does not
// apply its XRD's defaultCompositionRef. One it cannot read counts, since SelectComposition fails on it.
func HasCompositionSelector(obj map[string]any, apiVersion string) bool {
	for _, path := range getCrossplaneRefPaths(apiVersion, "compositionSelector") {
		if s, _, err := un.NestedFieldNoCopy(obj, path...); err != nil || s != nil {
			return true
		}
	}

	return false
}

// SelectionAPIVersion returns the XRD apiVersion whose paths SelectComposition reads a composite of
// xrd at: v1's (spec only) for a LegacyCluster XRD, which a v1 XRD is, otherwise v2's (spec.crossplane,
// then spec). It goes by scope, as Crossplane does (see SchemaFromXRD), not by xrd's apiVersion.
func SelectionAPIVersion(xrd *un.Unstructured) string {
	if SchemaFromXRD(xrd) == ucomposite.SchemaLegacy {
		return CrossplaneAPIExtGroupV1
	}

	return CrossplaneAPIExtGroupV2
}

// LabelsSelect reports whether every label in sel is on labels with the same value, as a Kubernetes
// equality selector requires: a key with an empty value matches only a label that is present and
// empty, where LabelsMatch also matches an absent label.
func LabelsSelect(sel, labels map[string]string) bool {
	for k, v := range sel {
		if got, ok := labels[k]; !ok || got != v {
			return false
		}
	}

	return true
}

// SelectComposition returns the Composition Crossplane would select for res, in Crossplane's order:
// the XRD's enforcedCompositionRef, res's compositionRef, its compositionSelector's matchLabels (if it
// selects any), the XRD's defaultCompositionRef, then the only Composition of the type. A
// compositionSelector that is present but selects no labels skips the default, as Crossplane's does:
// Crossplane then picks any Composition of the type at random, which can't be previewed, so the only
// Composition of the type is used and several fail through l.ByType. A null compositionSelector is
// none. The first step that applies decides; its lookup's error is returned as is. res's fields are
// read at the paths xrdAPIVersion gives (see SelectionAPIVersion), matchLabels from the selector
// found, and one of the wrong type fails through l.Malformed before any later step is tried.
func SelectComposition[C any](ctx context.Context, res *un.Unstructured, xrdAPIVersion string, refs SelectionRefs, l CompositionLookup[C]) (C, error) {
	var zero C

	if refs.Enforced != "" {
		return l.ByName(ctx, refs.Enforced, fieldEnforcedCompositionRef)
	}

	ref, err := XRCompositionRef(res.Object, xrdAPIVersion)
	if err != nil {
		return zero, l.Malformed(err, "a string", "compositionRef", "name")
	}

	if ref != "" {
		return l.ByName(ctx, ref, fieldCompositionRef)
	}

	for _, path := range getCrossplaneRefPaths(xrdAPIVersion, "compositionSelector") {
		s, _, err := un.NestedFieldNoCopy(res.Object, path...)
		if err == nil && s == nil {
			continue
		}

		// The errors name the field at the path read and the type found there.
		if err != nil {
			return zero, l.Malformed(errors.Wrapf(err, "field %q is not an object", strings.Join(path, ".")), "an object", "compositionSelector")
		}

		if _, ok := s.(map[string]any); !ok {
			return zero, l.Malformed(errors.Errorf("field %q is not an object (found %T)", strings.Join(path, "."), s), "an object", "compositionSelector")
		}

		// Read matchLabels from the selector found, so they come from the same path.
		labelsPath := slices.Concat(path, []string{"matchLabels"})
		sel, _, err := un.NestedStringMap(res.Object, labelsPath...)
		if err != nil {
			// typeName names the first label that is not a string, so both callers' errors do.
			labels, _, _ := un.NestedFieldNoCopy(res.Object, labelsPath...)
			typeName := "an object of string labels" + NonStringLabel(labels)

			return zero, l.Malformed(errors.Errorf("field %q is not %s", strings.Join(labelsPath, "."), typeName), typeName, "compositionSelector", "matchLabels")
		}

		if len(sel) > 0 {
			return l.ByLabels(ctx, sel)
		}

		// Crossplane applies the default only to a composite with no selector at all.
		return l.ByType(ctx)
	}

	if refs.Default != "" {
		return l.ByName(ctx, refs.Default, fieldDefaultCompositionRef)
	}

	return l.ByType(ctx)
}

// NonStringLabel names the first label, in key order, of labels whose value is not a string, or
// returns "" when labels is not a map or has none.
func NonStringLabel(labels any) string {
	m, ok := labels.(map[string]any)
	if !ok {
		return ""
	}

	keys := slices.Sorted(maps.Keys(m))
	for _, k := range keys {
		if _, ok := m[k].(string); !ok {
			return fmt.Sprintf(": label %q is not a string (found %T)", k, m[k])
		}
	}

	return ""
}
