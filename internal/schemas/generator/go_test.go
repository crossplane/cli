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

package generator

import (
	"embed"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"
	"github.com/spf13/afero"
	"golang.org/x/mod/modfile"
	"k8s.io/kube-openapi/pkg/spec3"
	"k8s.io/kube-openapi/pkg/validation/spec"
)

//go:embed testdata/*.yaml
var testdataFS embed.FS

// assertValidTypeDecls fails the test if the given parsed Go file declares the
// same type twice or declares a self-referential alias (`type X = X`), both of
// which don't compile but slip through syntax-only parsing.
func assertValidTypeDecls(t *testing.T, f *ast.File, path string) {
	t.Helper()

	seen := make(map[string]bool)
	for _, decl := range f.Decls {
		gd, ok := decl.(*ast.GenDecl)
		if !ok || gd.Tok != token.TYPE {
			continue
		}
		for _, s := range gd.Specs {
			ts, ok := s.(*ast.TypeSpec)
			if !ok {
				continue
			}
			if seen[ts.Name.Name] {
				t.Errorf("duplicate type %s declared in %s", ts.Name.Name, path)
			}
			seen[ts.Name.Name] = true

			if ident, ok := ts.Type.(*ast.Ident); ok && ident.Name == ts.Name.Name {
				t.Errorf("self-referential type %s in %s", ts.Name.Name, path)
			}
		}
	}
}

func TestGenerateFromCRDGo(t *testing.T) {
	inputFS := afero.NewBasePathFs(afero.FromIOFS{FS: testdataFS}, "testdata")
	schemaFS, err := goGenerator{}.GenerateFromCRD(t.Context(), inputFS, nil)
	if err != nil {
		t.Fatal(err)
	}

	expectedFiles := []string{
		"models/go.mod",
		"models/io/k8s/meta/v1/meta.go",
		"models/co/acme/platform/v1alpha1/accountscaffold.go",
		"models/co/acme/platform/v1alpha1/xaccountscaffold.go",
		"models/io/upbound/azure/web/v1beta1/linuxfunctionapp.go",
		"models/io/cilium/v2/ciliumclusterwidenetworkpolicy.go",
		"models/com/example/v1/widget.go",
	}

	files := token.NewFileSet()
	for _, path := range expectedFiles {
		exists, err := afero.Exists(schemaFS, path)
		if err != nil {
			t.Fatal(err)
		}
		if !exists {
			t.Fatalf("expected model file %s does not exist", path)
		}

		contents, err := afero.ReadFile(schemaFS, path)
		if err != nil {
			t.Fatal(err)
		}

		switch filepath.Ext(path) {
		case ".go":
			f, err := parser.ParseFile(files, path, contents, parser.ParseComments)
			if err != nil {
				t.Fatal(err)
			}
			expectedPackage := filepath.Base(filepath.Dir(path))
			if diff := cmp.Diff(expectedPackage, f.Name.Name); diff != "" {
				t.Errorf("package name (-want +got):\n%s", diff)
			}
			assertValidTypeDecls(t, f, path)

		case ".mod":
			mod, err := modfile.Parse(path, contents, nil)
			if err != nil {
				t.Fatal(err)
			}
			if diff := cmp.Diff("dev.crossplane.io/models", mod.Module.Mod.Path); diff != "" {
				t.Errorf("module path (-want +got):\n%s", diff)
			}
		}
	}
}

// TestGenerateFromCRDGoRequiredObjectFields verifies the feature gate: only
// with it enabled does a required object-typed property (spec.parameters,
// mirroring a provider's spec.forProvider) generate as a non-pointer value
// with no `omitempty`, so its zero value marshals as `{}` and satisfies the
// CRD's required-key check. Disabled (the default) keeps this generator's
// all-pointer/all-optional convention instead — this is a breaking change for
// any consumer constructing such a field as a pointer or nil-checking it, so
// it must not apply without opting in. Either way, a sibling optional object
// (spec.compositionRef) and a required scalar (parameters.name) are
// unaffected.
func TestGenerateFromCRDGoRequiredObjectFields(t *testing.T) {
	cases := map[string]struct {
		args   bool
		want   goStructField
		reason string
	}{
		"Enabled": {
			args:   true,
			want:   goStructField{typ: "AccountScaffoldSpecParameters", tag: `json:"parameters"`},
			reason: "a required object-typed property generates as a non-pointer value with no omitempty",
		},
		"DisabledByDefault": {
			args:   false,
			want:   goStructField{typ: "*AccountScaffoldSpecParameters", tag: `json:"parameters,omitempty"`},
			reason: "with the feature off, the default pointer/omitempty shape is unchanged",
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			inputFS := afero.NewBasePathFs(afero.FromIOFS{FS: testdataFS}, "testdata")
			schemaFS, err := goGenerator{requiredObjectFields: tc.args}.GenerateFromCRD(t.Context(), inputFS, nil)
			if err != nil {
				t.Fatal(err)
			}

			contents, err := afero.ReadFile(schemaFS, "models/co/acme/platform/v1alpha1/accountscaffold.go")
			if err != nil {
				t.Fatal(err)
			}

			fset := token.NewFileSet()
			f, err := parser.ParseFile(fset, "", contents, parser.ParseComments)
			if err != nil {
				t.Fatalf("failed to parse generated source: %v\n%s", err, contents)
			}

			fields := goStructFields(t, f, "AccountScaffoldSpec")
			if got := fields["Parameters"]; got != tc.want {
				t.Errorf("AccountScaffoldSpec.Parameters = %+v, want %+v (%s)", got, tc.want, tc.reason)
			}
			if got := fields["CompositionRef"]; got.typ != "*AccountScaffoldSpecCompositionRef" || got.tag != `json:"compositionRef,omitempty"` {
				t.Errorf("AccountScaffoldSpec.CompositionRef = %+v, want its pointer/omitempty shape unchanged", got)
			}

			paramFields := goStructFields(t, f, "AccountScaffoldSpecParameters")
			if got := paramFields["Name"]; got.typ != "*string" || got.tag != `json:"name,omitempty"` {
				t.Errorf("AccountScaffoldSpecParameters.Name = %+v, want its pointer/omitempty shape unchanged even though it's required", got)
			}
		})
	}
}

