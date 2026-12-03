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

package xpkg

import (
	"fmt"
	"slices"

	"github.com/spf13/afero"
	apiextv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	apiextv1beta1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1beta1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/yaml"

	"github.com/crossplane/crossplane-runtime/v2/pkg/errors"
	"github.com/crossplane/crossplane-runtime/v2/pkg/xpkg/parser"

	xrdv1 "github.com/crossplane/crossplane/apis/v2/apiextensions/v1"
	xrdv2 "github.com/crossplane/crossplane/apis/v2/apiextensions/v2"

	"github.com/crossplane/cli/v2/internal/crd"
)

// CRDFilesystem writes each CRD object in the package to a separate
// YAML file in an in-memory filesystem. Files are named
// <plural>.<group>.yaml so the schema generator sees per-CRD inputs.
// CompositeResourceDefinitions (XRDs) are converted to the
// CustomResourceDefinition(s) Crossplane derives from them - the composite
// resource CRD, and the claim CRD if the XRD offers one. Any other object in
// the package is skipped.
func CRDFilesystem(pkg *parser.Package) (afero.Fs, error) {
	fs := afero.NewMemMapFs()
	for _, obj := range pkg.GetObjects() {
		docs, err := crdDocuments(obj)
		if err != nil {
			return nil, err
		}
		for name, o := range docs {
			bs, err := yaml.Marshal(o)
			if err != nil {
				return nil, errors.Wrapf(err, "cannot marshal CRD %s", name)
			}
			if err := afero.WriteFile(fs, name, bs, 0o644); err != nil {
				return nil, errors.Wrapf(err, "cannot write CRD %s", name)
			}
		}
	}
	return fs, nil
}

// crdDocuments returns the CRD documents obj represents, keyed by the file
// name to write each one under: itself, if it's already a
// CustomResourceDefinition, or the CRD(s) Crossplane derives from it, if
// it's a CompositeResourceDefinition. It returns no documents (and no
// error) for any other kind of object.
func crdDocuments(obj runtime.Object) (map[string]runtime.Object, error) {
	switch c := obj.(type) {
	case *apiextv1.CustomResourceDefinition:
		return map[string]runtime.Object{crdFilename(c.Spec.Names.Plural, c.Spec.Group): c}, nil
	case *apiextv1beta1.CustomResourceDefinition:
		return map[string]runtime.Object{crdFilename(c.Spec.Names.Plural, c.Spec.Group): c}, nil
	case *xrdv1.CompositeResourceDefinition:
		return xrdCRDDocuments(c)
	case *xrdv2.CompositeResourceDefinition:
		v1XRD, err := convertXRDv2ToV1(c)
		if err != nil {
			return nil, errors.Wrapf(err, "cannot convert XRD %s", c.GetName())
		}
		return xrdCRDDocuments(v1XRD)
	default:
		return nil, nil
	}
}

// xrdCRDDocuments derives the CustomResourceDefinition(s) Crossplane
// generates for an XRD via crd.FromXRD, keyed by the file to write each one
// under.
func xrdCRDDocuments(xrd *xrdv1.CompositeResourceDefinition) (map[string]runtime.Object, error) {
	xr, claim, err := crd.FromXRD(xrd)
	if err != nil {
		return nil, err
	}
	docs := map[string]runtime.Object{crdFilename(xr.Spec.Names.Plural, xr.Spec.Group): xr}
	if claim != nil {
		docs[crdFilename(claim.Spec.Names.Plural, claim.Spec.Group)] = claim
	}
	return docs, nil
}

// convertXRDv2ToV1 converts an apiextensions.crossplane.io/v2 XRD to the v1
// shape xcrd.ForCompositeResource requires. The v2 spec is a same-named-field
// subset of the v1 spec (v2 dropped claim support), so a YAML round trip is a
// safe, lossless-for-this-purpose conversion - the same technique used
// elsewhere in this repo (cmd/crossplane/xrd/convert.go, validate/manager.go)
// to interpret an XRD payload against the v1 struct.
func convertXRDv2ToV1(xrd *xrdv2.CompositeResourceDefinition) (*xrdv1.CompositeResourceDefinition, error) {
	bs, err := yaml.Marshal(xrd)
	if err != nil {
		return nil, errors.Wrap(err, "cannot marshal v2 XRD")
	}
	v1XRD := &xrdv1.CompositeResourceDefinition{}
	if err := yaml.Unmarshal(bs, v1XRD); err != nil {
		return nil, errors.Wrap(err, "cannot unmarshal v2 XRD as v1")
	}
	return v1XRD, nil
}

// CategoryManaged is the CRD category every managed resource kind carries.
const CategoryManaged = "managed"

func crdFilename(plural, group string) string {
	return fmt.Sprintf("%s.%s.yaml", plural, group)
}

// ManagedGroupKinds returns the group and kind of every managed resource
// CustomResourceDefinition in the package: those in the managed category, which
// Crossplane providers declare on every managed resource CRD (upjet generates
// it). XRDs, other objects and
// CRDs outside the category (ProviderConfig, ProviderConfigUsage, ...) are
// skipped: a provider's diff server plans only its managed resources.
func ManagedGroupKinds(pkg *parser.Package) []schema.GroupKind {
	var gks []schema.GroupKind
	for _, obj := range pkg.GetObjects() {
		switch c := obj.(type) {
		case *apiextv1.CustomResourceDefinition:
			if slices.Contains(c.Spec.Names.Categories, CategoryManaged) {
				gks = append(gks, schema.GroupKind{Group: c.Spec.Group, Kind: c.Spec.Names.Kind})
			}
		case *apiextv1beta1.CustomResourceDefinition:
			if slices.Contains(c.Spec.Names.Categories, CategoryManaged) {
				gks = append(gks, schema.GroupKind{Group: c.Spec.Group, Kind: c.Spec.Names.Kind})
			}
		}
	}
	return gks
}
