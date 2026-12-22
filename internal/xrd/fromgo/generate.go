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

package fromgo

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"golang.org/x/tools/go/packages"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-tools/pkg/crd"
	crdmarkers "sigs.k8s.io/controller-tools/pkg/crd/markers"
	"sigs.k8s.io/controller-tools/pkg/loader"
	"sigs.k8s.io/controller-tools/pkg/markers"

	"github.com/crossplane/crossplane-runtime/v2/pkg/errors"

	xpv1 "github.com/crossplane/crossplane/apis/v2/apiextensions/v1"
	xpv2 "github.com/crossplane/crossplane/apis/v2/apiextensions/v2"

	internalcrd "github.com/crossplane/cli/v2/internal/crd"
)

// GenerateForDir generates one XRD per root kind found in the Go package at
// dir, which may be anywhere inside a Go module. With recursive set, the
// package and all packages below it are loaded.
func GenerateForDir(dir string, recursive bool) ([]*xpv2.CompositeResourceDefinition, []string, error) {
	info, err := os.Stat(dir)
	if err != nil {
		return nil, nil, errors.Wrapf(err, "cannot read Go package directory %q", dir)
	}
	if !info.IsDir() {
		return nil, nil, errors.Errorf("%q is not a directory; --from go takes a Go package directory", dir)
	}

	moduleDir, err := findModuleRoot(dir)
	if err != nil {
		return nil, nil, err
	}

	rel, err := filepath.Rel(moduleDir, dir)
	if err != nil {
		return nil, nil, errors.Wrapf(err, "failed to make %q relative to its module root %q", dir, moduleDir)
	}

	pattern := "."
	if rel != "." {
		pattern = "./" + filepath.ToSlash(rel)
	}
	if recursive {
		pattern += "/..."
	}

	return Generate(moduleDir, pattern)
}

// Generate loads the Go packages matching the given patterns, relative to the
// directory holding the module's go.mod, and generates one v2 XRD per root
// kind found (types embedding both metav1.TypeMeta and metav1.ObjectMeta).
// It returns the XRDs sorted by name, plus warnings for schema fields that
// were dropped because Crossplane injects them itself.
func Generate(moduleDir string, patterns ...string) ([]*xpv2.CompositeResourceDefinition, []string, error) {
	roots, err := loader.LoadRootsWithConfig(&packages.Config{Dir: moduleDir}, patterns...)
	if err != nil {
		return nil, nil, errors.Wrap(err, "failed to load Go packages")
	}
	if len(roots) == 0 {
		return nil, nil, errors.Errorf("no Go packages found for %q in %q", strings.Join(patterns, " "), moduleDir)
	}

	reg := &markers.Registry{}
	if err := crdmarkers.Register(reg); err != nil {
		return nil, nil, errors.Wrap(err, "failed to register kubebuilder markers")
	}
	if err := registerMarkers(reg); err != nil {
		return nil, nil, err
	}

	parser := &crd.Parser{
		Collector: &markers.Collector{Registry: reg},
		Checker: &loader.TypeChecker{
			NodeFilters: []loader.NodeFilter{crd.Generator{}.CheckFilter()},
		},
	}
	crd.AddKnownTypes(parser)
	for _, root := range roots {
		parser.NeedPackage(root)
	}

	metav1Pkg := crd.FindMetav1(roots)
	if metav1Pkg == nil {
		return nil, nil, errors.Errorf("no package loaded from %q imports k8s.io/apimachinery/pkg/apis/meta/v1; found no Kubernetes types to generate XRDs from", strings.Join(patterns, " "))
	}

	// FindKubeKinds returns the kinds sorted, so output order is deterministic.
	kinds := crd.FindKubeKinds(parser, metav1Pkg)
	if len(kinds) == 0 {
		return nil, nil, errors.Errorf("found no root kinds (types embedding metav1.TypeMeta and metav1.ObjectMeta) in %q", strings.Join(patterns, " "))
	}

	for _, gk := range kinds {
		parser.NeedCRDFor(gk, nil)
	}

	if err := loadErrors(roots); err != nil {
		return nil, nil, err
	}

	xrds := make([]*xpv2.CompositeResourceDefinition, 0, len(kinds))
	var warnings []string
	for _, gk := range kinds {
		crdRaw := parser.CustomResourceDefinitions[gk]

		mv, err := markerValuesFor(parser, gk)
		if err != nil {
			return nil, nil, err
		}

		xrd, warns, err := toXRD(&crdRaw, mv)
		if err != nil {
			return nil, nil, err
		}
		warnings = append(warnings, warns...)

		if err := validateXRD(xrd); err != nil {
			return nil, nil, err
		}

		xrds = append(xrds, xrd)
	}

	sort.Slice(xrds, func(i, j int) bool { return xrds[i].Name < xrds[j].Name })

	return xrds, warnings, nil
}