// TestIsStructShapedProperty covers the shapes filterRequiredObjectFields
// relies on to decide whether a required property may keep its
// required-ness: named properties (with or without also allowing additional
// properties, since oapi-codegen generates a struct either way), a map-only
// object, a $ref/single-element-allOf wrapper with no sibling properties that
// must be resolved against schemas before its shape can be judged (the form
// Kubernetes' own OpenAPI uses for a required nested object, e.g.
// ResourceSlice.spec), a ref to a k8s API machinery type that generates in a
// separate package, and every other $ref/allOf shape — a multi-element
// allOf, or any $ref/allOf alongside sibling inline properties — which is
// excluded because oapi-codegen v2.8 merges those into an anonymous struct
// this generator's accessors/DeepCopy code can't recognize.
func TestIsStructShapedProperty(t *testing.T) {
	schemas := map[string]*spec.Schema{
		"pkg.Struct": {SchemaProps: spec.SchemaProps{
			Properties: map[string]spec.Schema{"name": {}},
		}},
	}

	cases := map[string]struct {
		args   spec.Schema
		want   bool
		reason string
	}{
		"NamedPropertiesOnly": {
			args: spec.Schema{SchemaProps: spec.SchemaProps{
				Properties: map[string]spec.Schema{"name": {}},
			}},
			want:   true,
			reason: "oapi-codegen generates a Go struct for named properties",
		},
		"AdditionalPropertiesOnly": {
			args: spec.Schema{SchemaProps: spec.SchemaProps{
				AdditionalProperties: &spec.SchemaOrBool{Allows: true},
			}},
			want:   false,
			reason: "a map-only object generates as a Go map, not a struct",
		},
		"NamedPropertiesAndAdditionalProperties": {
			args: spec.Schema{SchemaProps: spec.SchemaProps{
				Properties:           map[string]spec.Schema{"index": {}},
				AdditionalProperties: &spec.SchemaOrBool{Allows: true},
			}},
			want:   true,
			reason: "oapi-codegen still generates a struct, plus an AdditionalProperties map field, once named properties are present",
		},
		"ScalarOrArray": {
			args: spec.Schema{SchemaProps: spec.SchemaProps{
				Type: spec.StringOrArray{"string"},
			}},
			want:   false,
			reason: "a scalar has no named properties to become a struct field",
		},
		"DirectRef": {
			args: spec.Schema{SchemaProps: spec.SchemaProps{
				Ref: spec.MustCreateRef("#/components/schemas/pkg.Struct"),
			}},
			want:   true,
			reason: "a direct $ref must be resolved to what it points to",
		},
		"SingleAllOfRef": {
			args: spec.Schema{SchemaProps: spec.SchemaProps{
				AllOf: []spec.Schema{{
					Ref: spec.MustCreateRef("#/components/schemas/pkg.Struct"),
				}},
				Default: map[string]any{},
			}},
			want:   true,
			reason: "Kubernetes wraps a required object ref in a single-element allOf to attach a description/default alongside it",
		},
		"UnresolvedRef": {
			args: spec.Schema{SchemaProps: spec.SchemaProps{
				Ref: spec.MustCreateRef("#/components/schemas/DoesNotExist"),
			}},
			want:   false,
			reason: "an unresolved reference must not be assumed struct-shaped",
		},
		"K8sSharedTypeRef": {
			args: spec.Schema{SchemaProps: spec.SchemaProps{
				AllOf: []spec.Schema{{
					Ref: spec.MustCreateRef("#/components/schemas/io.k8s.apimachinery.pkg.apis.meta.v1.LabelSelector"),
				}},
			}},
			want:   false,
			reason: "a ref to a k8s API machinery type becomes a cross-package value; accessors and DeepCopy only special-case a locally declared struct, so it must stay a pointer",
		},
		"MultiElementAllOf": {
			args: spec.Schema{SchemaProps: spec.SchemaProps{
				AllOf: []spec.Schema{
					{Ref: spec.MustCreateRef("#/components/schemas/pkg.Struct")},
					{Required: []string{"name"}},
				},
			}},
			want:   false,
			reason: "oapi-codegen merges a multi-element allOf into an anonymous inline struct, not a reference to a named local type; this generator's accessors/DeepCopy code can't recognize that shape, so it must stay excluded (and thus a pointer) even though a member resolves to a struct",
		},
		"MultiElementAllOfWithInlineProperties": {
			args: spec.Schema{SchemaProps: spec.SchemaProps{
				Properties: map[string]spec.Schema{"name": {}},
				AllOf: []spec.Schema{
					{Required: []string{"name"}},
					{Required: []string{"other"}},
				},
			}},
			want:   false,
			reason: "inline properties alongside any allOf, even validation-only members, merge into an anonymous inline struct, not a named local type",
		},
		"SingleAllOfRefWithInlineProperties": {
			args: spec.Schema{SchemaProps: spec.SchemaProps{
				Properties: map[string]spec.Schema{"extra": {}},
				AllOf: []spec.Schema{
					{Ref: spec.MustCreateRef("#/components/schemas/pkg.Struct")},
				},
			}},
			want:   false,
			reason: "a single allOf $ref member alongside sibling inline properties also merges into an anonymous inline struct, unlike the same $ref with no sibling properties",
		},
		"DirectRefWithInlineProperties": {
			args: spec.Schema{SchemaProps: spec.SchemaProps{
				Ref:        spec.MustCreateRef("#/components/schemas/pkg.Struct"),
				Properties: map[string]spec.Schema{"extra": {}},
			}},
			want:   false,
			reason: "a direct $ref alongside sibling inline properties is excluded conservatively, matching the allOf-with-siblings case",
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			if got := isStructShapedProperty(tc.args, schemas); got != tc.want {
				t.Errorf("isStructShapedProperty() = %v, want %v (%s)", got, tc.want, tc.reason)
			}
		})
	}
}

