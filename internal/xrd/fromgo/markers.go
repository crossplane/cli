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

// Package fromgo generates Crossplane v2 CompositeResourceDefinitions (XRDs)
// from Go types annotated with kubebuilder markers. Standard kubebuilder
// markers drive the schema, names, scope, versions and metadata; a small set
// of +crossplane:xrd: markers covers the XRD-only fields that kubebuilder
// cannot express.
package fromgo

import (
	"sigs.k8s.io/controller-tools/pkg/markers"

	"github.com/crossplane/crossplane-runtime/v2/pkg/errors"
)

// AnnotationGeneratedFrom records the Go package a generated XRD was derived
// from, relative to the project root. It lets tooling find Go-derived XRDs
// and check them for drift without any project-file configuration.
const AnnotationGeneratedFrom = "xrd.crossplane.io/generated-from"

// Type-level markers for XRD fields that kubebuilder markers can't express.
const (
	markerDefaultCompositionRef          = "crossplane:xrd:defaultCompositionRef"
	markerEnforcedCompositionRef         = "crossplane:xrd:enforcedCompositionRef"
	markerDefaultCompositionUpdatePolicy = "crossplane:xrd:defaultCompositionUpdatePolicy"
)

// registerMarkers registers the +crossplane:xrd: markers, with help so they
// are self-describing like controller-tools' own markers.
func registerMarkers(reg *markers.Registry) error {
	help := map[string]string{
		markerDefaultCompositionRef:          "sets spec.defaultCompositionRef.name, the Composition used when a composite resource doesn't select one.",
		markerEnforcedCompositionRef:         "sets spec.enforcedCompositionRef.name, the Composition used by all composite resources of this kind.",
		markerDefaultCompositionUpdatePolicy: "sets spec.defaultCompositionUpdatePolicy to Automatic or Manual.",
	}

	for name, summary := range help {
		def, err := markers.MakeDefinition(name, markers.DescribesType, "")
		if err != nil {
			return errors.Wrapf(err, "failed to define marker %q", name)
		}
		if err := reg.Register(def); err != nil {
			return errors.Wrapf(err, "failed to register marker %q", name)
		}
		reg.AddHelp(def, markers.SimpleHelp("Crossplane", summary))
	}

	return nil
}

// markerValues holds the values of the +crossplane:xrd: markers found on one
// root kind.
type markerValues struct {
	defaultCompositionRef          string
	enforcedCompositionRef         string
	defaultCompositionUpdatePolicy string
}

// markerValuesFrom extracts the +crossplane:xrd: marker values from a type's
// collected markers.
func markerValuesFrom(set markers.MarkerValues) markerValues {
	get := func(name string) string {
		if v, ok := set.Get(name).(string); ok {
			return v
		}
		return ""
	}

	return markerValues{
		defaultCompositionRef:          get(markerDefaultCompositionRef),
		enforcedCompositionRef:         get(markerEnforcedCompositionRef),
		defaultCompositionUpdatePolicy: get(markerDefaultCompositionUpdatePolicy),
	}
}

// merge combines marker values found on different versions of the same kind.
// A value may be set on any subset of the versions, but two versions may not
// set different values.
func (m markerValues) merge(other markerValues, kind string) (markerValues, error) {
	out := m
	for _, f := range []struct {
		name string
		dst  *string
		src  string
	}{
		{markerDefaultCompositionRef, &out.defaultCompositionRef, other.defaultCompositionRef},
		{markerEnforcedCompositionRef, &out.enforcedCompositionRef, other.enforcedCompositionRef},
		{markerDefaultCompositionUpdatePolicy, &out.defaultCompositionUpdatePolicy, other.defaultCompositionUpdatePolicy},
	} {
		if f.src == "" {
			continue
		}
		if *f.dst != "" && *f.dst != f.src {
			return out, errors.Errorf("versions of kind %s disagree on +%s (%q vs %q); set the same value on every version", kind, f.name, *f.dst, f.src)
		}
		*f.dst = f.src
	}

	return out, nil
}
