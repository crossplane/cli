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
	"go/ast"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/spf13/afero"
)

// typeCheck parses and type-checks generated Go source, catching declarations
// that merely parse but don't compile (e.g. a generic receiver missing its
// type arguments).
func typeCheck(t *testing.T, src string) {
	t.Helper()
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "generated.go", src, 0)
	if err != nil {
		t.Fatalf("failed to parse generated source: %v\n%s", err, src)
	}
	if _, err := (&types.Config{Importer: importer.Default()}).Check("generated", fset, []*ast.File{f}, nil); err != nil {
		t.Fatalf("generated source failed to type-check: %v\n%s", err, src)
	}
}

// collectMethods parses Go source and returns a set of the methods it declares,
// keyed by "recv.name", with the rendered type of the single param or result.
func collectMethods(t *testing.T, src string) map[string]string {
	t.Helper()
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "", src, parser.ParseComments)
	if err != nil {
		t.Fatalf("failed to parse generated source: %v\n%s", err, src)
	}

	out := map[string]string{}
	for _, decl := range f.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Recv == nil || len(fn.Recv.List) != 1 {
			continue
		}
		recv := receiverTypeName(fn.Recv.List[0].Type)
		var typ string
		switch {
		case fn.Type.Results != nil && len(fn.Type.Results.List) == 1:
			typ = renderExpr(t, fn.Type.Results.List[0].Type)
		case fn.Type.Params != nil && len(fn.Type.Params.List) == 1:
			typ = renderExpr(t, fn.Type.Params.List[0].Type)
		}
		out[recv+"."+fn.Name.Name] = typ
	}
	return out
}

func renderExpr(t *testing.T, e ast.Expr) string {
	t.Helper()
	switch x := e.(type) {
	case *ast.StarExpr:
		return "*" + renderExpr(t, x.X)
	case *ast.Ident:
		return x.Name
	case *ast.ArrayType:
		return "[]" + renderExpr(t, x.Elt)
	case *ast.MapType:
		return "map[" + renderExpr(t, x.Key) + "]" + renderExpr(t, x.Value)
	case *ast.SelectorExpr:
		return renderExpr(t, x.X) + "." + x.Sel.Name
	default:
		return ""
	}
}

// hasMethod reports whether src declares a method recv.name (recv without the
// leading *).
func hasMethod(t *testing.T, src []byte, recv, name string) bool {
	t.Helper()
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "", src, parser.ParseComments)
	if err != nil {
		t.Fatalf("failed to parse source: %v", err)
	}
	for _, decl := range f.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Recv == nil || len(fn.Recv.List) != 1 {
			continue
		}
		if receiverTypeName(fn.Recv.List[0].Type) == recv && fn.Name.Name == name {
			return true
		}
	}
	return false
}

// TestGenerateFromCRDNoAccessorsByDefault verifies the feature gate: with the
// default (disabled) generator, no accessor methods are emitted.
func TestGenerateFromCRDNoAccessorsByDefault(t *testing.T) {
	inputFS := afero.NewBasePathFs(afero.FromIOFS{FS: testdataFS}, "testdata")
	schemaFS, err := goGenerator{}.GenerateFromCRD(t.Context(), inputFS, nil)
	if err != nil {
		t.Fatal(err)
	}

	crd, err := afero.ReadFile(schemaFS, "models/co/acme/platform/v1alpha1/xaccountscaffold.go")
	if err != nil {
		t.Fatal(err)
	}
	if hasMethod(t, crd, "XAccountScaffold", "GetSpec") {
		t.Error("accessors must not be generated when the feature is disabled")
	}
}