// goStructField is a struct field's rendered type and raw tag text.
type goStructField struct {
	typ string
	tag string
}

// goStructFields returns typeName's fields by name, for asserting on their
// exact type and tag.
func goStructFields(t *testing.T, f *ast.File, typeName string) map[string]goStructField {
	t.Helper()
	fset := token.NewFileSet()
	for _, decl := range f.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok || gen.Tok != token.TYPE {
			continue
		}
		for _, spec := range gen.Specs {
			ts, ok := spec.(*ast.TypeSpec)
			if !ok || ts.Name.Name != typeName {
				continue
			}
			st, ok := ts.Type.(*ast.StructType)
			if !ok {
				continue
			}
			out := map[string]goStructField{}
			for _, field := range st.Fields.List {
				var typ strings.Builder
				if err := format.Node(&typ, fset, field.Type); err != nil {
					t.Fatalf("failed to render field type: %v", err)
				}
				tag := ""
				if field.Tag != nil {
					tag = strings.Trim(field.Tag.Value, "`")
				}
				for _, name := range field.Names {
					out[name.Name] = goStructField{typ: typ.String(), tag: tag}
				}
			}
			return out
		}
	}
	t.Fatalf("type %s not found in generated source", typeName)
	return nil
}

// TestGenerateFromCRDGoScaleSubresource ensures CRDs with a scale subresource
// generate a model for the resource itself and don't pull the autoscaling/v1
// Scale schemas into the generated models. crd.ToOpenAPI drops the scale
// subresource before building the OpenAPI spec, so no shared autoscaling
// package must appear in the CRD flow.
func TestGenerateFromCRDGoScaleSubresource(t *testing.T) {
	inputFS := afero.NewBasePathFs(afero.FromIOFS{FS: testdataFS}, "testdata")
	schemaFS, err := goGenerator{}.GenerateFromCRD(t.Context(), inputFS, nil)
	if err != nil {
		t.Fatal(err)
	}

	contents, err := afero.ReadFile(schemaFS, "models/com/example/v1/widget.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(contents), "type Widget struct") {
		t.Error("generated code doesn't define Widget")
	}

	exists, err := afero.Exists(schemaFS, "models/io/k8s/autoscaling/v1/autoscaling.go")
	if err != nil {
		t.Fatal(err)
	}
	if exists {
		t.Error("scale subresource leaked the autoscaling/v1 Scale schemas into the generated models")
	}
}

// TestGenerateFromCRDGoValidationOnlyCombinators ensures we can generate
// models for CRDs that use anyOf/oneOf purely for validation (e.g. Cilium's
// "exactly one of endpointSelector and nodeSelector must be set"). Kubernetes
// structural schemas allow only `required` constraints and empty property
// schemas inside these junctors, but oapi-codegen would generate a union
// member type per variant, and a schema with both anyOf and oneOf produces
// colliding type names (two <TypeName>0). We strip such combinators; typed
// ones like x-kubernetes-int-or-string's anyOf must be kept.
func TestGenerateFromCRDGoValidationOnlyCombinators(t *testing.T) {
	inputFS := afero.NewBasePathFs(afero.FromIOFS{FS: testdataFS}, "testdata")
	schemaFS, err := goGenerator{}.GenerateFromCRD(t.Context(), inputFS, nil)
	if err != nil {
		t.Fatal(err)
	}

	contents, err := afero.ReadFile(schemaFS, "models/io/cilium/v2/ciliumclusterwidenetworkpolicy.go")
	if err != nil {
		t.Fatal(err)
	}
	code := string(contents)

	// The fields referenced by the validation-only combinators must still be
	// generated from the schema's regular properties.
	for _, field := range []string{"EndpointSelector", "NodeSelector", "Ingress", "Egress"} {
		if !strings.Contains(code, field) {
			t.Errorf("generated code missing field %s", field)
		}
	}

	// No union types must be generated for the validation-only combinators on
	// the spec schema.
	if strings.Contains(code, "type IoCiliumV2CiliumClusterwideNetworkPolicySpec0") {
		t.Error("generated code contains a union type for a validation-only combinator")
	}

	// Typed anyOf variants (x-kubernetes-int-or-string) must still generate
	// union member types.
	if !strings.Contains(code, "IoCiliumV2CiliumClusterwideNetworkPolicySpecEgressIcmpsFieldsType0") {
		t.Error("generated code is missing the int-or-string union member type")
	}
}