// findModuleRoot walks up from dir to the directory holding the go.mod the
// package belongs to. Go functions in a project often have their own module,
// so this is not necessarily the project root.
func findModuleRoot(dir string) (string, error) {
	current := dir
	for {
		if info, err := os.Stat(filepath.Join(current, "go.mod")); err == nil && !info.IsDir() {
			return current, nil
		}
		parent := filepath.Dir(current)
		if parent == current {
			return "", errors.Errorf("no go.mod found in %q or any parent directory", dir)
		}
		current = parent
	}
}

// loadErrors surfaces errors recorded on the loaded package graph as one
// error. Like controller-gen, type errors are skipped: the type checker only
// follows references relevant to CRD generation, so packages outside that
// set can report spurious type errors. Problems that affect generation are
// recorded by the schema generator with other error kinds.
func loadErrors(roots []*loader.Package) error {
	raw := make([]*packages.Package, len(roots))
	for i, root := range roots {
		raw[i] = root.Package
	}

	var msgs []string
	packages.Visit(raw, nil, func(pkg *packages.Package) {
		for _, err := range pkg.Errors {
			if err.Kind == packages.TypeError {
				continue
			}
			msgs = append(msgs, err.Error())
		}
	})

	if len(msgs) == 0 {
		return nil
	}

	return errors.Errorf("failed to load Go packages; run `go mod download` or `go build` in the module to diagnose:\n%s", strings.Join(msgs, "\n"))
}

// markerValuesFor collects the +crossplane:xrd: marker values from every
// version of the given kind, failing when two versions set different values.
func markerValuesFor(parser *crd.Parser, gk schema.GroupKind) (markerValues, error) {
	type versioned struct {
		version string
		values  markerValues
	}

	var found []versioned
	for pkg, gv := range parser.GroupVersions {
		if gv.Group != gk.Group {
			continue
		}
		info, ok := parser.Types[crd.TypeIdent{Package: pkg, Name: gk.Kind}]
		if !ok {
			continue
		}
		found = append(found, versioned{version: gv.Version, values: markerValuesFrom(info.Markers)})
	}

	// Sort by version so conflicts are reported deterministically.
	sort.Slice(found, func(i, j int) bool { return found[i].version < found[j].version })

	var merged markerValues
	var err error
	for _, f := range found {
		merged, err = merged.merge(f.values, gk.Kind)
		if err != nil {
			return merged, err
		}
	}

	return merged, nil
}

// validateXRD checks that the XRD produces a usable composite resource CRD,
// using the same conversion Crossplane itself applies.
func validateXRD(xrd *xpv2.CompositeResourceDefinition) error {
	data, err := json.Marshal(xrd)
	if err != nil {
		return errors.Wrapf(err, "failed to marshal generated XRD %q", xrd.Name)
	}

	// The v1 and v2 XRD specs share their wire format for everything a v2 XRD
	// can hold, so converting through JSON is lossless here. The same
	// unmarshalling path is used for XRDs read from disk elsewhere in the CLI.
	var v1xrd xpv1.CompositeResourceDefinition
	if err := json.Unmarshal(data, &v1xrd); err != nil {
		return errors.Wrapf(err, "failed to convert generated XRD %q for validation", xrd.Name)
	}

	if _, _, err := internalcrd.FromXRD(&v1xrd); err != nil {
		return errors.Wrapf(err, "generated XRD %q has an unusable schema", xrd.Name)
	}

	return nil
}