func TestGenerateFromCRDIncludesAccessors(t *testing.T) {
	inputFS := afero.NewBasePathFs(afero.FromIOFS{FS: testdataFS}, "testdata")
	schemaFS, err := goGenerator{accessors: true}.GenerateFromCRD(t.Context(), inputFS, nil)
	if err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name   string
		file   string
		recv   string
		method string
		reason string
	}{
		{
			name:   "TopLevelResourceGetter",
			file:   "models/co/acme/platform/v1alpha1/xaccountscaffold.go",
			recv:   "XAccountScaffold",
			method: "GetSpec",
			reason: "top-level resource structs get getters",
		},
		{
			name:   "TopLevelResourceSetter",
			file:   "models/co/acme/platform/v1alpha1/xaccountscaffold.go",
			recv:   "XAccountScaffold",
			method: "SetSpec",
			reason: "top-level resource structs get setters",
		},
		{
			name:   "TopLevelK8sFieldAccessor",
			file:   "models/co/acme/platform/v1alpha1/xaccountscaffold.go",
			recv:   "XAccountScaffold",
			method: "GetMetadata",
			reason: "fields of imported k8s types are still accessible",
		},
		{
			name:   "NestedStructGetter",
			file:   "models/co/acme/platform/v1alpha1/xaccountscaffold.go",
			recv:   "XAccountScaffoldSpec",
			method: "GetParameters",
			reason: "nested structs get accessors, not just the top-level resource",
		},
		{
			name:   "NestedStructSetter",
			file:   "models/co/acme/platform/v1alpha1/xaccountscaffold.go",
			recv:   "XAccountScaffoldSpec",
			method: "SetParameters",
			reason: "nested structs get setters too",
		},
		{
			name:   "SharedK8sBuildingBlock",
			file:   "models/io/k8s/meta/v1/meta.go",
			recv:   "ObjectMeta",
			method: "GetName",
			reason: "accessors everywhere includes the shared k8s building-block types",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			src, err := afero.ReadFile(schemaFS, tc.file)
			if err != nil {
				t.Fatal(err)
			}
			if !hasMethod(t, src, tc.recv, tc.method) {
				t.Errorf("expected %s to declare %s.%s (%s)", tc.file, tc.recv, tc.method, tc.reason)
			}
		})
	}
}

// materialize writes every file in the afero filesystem out to dir on disk.
func materialize(t *testing.T, fs afero.Fs, dir string) {
	t.Helper()
	err := afero.Walk(fs, ".", func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() {
			return nil
		}
		bs, err := afero.ReadFile(fs, path)
		if err != nil {
			return err
		}
		dst := filepath.Join(dir, path)
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return err
		}
		return os.WriteFile(dst, bs, 0o644)
	})
	if err != nil {
		t.Fatalf("failed to materialize generated FS: %v", err)
	}
}