// TestGenerateFromCRDGoIntegerEnums ensures integer enums get one constant per
// value, named after the enum type. Without names, oapi-codegen collapses every
// value into a single Empty constant, which drops values from Valid() and
// redeclares Empty when two kinds in the same package have integer enums.
func TestGenerateFromCRDGoIntegerEnums(t *testing.T) {
	inputFS := afero.NewBasePathFs(afero.FromIOFS{FS: testdataFS}, "testdata")
	schemaFS, err := goGenerator{}.GenerateFromCRD(t.Context(), inputFS, nil)
	if err != nil {
		t.Fatal(err)
	}

	want := map[string][]string{
		"SubnetSpecSize": {
			"SubnetSpecSizeN8", "SubnetSpecSizeN16", "SubnetSpecSizeN32", "SubnetSpecSizeN64",
			"SubnetSpecSizeN128", "SubnetSpecSizeN256", "SubnetSpecSizeN512",
		},
		"VirtualNetworkSpecPriority": {
			"VirtualNetworkSpecPriorityMinus1", "VirtualNetworkSpecPriorityN0", "VirtualNetworkSpecPriorityN1",
		},
	}

	files := token.NewFileSet()
	got := make(map[string][]string)
	declared := make(map[string]string)
	for _, kind := range []string{"subnet", "virtualnetwork"} {
		path := "models/com/example/network/v1alpha1/" + kind + ".go"
		contents, err := afero.ReadFile(schemaFS, path)
		if err != nil {
			t.Fatal(err)
		}
		f, err := parser.ParseFile(files, path, contents, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, decl := range f.Decls {
			gd, ok := decl.(*ast.GenDecl)
			if !ok || gd.Tok != token.CONST {
				continue
			}
			for _, s := range gd.Specs {
				vs, ok := s.(*ast.ValueSpec)
				if !ok {
					continue
				}
				for _, name := range vs.Names {
					if other, ok := declared[name.Name]; ok {
						t.Errorf("constant %s declared in both %s and %s", name.Name, other, path)
					}
					declared[name.Name] = path

					if typ, ok := vs.Type.(*ast.Ident); ok && want[typ.Name] != nil {
						got[typ.Name] = append(got[typ.Name], name.Name)
					}
				}
			}
		}
	}

	if diff := cmp.Diff(want, got, cmpopts.SortSlices(func(a, b string) bool { return a < b })); diff != "" {
		t.Errorf("enum constants (-want +got):\n%s", diff)
	}
}

// TestGenerateFromOpenAPIGoSharedK8sPackages ensures models generated for
// real k8s API groups don't overwrite the shared k8s packages:
//
//   - The resource.k8s.io group (dynamic resource allocation, GA in k8s 1.34)
//     reverses to the same io/k8s/resource/v1 path as the shared apimachinery
//     Quantity package. It used to clobber it, leaving a package that imported
//     itself and creating a core/v1 -> resource/v1 -> core/v1 import cycle.
//     It now lives at io/k8s/api/resource instead.
//   - GVK groups whose schemas are all shared k8s package schemas (e.g.
//     autoscaling/v1's Scale) used to generate an empty file over the shared
//     package. They're skipped now.
func TestGenerateFromOpenAPIGoSharedK8sPackages(t *testing.T) {
	inputFS := afero.NewBasePathFs(afero.FromIOFS{FS: testdataJSONFS}, "testdata")
	schemaFS, err := goGenerator{}.GenerateFromOpenAPI(t.Context(), inputFS, nil)
	if err != nil {
		t.Fatal(err)
	}

	// The shared apimachinery resource package must define Quantity and must
	// not import itself.
	contents, err := afero.ReadFile(schemaFS, "models/io/k8s/resource/v1/resource.go")
	if err != nil {
		t.Fatal(err)
	}
	shared := string(contents)
	if !strings.Contains(shared, "type Quantity struct") {
		t.Error("shared resource package no longer defines Quantity")
	}
	if strings.Contains(shared, "type Quantity = Quantity") {
		t.Error("shared resource package contains a self-referential Quantity alias")
	}
	if strings.Contains(shared, `"dev.crossplane.io/models/io/k8s/resource/v1"`) {
		t.Error("shared resource package imports itself")
	}

	// The resource.k8s.io group models live at io/k8s/api/resource and
	// reference Quantity from the shared package instead of importing
	// themselves.
	contents, err = afero.ReadFile(schemaFS, "models/io/k8s/api/resource/v1/resource.go")
	if err != nil {
		t.Fatal(err)
	}
	dra := string(contents)
	if !strings.Contains(dra, "DeviceClass") {
		t.Error("resource.k8s.io models are missing DRA types")
	}
	if !strings.Contains(dra, "resourcev1.Quantity") {
		t.Error("resource.k8s.io models don't reference the shared Quantity")
	}

	// The shared autoscaling package must not be overwritten by the empty
	// autoscaling/v1 GVK group.
	contents, err = afero.ReadFile(schemaFS, "models/io/k8s/autoscaling/v1/autoscaling.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(contents), "type Scale") {
		t.Error("shared autoscaling package no longer defines Scale")
	}
}

func TestGenerateFromOpenAPIGo(t *testing.T) {
	inputFS := afero.NewBasePathFs(afero.FromIOFS{FS: testdataJSONFS}, "testdata")
	schemaFS, err := goGenerator{}.GenerateFromOpenAPI(t.Context(), inputFS, nil)
	if err != nil {
		t.Fatal(err)
	}

	expectedFiles := []string{
		"models/go.mod",
		"models/io/k8s/util/v1/intstr.go",
		"models/io/k8s/runtime/v1/runtime.go",
		"models/io/k8s/core/v1/core.go",
		"models/io/k8s/policy/v1/policy.go",
		"models/io/k8s/autoscaling/v1/autoscaling.go",
		"models/io/k8s/resource/v1/resource.go",
		"models/io/k8s/api/resource/v1/resource.go",
		"models/io/k8s/authentication/v1/authentication.go",
	}

	files := token.NewFileSet()
	for _, path := range expectedFiles {
		exists, err := afero.Exists(schemaFS, path)
		if err != nil {
			t.Fatal(err)
		}
		if !exists {
			t.Fatalf("expected model file %s does not exist", path)
		}

		contents, err := afero.ReadFile(schemaFS, path)
		if err != nil {
			t.Fatal(err)
		}

		switch filepath.Ext(path) {
		case ".go":
			f, err := parser.ParseFile(files, path, contents, parser.ParseComments)
			if err != nil {
				t.Fatal(err)
			}
			expectedPackage := filepath.Base(filepath.Dir(path))
			if diff := cmp.Diff(expectedPackage, f.Name.Name); diff != "" {
				t.Errorf("package name (-want +got):\n%s", diff)
			}
			assertValidTypeDecls(t, f, path)

		case ".mod":
			mod, err := modfile.Parse(path, contents, nil)
			if err != nil {
				t.Fatal(err)
			}
			if diff := cmp.Diff("dev.crossplane.io/models", mod.Module.Mod.Path); diff != "" {
				t.Errorf("module path (-want +got):\n%s", diff)
			}
		}
	}
}

// TestGenerateFromOpenAPIGoRequiredObjectFields verifies the OpenAPI
// generation path resolves a required property wrapped in a single-element
// allOf $ref — the shape Kubernetes' own built-in OpenAPI uses for a required
// nested object — before judging whether it's struct-shaped. ResourceSlice.spec
// in resource.k8s.io/v1 is `{allOf: [{$ref: ".../ResourceSliceSpec"}]}` with no
// inline properties of its own, so this only passes if the ref is followed.
func TestGenerateFromOpenAPIGoRequiredObjectFields(t *testing.T) {
	cases := map[string]struct {
		args   bool
		want   goStructField
		reason string
	}{
		"Enabled": {
			args:   true,
			want:   goStructField{typ: "IoK8SApiResourceV1ResourceSliceSpec", tag: `json:"spec"`},
			reason: "a required property whose allOf ref resolves to a struct must generate as a non-pointer value",
		},
		"DisabledByDefault": {
			args:   false,
			want:   goStructField{typ: "*IoK8SApiResourceV1ResourceSliceSpec", tag: `json:"spec,omitempty"`},
			reason: "with the feature off, the default pointer/omitempty shape is unchanged",
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			inputFS := afero.NewBasePathFs(afero.FromIOFS{FS: testdataJSONFS}, "testdata")
			schemaFS, err := goGenerator{requiredObjectFields: tc.args}.GenerateFromOpenAPI(t.Context(), inputFS, nil)
			if err != nil {
				t.Fatal(err)
			}

			contents, err := afero.ReadFile(schemaFS, "models/io/k8s/api/resource/v1/resource.go")
			if err != nil {
				t.Fatal(err)
			}

			fset := token.NewFileSet()
			f, err := parser.ParseFile(fset, "", contents, parser.ParseComments)
			if err != nil {
				t.Fatalf("failed to parse generated source: %v\n%s", err, contents)
			}

			fields := goStructFields(t, f, "ResourceSlice")
			if got := fields["Spec"]; got != tc.want {
				t.Errorf("ResourceSlice.Spec = %+v, want %+v (%s)", got, tc.want, tc.reason)
			}
		})
	}
}

