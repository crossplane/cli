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

package validate

import (
	"context"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/spf13/afero"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/crossplane/cli/v2/apis/dev/v1alpha1"
)

func TestXpkgExtension(t *testing.T) {
	cases := map[string]struct {
		reason string
		dep    v1alpha1.XpkgDependency
		want   *unstructured.Unstructured
	}{
		"ProviderWithTag": {
			reason: "A provider dependency with an exact version should become a Provider extension with a tagged reference.",
			dep: v1alpha1.XpkgDependency{
				Kind:    "Provider",
				Package: "xpkg.crossplane.io/crossplane-contrib/provider-nop",
				Version: "v0.4.0",
			},
			want: &unstructured.Unstructured{Object: map[string]any{
				"apiVersion": "pkg.crossplane.io/v1",
				"kind":       "Provider",
				"spec": map[string]any{
					"package": "xpkg.crossplane.io/crossplane-contrib/provider-nop:v0.4.0",
				},
			}},
		},
		"FunctionWithDigest": {
			reason: "A digest version should be joined with '@'.",
			dep: v1alpha1.XpkgDependency{
				Kind:    "Function",
				Package: "xpkg.crossplane.io/crossplane-contrib/function-patch-and-transform",
				Version: "sha256:2875b593a7c36832592ccbd2ca9ba7cbaadd162b7d28b16ea86a270ff8ad8a16",
			},
			want: &unstructured.Unstructured{Object: map[string]any{
				"apiVersion": "pkg.crossplane.io/v1",
				"kind":       "Function",
				"spec": map[string]any{
					"package": "xpkg.crossplane.io/crossplane-contrib/function-patch-and-transform@sha256:2875b593a7c36832592ccbd2ca9ba7cbaadd162b7d28b16ea86a270ff8ad8a16",
				},
			}},
		},
		"ConstraintVersion": {
			reason: "A semver constraint should be joined like a tag; the validate cache resolves it.",
			dep: v1alpha1.XpkgDependency{
				Kind:    "Configuration",
				Package: "xpkg.crossplane.io/crossplane-contrib/configuration-aws-network",
				Version: ">=v0.0.0",
			},
			want: &unstructured.Unstructured{Object: map[string]any{
				"apiVersion": "pkg.crossplane.io/v1",
				"kind":       "Configuration",
				"spec": map[string]any{
					"package": "xpkg.crossplane.io/crossplane-contrib/configuration-aws-network:>=v0.0.0",
				},
			}},
		},
		"MissingKindDefaultsToConfiguration": {
			reason: "Without a kind the package should be treated as a Configuration so its transitive dependencies are resolved.",
			dep: v1alpha1.XpkgDependency{
				Package: "xpkg.crossplane.io/crossplane-contrib/provider-nop",
				Version: "v0.4.0",
			},
			want: &unstructured.Unstructured{Object: map[string]any{
				"apiVersion": "pkg.crossplane.io/v1",
				"kind":       "Configuration",
				"spec": map[string]any{
					"package": "xpkg.crossplane.io/crossplane-contrib/provider-nop:v0.4.0",
				},
			}},
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			got := xpkgExtension(tc.dep)
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("\n%s\nxpkgExtension(...): -want, +got:\n%s", tc.reason, diff)
			}
		})
	}
}

func TestProjectExtensions(t *testing.T) {
	crdYAML := `apiVersion: apiextensions.k8s.io/v1
kind: CustomResourceDefinition
metadata:
  name: appprojects.argoproj.io
spec:
  group: argoproj.io
  names:
    kind: AppProject
    listKind: AppProjectList
    plural: appprojects
    singular: appproject
  scope: Namespaced
  versions:
    - name: v1alpha1
      served: true
      storage: true
      schema:
        openAPIV3Schema:
          type: object
`

	projFS := afero.NewMemMapFs()
	if err := afero.WriteFile(projFS, "crds/appproject.yaml", []byte(crdYAML), 0o644); err != nil {
		t.Fatalf("cannot write CRD fixture: %v", err)
	}

	proj := &v1alpha1.Project{
		Spec: v1alpha1.ProjectSpec{
			Dependencies: []v1alpha1.Dependency{
				{
					Type: v1alpha1.DependencyTypeXpkg,
					Xpkg: &v1alpha1.XpkgDependency{
						Kind:    "Provider",
						Package: "xpkg.crossplane.io/crossplane-contrib/provider-nop",
						Version: "v0.4.0",
					},
				},
				{
					Type:  v1alpha1.DependencyTypeCRD,
					Local: &v1alpha1.LocalDependency{Path: "crds"},
				},
			},
		},
	}

	c := &Cmd{}
	got, err := c.projectExtensions(context.Background(), proj, projFS)
	if err != nil {
		t.Fatalf("projectExtensions(...): unexpected error: %v", err)
	}

	if len(got) != 2 {
		t.Fatalf("projectExtensions(...): want 2 extensions, got %d: %v", len(got), got)
	}

	if got[0].GetKind() != "Provider" {
		t.Errorf("projectExtensions(...): want first extension to be the xpkg Provider, got kind %q", got[0].GetKind())
	}
	if got[1].GetKind() != "CustomResourceDefinition" || got[1].GetName() != "appprojects.argoproj.io" {
		t.Errorf("projectExtensions(...): want second extension to be the local dependency's CRD, got %q/%q", got[1].GetKind(), got[1].GetName())
	}

	// The synthesized extensions must flow through PrepExtensions: the
	// provider becomes a package dependency and the CRD a schema.
	m := NewManager(t.TempDir(), afero.NewMemMapFs(), nil)
	if err := m.PrepExtensions(got); err != nil {
		t.Fatalf("PrepExtensions(...): unexpected error: %v", err)
	}
	if !m.deps["xpkg.crossplane.io/crossplane-contrib/provider-nop:v0.4.0"] {
		t.Errorf("PrepExtensions(...): want provider image in deps, got %v", m.deps)
	}
	if len(m.crds) != 1 || m.crds[0].Name != "appprojects.argoproj.io" {
		t.Errorf("PrepExtensions(...): want the local dependency's CRD to be loaded, got %v", m.crds)
	}
}