// TestGeneratedModelsCompileWithAccessors is the real verification: it writes
// the generated models to disk, adds a consumer that exercises an accessor
// *through an interface*, and compiles the whole module. Parsing alone would
// pass on output that fails to compile (malformed signatures, name collisions);
// this catches that, and the interface usage proves the actual goal.
func TestGeneratedModelsCompileWithAccessors(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go toolchain not available; skipping compile gate")
	}

	inputFS := afero.NewBasePathFs(afero.FromIOFS{FS: testdataFS}, "testdata")
	schemaFS, err := goGenerator{accessors: true}.GenerateFromCRD(t.Context(), inputFS, nil)
	if err != nil {
		t.Fatal(err)
	}

	dir := t.TempDir()
	materialize(t, schemaFS, dir)

	// A consumer that abstracts over the generated resource via an interface,
	// satisfied structurally by the generated accessors.
	consumer := `package consumer

import v1alpha1 "dev.crossplane.io/models/co/acme/platform/v1alpha1"

type specAccessor interface {
	GetSpec() *v1alpha1.XAccountScaffoldSpec
	SetSpec(*v1alpha1.XAccountScaffoldSpec)
}

var _ specAccessor = &v1alpha1.XAccountScaffold{}

// useAccessors round-trips a value through the interface to prove the methods
// are usable, not just present.
func useAccessors(a specAccessor) *v1alpha1.XAccountScaffoldSpec {
	a.SetSpec(a.GetSpec())
	return a.GetSpec()
}

var _ = useAccessors

// ChainOnEmpty walks nested getters on a resource whose intermediate structs are
// all nil. It must return the zero value rather than panicking.
func ChainOnEmpty() *string {
	return (&v1alpha1.XAccountScaffold{}).GetSpec().GetParameters().GetName()
}
`
	consumerDir := filepath.Join(dir, "models", "consumer")
	if err := os.MkdirAll(consumerDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(consumerDir, "consumer.go"), []byte(consumer), 0o644); err != nil {
		t.Fatal(err)
	}

	modelsDir := filepath.Join(dir, "models")

	// The generated module depends on github.com/oapi-codegen/runtime, which is
	// not a dependency of this repository, so building it requires resolving
	// that module from the proxy or module cache. Probe with `go mod download`
	// first: if modules can't be resolved (e.g. an offline runner with
	// GOPROXY=off and a cold cache), skip rather than report a false failure.
	// Internal dev.crossplane.io/models/... imports resolve within the module
	// itself, so no replace directive is needed for them.
	probe := exec.CommandContext(t.Context(), "go", "mod", "download")
	probe.Dir = modelsDir
	if out, err := probe.CombinedOutput(); err != nil {
		t.Skipf("cannot resolve generated module dependencies (offline?); skipping compile gate: %v\n%s", err, out)
	}

	cmd := exec.CommandContext(t.Context(), "go", "build", "./...")
	cmd.Dir = modelsDir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("generated models failed to compile: %v\n%s", err, out)
	}

	// Compiling proves the chain typechecks; running it proves the nil guards
	// actually hold. Without them ChainOnEmpty panics on the first hop.
	consumerTest := `package consumer

import "testing"

func TestChainOnEmptyDoesNotPanic(t *testing.T) {
	if got := ChainOnEmpty(); got != nil {
		t.Errorf("expected nil from a chain over an empty resource, got %v", *got)
	}
}
`
	if err := os.WriteFile(filepath.Join(consumerDir, "consumer_test.go"), []byte(consumerTest), 0o644); err != nil {
		t.Fatal(err)
	}

	cmd = exec.CommandContext(t.Context(), "go", "test", "./consumer/...")
	cmd.Dir = modelsDir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("chained getters panicked on an empty resource: %v\n%s", err, out)
	}
}

func TestAddAccessors(t *testing.T) {
	input := `package v1alpha1

type Foo struct {
	Name  *string            ` + "`json:\"name,omitempty\"`" + `
	Items *[]string          ` + "`json:\"items,omitempty\"`" + `
	Labels *map[string]string ` + "`json:\"labels,omitempty\"`" + `
	Bar   *Bar               ` + "`json:\"bar,omitempty\"`" + `
}

type Bar struct {
	Count *int64 ` + "`json:\"count,omitempty\"`" + `
}

// FooAlias is a type alias and must NOT receive its own accessors.
type FooAlias = Foo
`

	got, err := addAccessors(input)
	if err != nil {
		t.Fatalf("addAccessors returned error: %v", err)
	}

	// collectMethods returns every method in the output, so an exact diff
	// against want verifies both that the expected accessors exist with the
	// right pointer signatures and that nothing extra was generated — in
	// particular, that the FooAlias type alias did not get its own methods.
	want := map[string]string{
		"Foo.GetName":   "*string",
		"Foo.SetName":   "*string",
		"Foo.GetItems":  "*[]string",
		"Foo.SetItems":  "*[]string",
		"Foo.GetLabels": "*map[string]string",
		"Foo.SetLabels": "*map[string]string",
		"Foo.GetBar":    "*Bar",
		"Foo.SetBar":    "*Bar",
		"Bar.GetCount":  "*int64",
		"Bar.SetCount":  "*int64",
	}

	if diff := cmp.Diff(want, collectMethods(t, got)); diff != "" {
		t.Errorf("generated accessors (-want +got):\n%s", diff)
	}
}

