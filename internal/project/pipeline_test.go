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
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-containerregistry/pkg/name"
	"github.com/spf13/afero"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/yaml"

	"github.com/crossplane/crossplane-runtime/v2/pkg/xpkg"
	"github.com/crossplane/crossplane-runtime/v2/pkg/xpkg/parser"

	xpv1 "github.com/crossplane/crossplane/apis/v2/apiextensions/v1"
	xpv1alpha1 "github.com/crossplane/crossplane/apis/v2/ops/v1alpha1"
	xpmetav1 "github.com/crossplane/crossplane/apis/v2/pkg/meta/v1"
	xpkgv1 "github.com/crossplane/crossplane/apis/v2/pkg/v1"

	devv1alpha1 "github.com/crossplane/cli/v2/apis/dev/v1alpha1"
	"github.com/crossplane/cli/v2/internal/project/functions"
)

const testDigest = "sha256:0000000000000000000000000000000000000000000000000000000000000001"

func pipelineTestProject() *devv1alpha1.Project {
	proj := &devv1alpha1.Project{
		Name: "test-project",
		Spec: devv1alpha1.ProjectSpec{
			Repository: "xpkg.crossplane.io/example/test",
		},
	}
	proj.Default()
	return proj
}

func TestValidatePipelines(t *testing.T) {
	proj := pipelineTestProject()
	proj.Spec.Dependencies = []devv1alpha1.Dependency{
		{
			Type: devv1alpha1.DependencyTypeXpkg,
			Xpkg: &devv1alpha1.XpkgDependency{
				APIVersion: xpkgv1.SchemeGroupVersion.String(),
				Kind:       xpkgv1.FunctionKind,
				Package:    "xpkg.crossplane.io/crossplane-contrib/function-auto-ready",
				Version:    ">=v0.0.0",
			},
		},
		{
			Type: devv1alpha1.DependencyTypeXpkg,
			Xpkg: &devv1alpha1.XpkgDependency{
				APIVersion: xpkgv1.SchemeGroupVersion.String(),
				Kind:       xpkgv1.FunctionKind,
				Package:    "xpkg.crossplane.io/crossplane-contrib/function-api-only",
				Version:    ">=v0.0.0",
				APIOnly:    true,
			},
		},
	}
	fns := []devv1alpha1.Function{{Source: devv1alpha1.FunctionSourceDirectory, Directory: &devv1alpha1.FunctionDirectory{Name: "fn-one"}}}

	const (
		// In-cluster names of the functions built from the project's
		// repository (xpkg.crossplane.io/example/test_fn-one) and its
		// function-auto-ready dependency.
		embeddedFnName   = "example-testfn-one"
		dependencyFnName = "crossplane-contrib-function-auto-ready"
		externalOCIRef   = "xpkg.crossplane.io/crossplane-contrib/function-auto-ready@" + testDigest
	)

	cases := map[string]struct {
		reason   string
		obj      any
		disabled bool
		wantErr  string
	}{
		"EnabledWithPath": {
			reason: "A step may reference an embedded function by path.",
			obj:    pipelineTestComposition(xpv1.PipelineStep{Step: "one", Function: "./functions/fn-one"}),
		},
		"EnabledWithPathInCronOperation": {
			reason: "Steps in an operation template are validated too.",
			obj:    pipelineTestCronOperation(xpv1alpha1.PipelineStep{Step: "one", Function: "./functions/fn-one"}),
		},
		"EnabledWithUnknownPath": {
			reason:  "A step may not reference a path that isn't an embedded function.",
			obj:     pipelineTestOperation(xpv1alpha1.PipelineStep{Step: "one", Function: "./functions/fn-two"}),
			wantErr: `"./functions/fn-two" is not an embedded function`,
		},
		"EnabledWithExternalOCIRef": {
			reason: "A step may reference a function outside the project by OCI reference.",
			obj:    pipelineTestComposition(xpv1.PipelineStep{Step: "one", Function: externalOCIRef}),
		},
		"EnabledWithDependencyFunctionRef": {
			reason: "A step may reference a function dependency by name.",
			obj:    pipelineTestComposition(xpv1.PipelineStep{Step: "one", FunctionRef: &xpv1.FunctionReference{Name: dependencyFnName}}),
		},
		"EnabledWithEmbeddedFunctionRef": {
			reason:  "Embedded functions aren't installed by name when pipelines use OCI references.",
			obj:     pipelineTestComposition(xpv1.PipelineStep{Step: "one", FunctionRef: &xpv1.FunctionReference{Name: embeddedFnName}}),
			wantErr: `function "` + embeddedFnName + `" is not a project dependency`,
		},
		"DisabledWithPath": {
			reason:   "A step may not use the function field unless pipeline OCI references are enabled.",
			obj:      pipelineTestComposition(xpv1.PipelineStep{Step: "one", Function: "./functions/fn-one"}),
			disabled: true,
			wantErr:  "enablePipelineOCIReferences is not enabled",
		},
		"DisabledWithExternalOCIRef": {
			reason:   "A step may not use the function field unless pipeline OCI references are enabled.",
			obj:      pipelineTestOperation(xpv1alpha1.PipelineStep{Step: "one", Function: externalOCIRef}),
			disabled: true,
			wantErr:  "enablePipelineOCIReferences is not enabled",
		},
		"DisabledWithEmbeddedFunctionRef": {
			reason:   "A step may reference an embedded function by name.",
			obj:      pipelineTestComposition(xpv1.PipelineStep{Step: "one", FunctionRef: &xpv1.FunctionReference{Name: embeddedFnName}}),
			disabled: true,
		},
		"DisabledWithDependencyFunctionRef": {
			reason:   "A step may reference a function dependency by name.",
			obj:      pipelineTestOperation(xpv1alpha1.PipelineStep{Step: "one", FunctionRef: &xpv1alpha1.FunctionReference{Name: dependencyFnName}}),
			disabled: true,
		},
		"DisabledWithUnknownFunctionRef": {
			reason:   "A step may not reference a function that isn't a dependency.",
			obj:      pipelineTestComposition(xpv1.PipelineStep{Step: "one", FunctionRef: &xpv1.FunctionReference{Name: "function-unknown"}}),
			disabled: true,
			wantErr:  `function "function-unknown" is not a project dependency`,
		},
		"DisabledWithAPIOnlyDependencyFunctionRef": {
			reason:   "API-only dependencies aren't installed, so a step may not reference them.",
			obj:      pipelineTestComposition(xpv1.PipelineStep{Step: "one", FunctionRef: &xpv1.FunctionReference{Name: "crossplane-contrib-function-api-only"}}),
			disabled: true,
			wantErr:  `function "crossplane-contrib-function-api-only" is not a project dependency`,
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			fsys := afero.NewMemMapFs()
			writeObject(t, fsys, "/file.yaml", tc.obj)

			err := validatePipelineSteps(fsys, proj, fns, !tc.disabled)
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("%s\nvalidatePipelineSteps(): %v", tc.reason, err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("%s\nvalidatePipelineSteps() error = %v, want error containing %q", tc.reason, err, tc.wantErr)
			}
		})
	}
}

