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

// Package cluster embeds the manifests of the repository that the CLI needs at
// run time. They are generated from the Go types of the APIs; see generate.go.
package cluster

import (
	"embed"
	"slices"
	"strings"

	extv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"sigs.k8s.io/yaml"

	"github.com/crossplane/crossplane-runtime/v2/pkg/errors"
)

// testCRDsDir is where the CRDs of the test.crossplane.io API group are.
const testCRDsDir = "crds/test"

//go:embed crds/test/*.yaml
var fs embed.FS

// TestCRDs returns the CRDs of the test.crossplane.io API group, generated from
// the types in apis/test/v1alpha1.
func TestCRDs() ([]*extv1.CustomResourceDefinition, error) {
	entries, err := fs.ReadDir(testCRDsDir)
	if err != nil {
		return nil, errors.Wrap(err, "cannot read the embedded CRDs")
	}

	crds := make([]*extv1.CustomResourceDefinition, 0, len(entries))

	for _, e := range entries {
		b, err := fs.ReadFile(testCRDsDir + "/" + e.Name())
		if err != nil {
			return nil, errors.Wrapf(err, "cannot read the embedded CRD %q", e.Name())
		}

		crd := &extv1.CustomResourceDefinition{}
		if err := yaml.Unmarshal(b, crd); err != nil {
			return nil, errors.Wrapf(err, "cannot parse the embedded CRD %q", e.Name())
		}

		crds = append(crds, crd)
	}

	// By kind, so that the order does not depend on the files.
	slices.SortFunc(crds, func(a, b *extv1.CustomResourceDefinition) int {
		return strings.Compare(a.Spec.Names.Kind, b.Spec.Names.Kind)
	})

	return crds, nil
}