// TestAddAccessorsValueStructField verifies a non-pointer struct field (the
// shape goRemoveRequired gives a required object-typed property) still gets
// a pointer-shaped Get/Set pair, so callers can chain getters and round-trip
// SetX(GetX()) like every other field.
func TestAddAccessorsValueStructField(t *testing.T) {
	cases := map[string]struct {
		args   string
		want   map[string]string
		reason string
	}{
		"ValueStructField": {
			args: `package v1alpha1

type Foo struct {
	Bar BarValue ` + "`json:\"bar\"`" + `
}

type BarValue struct {
	Count *int64 ` + "`json:\"count,omitempty\"`" + `
}
`,
			want: map[string]string{
				"Foo.GetBar":        "*BarValue",
				"Foo.SetBar":        "*BarValue",
				"BarValue.GetCount": "*int64",
				"BarValue.SetCount": "*int64",
			},
			reason: "a non-pointer struct field still gets a pointer-shaped Get/Set pair",
		},
		"ValueStructFieldViaAlias": {
			args: `package v1alpha1

type Foo struct {
	Bar BarAlias ` + "`json:\"bar\"`" + `
}

type RealBar struct {
	Count *int64 ` + "`json:\"count,omitempty\"`" + `
}

type BarAlias = RealBar
`,
			want: map[string]string{
				"Foo.GetBar":       "*BarAlias",
				"Foo.SetBar":       "*BarAlias",
				"RealBar.GetCount": "*int64",
				"RealBar.SetCount": "*int64",
			},
			reason: "a field typed by a component-name alias (oapi-codegen's x-go-type-name pattern) is still recognized as the local struct it names",
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			got, err := addAccessors(tc.args)
			if err != nil {
				t.Fatalf("addAccessors returned error: %v", err)
			}

			if diff := cmp.Diff(tc.want, collectMethods(t, got)); diff != "" {
				t.Errorf("generated accessors (-want +got, %s):\n%s", tc.reason, diff)
			}

			// The round-trip pattern every other field supports must still
			// type-check for a value-struct field.
			roundTrip := got + `

func roundTrip(f *Foo) {
	f.SetBar(f.GetBar())
}
`
			typeCheck(t, roundTrip)
		})
	}
}

// guardsNilReceiver reports whether the body of method recv.name opens with an
// `if <receiver> == nil` guard.
func guardsNilReceiver(t *testing.T, src, recv, name string) bool {
	t.Helper()
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "", src, parser.ParseComments)
	if err != nil {
		t.Fatalf("failed to parse source: %v\n%s", err, src)
	}
	for _, decl := range f.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Recv == nil || len(fn.Recv.List) != 1 {
			continue
		}
		if receiverTypeName(fn.Recv.List[0].Type) != recv || fn.Name.Name != name {
			continue
		}
		if fn.Body == nil || len(fn.Body.List) == 0 {
			return false
		}
		ifs, ok := fn.Body.List[0].(*ast.IfStmt)
		if !ok {
			return false
		}
		bin, ok := ifs.Cond.(*ast.BinaryExpr)
		if !ok || bin.Op != token.EQL {
			return false
		}
		x, okX := bin.X.(*ast.Ident)
		y, okY := bin.Y.(*ast.Ident)
		return okX && okY && x.Name == accessorReceiver && y.Name == "nil"
	}
	t.Fatalf("method %s.%s not found", recv, name)
	return false
}

// TestAddAccessorsGuardsNilReceiver verifies that getters tolerate a nil
// receiver, which is what makes chained getters safe on partially-populated
// resources. Setters are deliberately left unguarded: a set on a nil receiver
// has nowhere to store the value, so panicking is the honest behaviour.
func TestAddAccessorsGuardsNilReceiver(t *testing.T) {
	input := `package v1alpha1

type Foo struct {
	Bar   *Bar    ` + "`json:\"bar,omitempty\"`" + `
	Name  *string ` + "`json:\"name,omitempty\"`" + `
	Count int64   ` + "`json:\"count\"`" + `
	Fixed [2]byte ` + "`json:\"fixed\"`" + `
}

type Bar struct {
	Count *int64 ` + "`json:\"count,omitempty\"`" + `
}
`

	got, err := addAccessors(input)
	if err != nil {
		t.Fatalf("addAccessors returned error: %v", err)
	}

	for _, name := range []string{"GetBar", "GetName", "GetCount", "GetFixed"} {
		if !guardsNilReceiver(t, got, "Foo", name) {
			t.Errorf("Foo.%s must guard against a nil receiver", name)
		}
	}
	if guardsNilReceiver(t, got, "Foo", "SetBar") {
		t.Error("Foo.SetBar must not silently swallow a nil receiver")
	}

	// Nilable types return nil directly; non-nilable types need a zero value.
	if !strings.Contains(got, "func (o *Foo) GetBar() *Bar {\n\tif o == nil {\n\t\treturn nil\n\t}") {
		t.Errorf("GetBar should return nil for a nilable field, got:\n%s", got)
	}
	if !strings.Contains(got, "var zero int64") {
		t.Errorf("GetCount should declare a zero value for a non-nilable field, got:\n%s", got)
	}
	if !strings.Contains(got, "var zero [2]byte") {
		t.Errorf("GetFixed should treat a fixed-size array as non-nilable, got:\n%s", got)
	}
}