func TestRewritePipelines(t *testing.T) {
	proj := pipelineTestProject()
	fns := []devv1alpha1.Function{{Source: devv1alpha1.FunctionSourceDirectory, Directory: &devv1alpha1.FunctionDirectory{Name: "fn-one"}}}
	deps := []xpmetav1.Dependency{{Package: new(EmbeddedFunctionRepository(proj, "fn-one")), Version: testDigest}}
	ref := EmbeddedFunctionRepository(proj, "fn-one") + "@" + testDigest
	externalRef := "xpkg.crossplane.io/crossplane-contrib/function-auto-ready@" + testDigest

	cases := map[string]struct {
		obj  any
		want []string
	}{
		"Composition": {
			obj: pipelineTestComposition(
				xpv1.PipelineStep{Step: "one", Function: "./functions/fn-one"},
				xpv1.PipelineStep{Step: "external", Function: externalRef},
				xpv1.PipelineStep{Step: "by-ref", FunctionRef: &xpv1.FunctionReference{Name: "function-auto-ready"}},
			),
			want: []string{ref, externalRef, ""},
		},
		"CronOperation": {
			obj:  pipelineTestCronOperation(xpv1alpha1.PipelineStep{Step: "one", Function: "./functions/fn-one"}),
			want: []string{ref},
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			fsys := afero.NewMemMapFs()
			writeObject(t, fsys, "/file.yaml", tc.obj)

			if err := rewritePipelines(fsys, proj, fns, deps); err != nil {
				t.Fatalf("rewritePipelines(): %v", err)
			}

			u := readUnstructured(t, fsys, "/file.yaml")
			steps, _, err := unstructured.NestedSlice(u.Object, pipelineFields[u.GroupVersionKind()]...)
			if err != nil {
				t.Fatal(err)
			}
			got := make([]string, 0, len(steps))
			for _, s := range steps {
				fn, _, _ := unstructured.NestedString(s.(map[string]any), "function")
				got = append(got, fn)
			}
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("step functions (-want +got):\n%s", diff)
			}
		})
	}
}

func pipelineTestComposition(steps ...xpv1.PipelineStep) *xpv1.Composition {
	return &xpv1.Composition{
		APIVersion: xpv1.SchemeGroupVersion.String(),
		Kind:       xpv1.CompositionKind,
		Name:       "comp",
		Spec: xpv1.CompositionSpec{
			Mode:     xpv1.CompositionModePipeline,
			Pipeline: steps,
		},
	}
}

func pipelineTestOperation(steps ...xpv1alpha1.PipelineStep) *xpv1alpha1.Operation {
	return &xpv1alpha1.Operation{
		APIVersion: xpv1alpha1.SchemeGroupVersion.String(),
		Kind:       xpv1alpha1.OperationKind,
		Name:       "op",
		Spec: xpv1alpha1.OperationSpec{
			Mode:     xpv1alpha1.OperationModePipeline,
			Pipeline: steps,
		},
	}
}