// TestGoRemoveRequiredAllOfShapes is the generator-level gate for
// isStructShapedProperty's $ref/allOf/additionalProperties handling: it runs
// a required property named "bar" through the real GVK-group generation
// pipeline (generateGVKGroupCode's mutator list) and asserts on the actual
// generated field, rather than only on the isStructShapedProperty predicate
// in isolation, since several cases depend on oapi-codegen v2.8's
// allOf-merge behavior (see isStructShapedProperty's doc comment).
func TestGoRemoveRequiredAllOfShapes(t *testing.T) {
	cases := map[string]struct {
		args   spec.Schema // the "bar" property's schema
		want   bool        // whether Foo.Bar should generate non-pointer (struct-shaped)
		reason string
	}{
		"NamedPropertiesOnly": {
			args: spec.Schema{SchemaProps: spec.SchemaProps{
				Properties: map[string]spec.Schema{"name": {SchemaProps: spec.SchemaProps{Type: spec.StringOrArray{"string"}}}},
			}},
			want:   true,
			reason: "plain named properties, no ref or allOf, generate as a non-pointer named local struct",
		},
		"NamedPropertiesAndAdditionalProperties": {
			args: spec.Schema{SchemaProps: spec.SchemaProps{
				Properties:           map[string]spec.Schema{"name": {SchemaProps: spec.SchemaProps{Type: spec.StringOrArray{"string"}}}},
				AdditionalProperties: &spec.SchemaOrBool{Allows: true},
			}},
			want:   true,
			reason: "oapi-codegen still generates a non-pointer named struct (plus an AdditionalProperties map field) when named properties are present",
		},
		"SingleAllOfRefNoSiblingProperties": {
			args: spec.Schema{SchemaProps: spec.SchemaProps{
				AllOf: []spec.Schema{{Ref: spec.MustCreateRef("#/components/schemas/pkg.Local")}},
			}},
			want:   true,
			reason: "a lone allOf $ref with no sibling properties resolves to the named referenced type",
		},
		"SingleAllOfRefWithSiblingProperties": {
			args: spec.Schema{SchemaProps: spec.SchemaProps{
				Properties: map[string]spec.Schema{"name": {SchemaProps: spec.SchemaProps{Type: spec.StringOrArray{"string"}}}},
				AllOf:      []spec.Schema{{Ref: spec.MustCreateRef("#/components/schemas/pkg.Local")}},
			}},
			want:   false,
			reason: "a single allOf $ref alongside sibling properties merges into an anonymous struct, so it must stay a pointer",
		},
		"TwoValidationOnlyAllOfMembersWithSiblingProperties": {
			args: spec.Schema{SchemaProps: spec.SchemaProps{
				Properties: map[string]spec.Schema{"name": {SchemaProps: spec.SchemaProps{Type: spec.StringOrArray{"string"}}}},
				AllOf: []spec.Schema{
					{Required: []string{"x"}},
					{Required: []string{"y"}},
				},
			}},
			want:   false,
			reason: "validation-only allOf members alongside sibling properties also merge into an anonymous struct",
		},
		"MultiElementAllOfNoSiblingProperties": {
			args: spec.Schema{SchemaProps: spec.SchemaProps{
				AllOf: []spec.Schema{
					{Ref: spec.MustCreateRef("#/components/schemas/pkg.Local")},
					{Required: []string{"y"}},
				},
			}},
			want:   false,
			reason: "a multi-element allOf with no sibling properties also merges into an anonymous struct",
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			s := &spec3.OpenAPI{
				Version: "3.0.0",
				Components: &spec3.Components{
					Schemas: map[string]*spec.Schema{
						"pkg.Local": {SchemaProps: spec.SchemaProps{
							Type: spec.StringOrArray{"object"},
							Properties: map[string]spec.Schema{
								"name": {SchemaProps: spec.SchemaProps{Type: spec.StringOrArray{"string"}}},
							},
						}},
						"pkg.Foo": {SchemaProps: spec.SchemaProps{
							Type:       spec.StringOrArray{"object"},
							Required:   []string{"bar"},
							Properties: map[string]spec.Schema{"bar": tc.args},
						}},
					},
				},
			}

			code, err := generateGo(s, "v1",
				removeValidationOnlyCombinators,
				goRenameTypes,
				goRenameEnums,
				goReplaceNumberWithInt,
				goGenerator{requiredObjectFields: true}.requiredMutator(),
				goReferenceK8sTypes(false),
				goRemoveK8s,
				goKeepOnlyComponents,
				addGVKDefaults,
			)
			if err != nil {
				t.Fatalf("generateGo: %v", err)
			}

			fset := token.NewFileSet()
			f, err := parser.ParseFile(fset, "", code, parser.ParseComments)
			if err != nil {
				t.Fatalf("failed to parse generated source: %v\n%s", err, code)
			}
			got := goStructFields(t, f, "Foo")["Bar"]

			isNonPointerNamedStruct := !strings.HasPrefix(got.typ, "*") && !strings.Contains(got.typ, "struct") && got.tag == `json:"bar"`
			if isNonPointerNamedStruct != tc.want {
				t.Errorf("Foo.Bar = %+v, want non-pointer named struct = %v (%s)", got, tc.want, tc.reason)
			}
			if !tc.want && (!strings.HasPrefix(got.typ, "*") || got.tag != `json:"bar,omitempty"`) {
				t.Errorf("Foo.Bar = %+v, want its default pointer/omitempty shape (%s)", got, tc.reason)
			}
		})
	}
}