// countMethods returns how many times recv.name is declared in src.
func countMethods(t *testing.T, src string, recv, name string) int {
	t.Helper()
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "", src, parser.ParseComments)
	if err != nil {
		t.Fatalf("failed to parse source: %v\n%s", err, src)
	}
	n := 0
	for _, decl := range f.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Recv == nil || len(fn.Recv.List) != 1 {
			continue
		}
		if receiverTypeName(fn.Recv.List[0].Type) == recv && fn.Name.Name == name {
			n++
		}
	}
	return n
}

// TestAddAccessorsSkipsExistingMethods guards against colliding with methods
// oapi-codegen already emits (e.g. GetAdditionalProperties, union As/From
// helpers). A GetX/SetX whose name already exists on the type must not be
// re-emitted, or the package would fail to compile with a duplicate method.
func TestAddAccessorsSkipsExistingMethods(t *testing.T) {
	input := `package v1alpha1

type Foo struct {
	AdditionalProperties *map[string]string ` + "`json:\"-\"`" + `
}

// Pre-existing accessor, as oapi-codegen would generate for additionalProperties.
func (o *Foo) GetAdditionalProperties() *map[string]string {
	return o.AdditionalProperties
}
`

	got, err := addAccessors(input)
	if err != nil {
		t.Fatalf("addAccessors returned error: %v", err)
	}

	// The pre-existing getter must remain the only GetAdditionalProperties.
	if n := countMethods(t, got, "Foo", "GetAdditionalProperties"); n != 1 {
		t.Errorf("expected exactly 1 GetAdditionalProperties (no duplicate), got %d", n)
	}
	// The setter doesn't exist yet, so it should still be generated.
	if n := countMethods(t, got, "Foo", "SetAdditionalProperties"); n != 1 {
		t.Errorf("expected SetAdditionalProperties to be generated, got %d", n)
	}
}