func pipelineTestCronOperation(steps ...xpv1alpha1.PipelineStep) *xpv1alpha1.CronOperation {
	return &xpv1alpha1.CronOperation{
		APIVersion: xpv1alpha1.SchemeGroupVersion.String(),
		Kind:       xpv1alpha1.CronOperationKind,
		Name:       "cron",
		Spec: xpv1alpha1.CronOperationSpec{
			Schedule: "* * * * *",
			OperationTemplate: xpv1alpha1.OperationTemplate{
				Spec: xpv1alpha1.OperationSpec{
					Mode:     xpv1alpha1.OperationModePipeline,
					Pipeline: steps,
				},
			},
		},
	}
}

func writeObject(t *testing.T, fsys afero.Fs, p string, obj any) {
	t.Helper()
	bs, err := yaml.Marshal(obj)
	if err != nil {
		t.Fatal(err)
	}
	if err := afero.WriteFile(fsys, p, bs, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestBuilderPipelineOCIReferences(t *testing.T) {
	t.Parallel()

	compWithPath := `apiVersion: apiextensions.crossplane.io/v1
kind: Composition
metadata:
  name: xdb
spec:
  compositeTypeRef:
    apiVersion: acme.example.com/v1alpha1
    kind: XDatabase
  mode: Pipeline
  pipeline:
  - step: one
    function: ./functions/fn-one
`

	projFS := afero.NewMemMapFs()
	writeProject(t, projFS, map[string]string{
		"db.yaml":      xrdYAML("acme.example.com", "xdatabases", "xdatabase", "XDatabase"),
		"db-comp.yaml": compWithPath,
	}, []string{"fn-one"})
	proj := pipelineTestProject()

	b := NewBuilder(
		BuildWithFunctionIdentifier(functions.FakeIdentifier),
		BuildWithPipelineOCIReferences(true),
	)
	imgMap, digests, err := b.Build(t.Context(), proj, projFS)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}

	repo, err := name.NewRepository(proj.Spec.Repository + "_fn-one")
	if err != nil {
		t.Fatal(err)
	}
	wantRef := digests[xpkg.ToDNSLabel(repo.RepositoryStr())]
	if wantRef.DigestStr() == "" {
		t.Fatalf("no digest for fn-one in %v", digests)
	}

	cfg, comps := readConfigurationPackage(t, imgMap, proj)
	if len(cfg.Spec.DependsOn) != 0 {
		t.Errorf("Configuration dependsOn = %v, want no embedded function dependencies", cfg.Spec.DependsOn)
	}
	if diff := cmp.Diff(PipelineOCIReferencesMinCrossplaneVersion, cfg.Spec.Crossplane.Version); diff != "" {
		t.Errorf("Configuration crossplane version (-want +got):\n%s", diff)
	}
	if len(comps) != 1 {
		t.Fatalf("got %d compositions, want 1", len(comps))
	}
	if diff := cmp.Diff(wantRef.Name(), comps[0].Spec.Pipeline[0].Function); diff != "" {
		t.Errorf("composition step function (-want +got):\n%s", diff)
	}
}

func readUnstructured(t *testing.T, fsys afero.Fs, p string) *unstructured.Unstructured {
	t.Helper()
	bs, err := afero.ReadFile(fsys, p)
	if err != nil {
		t.Fatal(err)
	}
	u := &unstructured.Unstructured{}
	if err := yaml.Unmarshal(bs, &u.Object); err != nil {
		t.Fatal(err)
	}
	return u
}

// readConfigurationPackage parses the built configuration package and returns
// its Configuration metadata and Compositions.
func readConfigurationPackage(t *testing.T, imgMap ImageTagMap, proj *devv1alpha1.Project) (*xpmetav1.Configuration, []*xpv1.Composition) {
	t.Helper()

	tag, err := constructTag(proj.Spec.Repository, ConfigurationTag)
	if err != nil {
		t.Fatal(err)
	}
	img, ok := imgMap[tag]
	if !ok {
		t.Fatalf("configuration image not found; tags=%v", tagsOf(imgMap))
	}

	metaScheme, err := xpkg.BuildMetaScheme()
	if err != nil {
		t.Fatal(err)
	}
	objScheme, err := xpkg.BuildObjectScheme()
	if err != nil {
		t.Fatal(err)
	}

	rc, err := xpkg.ExtractPackageYAML(img)
	if err != nil {
		t.Fatal(err)
	}
	pkg, err := parser.New(metaScheme, objScheme).Parse(t.Context(), rc)
	if err != nil {
		t.Fatal(err)
	}

	meta := pkg.GetMeta()
	if len(meta) != 1 {
		t.Fatalf("got %d package metadata objects, want 1", len(meta))
	}
	cfg, ok := meta[0].(*xpmetav1.Configuration)
	if !ok {
		t.Fatalf("package metadata is %T, want *Configuration", meta[0])
	}

	var comps []*xpv1.Composition
	for _, o := range pkg.GetObjects() {
		if c, ok := o.(*xpv1.Composition); ok {
			comps = append(comps, c)
		}
	}
	return cfg, comps
}