// TestGoRemoveRequiredValueCycles is the generator-level gate for
// goRequiredValueReachability: a required, struct-shaped $ref field that
// would make oapi-codegen emit a Go struct containing itself by value —
// directly, through another schema requiring it back, or through a nested
// inline struct — must stay a pointer instead, since Go rejects an
// infinitely-sized value type.
func TestGoRemoveRequiredValueCycles(t *testing.T) {
	cases := map[string]struct {
		schemas map[string]*spec.Schema
		want    map[string]map[string]bool // type name -> field name -> want non-pointer
		reason  string
	}{
		"DirectSelfReference": {
			schemas: map[string]*spec.Schema{
				"pkg.Node": {SchemaProps: spec.SchemaProps{
					Type:     spec.StringOrArray{"object"},
					Required: []string{"next"},
					Properties: map[string]spec.Schema{
						"next": {SchemaProps: spec.SchemaProps{Ref: spec.MustCreateRef("#/components/schemas/pkg.Node")}},
					},
				}},
			},
			want:   map[string]map[string]bool{"Node": {"Next": false}},
			reason: "Node.Next required non-pointer would make Node contain itself by value",
		},
		"MutualReference": {
			schemas: map[string]*spec.Schema{
				"pkg.A": {SchemaProps: spec.SchemaProps{
					Type:     spec.StringOrArray{"object"},
					Required: []string{"b"},
					Properties: map[string]spec.Schema{
						"b": {SchemaProps: spec.SchemaProps{Ref: spec.MustCreateRef("#/components/schemas/pkg.B")}},
					},
				}},
				"pkg.B": {SchemaProps: spec.SchemaProps{
					Type:     spec.StringOrArray{"object"},
					Required: []string{"a"},
					Properties: map[string]spec.Schema{
						"a": {SchemaProps: spec.SchemaProps{Ref: spec.MustCreateRef("#/components/schemas/pkg.A")}},
					},
				}},
			},
			want:   map[string]map[string]bool{"A": {"B": false}, "B": {"A": false}},
			reason: "A requiring B by value and B requiring A by value would still make each contain itself by value, transitively; both directions must stay pointers, not just one",
		},
		"NestedInlineToRoot": {
			schemas: map[string]*spec.Schema{
				"pkg.Root": {SchemaProps: spec.SchemaProps{
					Type:     spec.StringOrArray{"object"},
					Required: []string{"meta"},
					Properties: map[string]spec.Schema{
						"meta": {SchemaProps: spec.SchemaProps{
							Type:     spec.StringOrArray{"object"},
							Required: []string{"owner"},
							Properties: map[string]spec.Schema{
								"owner": {SchemaProps: spec.SchemaProps{Ref: spec.MustCreateRef("#/components/schemas/pkg.Root")}},
							},
						}},
					},
				}},
			},
			want: map[string]map[string]bool{
				"Root":     {"Meta": true},   // the inline struct itself isn't a $ref, so it's unaffected
				"RootMeta": {"Owner": false}, // but its own required field pointing back to Root must stay a pointer
			},
			reason: "Meta is embedded in Root by value, so a required field inside Meta pointing back to Root would still make Root contain itself by value",
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			s := &spec3.OpenAPI{
				Version:    "3.0.0",
				Components: &spec3.Components{Schemas: tc.schemas},
			}

			code, err := generateGo(s, "v1",
				removeValidationOnlyCombinators,
				goRenameTypes,
				goRenameEnums,
				goReplaceNumberWithInt,
				goGenerator{requiredObjectFields: true}.requiredMutator(),
				goReferenceK8sTypes(false),
				goRemoveK8s,
				goKeepOnlyComponents,
				addGVKDefaults,
			)
			if err != nil {
				t.Fatalf("generateGo: %v", err)
			}

			fset := token.NewFileSet()
			f, err := parser.ParseFile(fset, "", code, parser.ParseComments)
			if err != nil {
				t.Fatalf("failed to parse generated source: %v\n%s", err, code)
			}

			for typeName, fields := range tc.want {
				got := goStructFields(t, f, typeName)
				for fieldName, wantNonPointer := range fields {
					field, ok := got[fieldName]
					if !ok {
						t.Fatalf("%s.%s not found in generated source (%s):\n%s", typeName, fieldName, tc.reason, code)
					}
					isNonPointer := !strings.HasPrefix(field.typ, "*")
					if isNonPointer != wantNonPointer {
						t.Errorf("%s.%s = %+v, want non-pointer = %v (%s)", typeName, fieldName, field, wantNonPointer, tc.reason)
					}
				}
			}
		})
	}
}