// TestAddAccessorsSkipsFieldNameCollisions guards against a Terraform schema
// that legitimately has two fields where one's name matches the accessor the
// other would generate (e.g. a field named PasswordData alongside a sibling
// field named GetPasswordData). Go forbids a method and a field sharing a name
// on the same type, so emitting the colliding accessor would make the package
// fail to compile, as happened for provider-aws-ec2's InstanceStatusAtProvider.
// Table-driven so a regression in either the getter or the setter collision
// check — or in the embedded-field case, which go/ast reports via an empty
// field.Names rather than a plain name — is caught, and cmp.Diff over the full
// generated method set confirms nothing else was skipped along the way.
func TestAddAccessorsSkipsFieldNameCollisions(t *testing.T) {
	cases := []struct {
		name   string
		args   string
		want   map[string]string
		reason string
	}{
		{
			name: "GetterCollidesWithSiblingField",
			args: `package v1alpha1

type Foo struct {
	PasswordData    *string ` + "`json:\"passwordData,omitempty\"`" + `
	GetPasswordData *bool   ` + "`json:\"getPasswordData,omitempty\"`" + `
}
`,
			want: map[string]string{
				// No Foo.GetPasswordData: it would collide with the sibling
				// field of that exact name.
				"Foo.SetPasswordData":    "*string",
				"Foo.GetGetPasswordData": "*bool",
				"Foo.SetGetPasswordData": "*bool",
			},
			reason: "a field named PasswordData must not get a GetPasswordData() method when a sibling field is itself named GetPasswordData",
		},
		{
			name: "SetterCollidesWithSiblingField",
			args: `package v1alpha1

type Foo struct {
	Data    *string ` + "`json:\"data,omitempty\"`" + `
	SetData *bool   ` + "`json:\"setData,omitempty\"`" + `
}
`,
			want: map[string]string{
				"Foo.GetData": "*string",
				// No Foo.SetData: it would collide with the sibling field of
				// that exact name.
				"Foo.GetSetData": "*bool",
				"Foo.SetSetData": "*bool",
			},
			reason: "a field named Data must not get a SetData() method when a sibling field is itself named SetData",
		},
		{
			name: "GetterCollidesWithEmbeddedFieldName",
			args: `package v1alpha1

type GetPasswordData struct {
	Enabled *bool ` + "`json:\"enabled,omitempty\"`" + `
}

type Foo struct {
	PasswordData *string ` + "`json:\"passwordData,omitempty\"`" + `
	GetPasswordData
}
`,
			want: map[string]string{
				// No Foo.GetPasswordData: Go promotes the embedded
				// GetPasswordData field under that same name.
				"Foo.SetPasswordData":        "*string",
				"GetPasswordData.GetEnabled": "*bool",
				"GetPasswordData.SetEnabled": "*bool",
			},
			reason: "an anonymous/embedded field promotes its type name into the struct's namespace just like a named field would, so it must be treated as a collision candidate too",
		},
		{
			name: "GetterCollidesWithGenericEmbeddedFieldName",
			args: `package v1alpha1

type GetPasswordData[T any] struct {
	Enabled *bool ` + "`json:\"enabled,omitempty\"`" + `
}

type Foo struct {
	PasswordData *string ` + "`json:\"passwordData,omitempty\"`" + `
	GetPasswordData[string]
}
`,
			want: map[string]string{
				// No Foo.GetPasswordData: promotion uses the base type name.
				"Foo.SetPasswordData":        "*string",
				"GetPasswordData.GetEnabled": "*bool",
				"GetPasswordData.SetEnabled": "*bool",
			},
			reason: "an embedded generic type instantiation promotes its base type name, just like a plain embedded field, so it must be treated as a collision candidate too",
		},
		{
			name: "GetterCollidesWithPointerGenericEmbeddedFieldName",
			args: `package v1alpha1

type GetPasswordData[T any] struct {
	Enabled *bool ` + "`json:\"enabled,omitempty\"`" + `
}

type Foo struct {
	PasswordData *string ` + "`json:\"passwordData,omitempty\"`" + `
	*GetPasswordData[string]
}
`,
			want: map[string]string{
				"Foo.SetPasswordData":        "*string",
				"GetPasswordData.GetEnabled": "*bool",
				"GetPasswordData.SetEnabled": "*bool",
			},
			reason: "a pointer to an embedded generic type instantiation still promotes its base type name",
		},
		{
			name: "GetterCollidesWithMultiParamGenericEmbeddedFieldName",
			args: `package v1alpha1

type GetPasswordData[T, U any] struct {
	Enabled *bool ` + "`json:\"enabled,omitempty\"`" + `
}

type Foo struct {
	PasswordData *string ` + "`json:\"passwordData,omitempty\"`" + `
	GetPasswordData[string, int]
}
`,
			want: map[string]string{
				// Exercises go/ast's IndexListExpr instead of IndexExpr.
				"Foo.SetPasswordData":        "*string",
				"GetPasswordData.GetEnabled": "*bool",
				"GetPasswordData.SetEnabled": "*bool",
			},
			reason: "a multi-argument generic instantiation (go/ast.IndexListExpr) must be handled the same as the single-argument case (go/ast.IndexExpr)",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := addAccessors(tc.args)
			if err != nil {
				t.Fatalf("addAccessors returned error: %v", err)
			}
			if diff := cmp.Diff(tc.want, collectMethods(t, got)); diff != "" {
				t.Errorf("%s\ngenerated accessors (-want +got):\n%s", tc.reason, diff)
			}
			typeCheck(t, got)
		})
	}
}
