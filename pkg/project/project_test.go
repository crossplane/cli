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

package project

import (
	"bytes"
	"context"
	"testing"

	"github.com/spf13/afero"

	devv1alpha1 "github.com/crossplane/cli/v2/apis/dev/v1alpha1"
)

func TestDependencySchemasLocal(t *testing.T) {
	crd := []byte("apiVersion: apiextensions.k8s.io/v1\nkind: CustomResourceDefinition\nmetadata:\n  name: widgets.example.org\n")

	projFS := afero.NewMemMapFs()
	if err := afero.WriteFile(projFS, "crds/widget.yaml", crd, 0o644); err != nil {
		t.Fatalf("cannot write CRD fixture: %v", err)
	}

	proj := &devv1alpha1.Project{
		Spec: devv1alpha1.ProjectSpec{
			Dependencies: []devv1alpha1.Dependency{
				{
					Type:  devv1alpha1.DependencyTypeCRD,
					Local: &devv1alpha1.LocalDependency{Path: "crds"},
				},
			},
		},
	}

	// Without ProjFS local dependencies cannot be resolved and are skipped.
	set, err := DependencySchemas(context.Background(), proj, DependencySchemasOptions{})
	if err != nil {
		t.Fatalf("DependencySchemas(...): unexpected error: %v", err)
	}
	if len(set.CRDs) != 0 {
		t.Errorf("DependencySchemas(...): want local dependency skipped without ProjFS, got %d CRD filesystems", len(set.CRDs))
	}

	// With ProjFS the local dependency contributes its CRD filesystem.
	set, err = DependencySchemas(context.Background(), proj, DependencySchemasOptions{ProjFS: projFS})
	if err != nil {
		t.Fatalf("DependencySchemas(...): unexpected error: %v", err)
	}
	if len(set.CRDs) != 1 {
		t.Fatalf("DependencySchemas(...): want 1 CRD filesystem, got %d", len(set.CRDs))
	}

	got, err := afero.ReadFile(set.CRDs[0], "widget.yaml")
	if err != nil {
		t.Fatalf("cannot read CRD from dependency filesystem: %v", err)
	}
	if !bytes.Equal(got, crd) {
		t.Errorf("DependencySchemas(...): want CRD content %q, got %q", crd, got)
	}
}