// TestGenerateFromOpenAPIGoRequiredObjectFieldsAlias is the generator-level
// gate for collectStructTypes' alias resolution: ResourceSlice.spec resolves
// (via TestGenerateFromOpenAPIGoRequiredObjectFields) to
// IoK8SApiResourceV1ResourceSliceSpec, which oapi-codegen declares as a true Go
// alias (`type IoK8SApiResourceV1ResourceSliceSpec = ResourceSliceSpec`), not the
// struct itself — the real struct is separately declared as ResourceSliceSpec.
// Without resolving that alias, writeFieldCopy and addAccessors wouldn't
// recognize the field as a locally declared struct at all.
func TestGenerateFromOpenAPIGoRequiredObjectFieldsAlias(t *testing.T) {
	inputFS := afero.NewBasePathFs(afero.FromIOFS{FS: testdataJSONFS}, "testdata")
	schemaFS, err := goGenerator{requiredObjectFields: true, runtimeObjects: true, accessors: true}.GenerateFromOpenAPI(t.Context(), inputFS, nil)
	if err != nil {
		t.Fatal(err)
	}

	contents, err := afero.ReadFile(schemaFS, "models/io/k8s/api/resource/v1/resource.go")
	if err != nil {
		t.Fatal(err)
	}
	code := string(contents)

	// This test's premise is that ResourceSlice.spec's resolved type is a true
	// Go alias of the real struct, not the struct itself. If that's no
	// longer true (e.g. a future oapi-codegen version stops emitting the
	// alias), the cases below would pass vacuously, so pin the premise first.
	if !strings.Contains(code, "type IoK8SApiResourceV1ResourceSliceSpec = ResourceSliceSpec") {
		t.Fatalf("expected ResourceSlice.spec's resolved type to be a Go alias of the real struct; generated source no longer matches this test's premise:\n%s", code)
	}

	// Several types copy a field named Spec, so scope the DeepCopy check to
	// ResourceSlice's own DeepCopyInto rather than the whole file.
	const deepCopyDecl = "func (in *ResourceSlice) DeepCopyInto(out *ResourceSlice) {"
	start := strings.Index(code, deepCopyDecl)
	if start == -1 {
		t.Fatalf("expected generated source to declare %q:\n%s", deepCopyDecl, code)
	}
	deepCopy := code[start:]
	if end := strings.Index(deepCopy, "\n}\n"); end != -1 {
		deepCopy = deepCopy[:end]
	}

	cases := map[string]struct {
		args   string
		want   []string
		reason string
	}{
		"DeepCopyThroughAlias": {
			args:   deepCopy,
			want:   []string{"in.Spec.DeepCopyInto(&out.Spec)"},
			reason: "ResourceSlice.DeepCopyInto must call in.Spec.DeepCopyInto(&out.Spec) through the alias, not a shallow copy",
		},
		"AccessorThroughAlias": {
			args:   code,
			want:   []string{"func (o *ResourceSlice) GetSpec() *IoK8SApiResourceV1ResourceSliceSpec {"},
			reason: "ResourceSlice.GetSpec must return a pointer to the aliased type, matching every other field's chainable getter shape",
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			for _, want := range tc.want {
				if !strings.Contains(tc.args, want) {
					t.Errorf("expected generated source to contain %q (%s)", want, tc.reason)
				}
			}
		})
	}
}

func TestGenerateFromCRDGoRuntimeObjectsMeta(t *testing.T) {
	type args struct {
		runtimeObjects bool
	}
	type want struct {
		localMetaExists bool
		contains        []string
	}
	cases := []struct {
		name   string
		args   args
		want   want
		reason string
	}{
		{
			name: "RuntimeObjectsOn",
			args: args{runtimeObjects: true},
			want: want{
				localMetaExists: false,
				contains: []string{
					"Metadata *k8smetav1.ObjectMeta",
					"Metadata *k8smetav1.ListMeta",
					`k8smetav1 "k8s.io/apimachinery/pkg/apis/meta/v1"`,
				},
			},
			reason: "with runtimeObjects on, the local meta/v1 mirror must not be generated and the resource and list Metadata fields must use the real apimachinery types",
		},
		{
			name: "RuntimeObjectsOff",
			args: args{runtimeObjects: false},
			want: want{
				localMetaExists: true,
			},
			reason: "with runtimeObjects off, the local meta/v1 mirror package must still be generated",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			inputFS := afero.NewBasePathFs(afero.FromIOFS{FS: testdataFS}, "testdata")
			schemaFS, err := goGenerator{runtimeObjects: tc.args.runtimeObjects}.GenerateFromCRD(t.Context(), inputFS, nil)
			if err != nil {
				t.Fatal(err)
			}

			exists, err := afero.Exists(schemaFS, "models/io/k8s/meta/v1/meta.go")
			if err != nil {
				t.Fatal(err)
			}
			if diff := cmp.Diff(tc.want.localMetaExists, exists); diff != "" {
				t.Errorf("%s\nlocal meta/v1 package exists (-want +got):\n%s", tc.reason, diff)
			}

			if len(tc.want.contains) == 0 {
				return
			}
			contents, err := afero.ReadFile(schemaFS, "models/co/acme/platform/v1alpha1/accountscaffold.go")
			if err != nil {
				t.Fatal(err)
			}
			var missing []string
			for _, s := range tc.want.contains {
				if !strings.Contains(string(contents), s) {
					missing = append(missing, s)
				}
			}
			if diff := cmp.Diff([]string(nil), missing); diff != "" {
				t.Errorf("%s\nfragments missing from accountscaffold.go (-want +got):\n%s\n%s", tc.reason, diff, contents)
			}
		})
	}
}

func TestFixMissingImports(t *testing.T) {
	cases := []struct {
		name   string
		args   string
		want   map[string]string
		reason string
	}{
		{
			name: "RealMetaMapValue",
			args: `package v1alpha1

type Foo struct {
	Conditions *map[string]k8smetav1.Condition
}
`,
			want: map[string]string{
				"k8smetav1": `"k8s.io/apimachinery/pkg/apis/meta/v1"`,
			},
			reason: "oapi-codegen doesn't import types used only as map values, so the real apimachinery meta/v1 alias used when runtimeObjects is on must be added",
		},
		{
			name: "MirrorMetaMapValue",
			args: `package v1alpha1

type Foo struct {
	Conditions *map[string]metav1.Condition
}
`,
			want: map[string]string{
				"metav1": `"dev.crossplane.io/models/io/k8s/meta/v1"`,
			},
			reason: "the local meta/v1 mirror alias must still resolve to the generated mirror package",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			code, err := fixMissingImports(tc.args)
			if err != nil {
				t.Fatal(err)
			}
			f, err := parser.ParseFile(token.NewFileSet(), "", code, parser.ImportsOnly)
			if err != nil {
				t.Fatal(err)
			}
			got := map[string]string{}
			for _, imp := range f.Imports {
				if imp.Name != nil {
					got[imp.Name.Name] = imp.Path.Value
				}
			}
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("%s\nimports (-want +got):\n%s", tc.reason, diff)
			}
		})
	}
}
