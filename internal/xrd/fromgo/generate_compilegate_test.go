//go:build compilegate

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

// The tests in this file load the Go fixture packages under testdata/ through
// controller-tools, which shells out to the go toolchain and needs this
// repository's module cache to resolve their imports. Our unit tests run
// inside the Nix sandbox (see nix/checks.nix), which has neither a go
// toolchain on PATH for subprocesses nor a writable module cache. Rather than
// skip at runtime — which reports as a test that ran — they are behind a
// build tag, so it's explicit that a plain `go test ./...` does not cover
// them:
//
//	go test -tags compilegate ./internal/xrd/fromgo/...
//
// The fixture packages are packages of this module (testdata directories are
// only excluded from `...` wildcard expansion, not from explicit loading), so
// their k8s.io/apimachinery import resolves from this repository's go.mod
// without network access.
//
// golangci-lint builds this file (see build-tags in .golangci.yml) so it
// can't rot silently.

package fromgo

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	extv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"sigs.k8s.io/yaml"

	xpv2 "github.com/crossplane/crossplane/apis/v2/apiextensions/v2"
)

// comparableSchemas unmarshals version schemas so they compare semantically
// instead of byte-wise; the golden file stores them as YAML while the
// generator produces JSON.
func comparableSchemas() cmp.Option {
	return cmp.Transformer("schema", func(v xpv2.CompositeResourceValidation) extv1.JSONSchemaProps {
		var s extv1.JSONSchemaProps
		if err := json.Unmarshal(v.OpenAPIV3Schema.Raw, &s); err != nil {
			panic(err)
		}
		return s
	})
}

func testdata(t *testing.T, dir string) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Join(wd, "testdata", dir)
}

func TestGenerateForDirBasic(t *testing.T) {
	xrds, warnings, err := GenerateForDir(testdata(t, "basic"), false)
	if err != nil {
		t.Fatalf("GenerateForDir() unexpected error: %v", err)
	}
	if len(warnings) != 0 {
		t.Errorf("GenerateForDir() unexpected warnings: %v", warnings)
	}
	if len(xrds) != 1 {
		t.Fatalf("GenerateForDir() returned %d XRDs, want 1", len(xrds))
	}

	golden, err := os.ReadFile(filepath.Join(testdata(t, "basic"), "expected.yaml"))
	if err != nil {
		t.Fatal(err)
	}

	var want xpv2.CompositeResourceDefinition
	if err := yaml.Unmarshal(golden, &want); err != nil {
		t.Fatalf("failed to unmarshal golden file: %v", err)
	}

	if diff := cmp.Diff(&want, xrds[0], comparableSchemas()); diff != "" {
		t.Errorf("GenerateForDir() -want, +got:\n%s", diff)
	}
}

func TestGenerateForDirMultiVersion(t *testing.T) {
	xrds, warnings, err := GenerateForDir(testdata(t, "multiversion"), true)
	if err != nil {
		t.Fatalf("GenerateForDir() unexpected error: %v", err)
	}
	if len(warnings) != 0 {
		t.Errorf("GenerateForDir() unexpected warnings: %v", warnings)
	}
	if len(xrds) != 1 {
		t.Fatalf("GenerateForDir() returned %d XRDs, want 1", len(xrds))
	}

	xrd := xrds[0]
	if xrd.Name != "xclusters.multi.example.crossplane.io" {
		t.Errorf("XRD name = %q", xrd.Name)
	}
	if xrd.Spec.Scope != xpv2.CompositeResourceScopeCluster {
		t.Errorf("XRD scope = %q, want Cluster", xrd.Spec.Scope)
	}
	// The marker is set consistently on both versions, so merging must work.
	if xrd.Spec.EnforcedCompositionRef == nil || xrd.Spec.EnforcedCompositionRef.Name != "xcluster-standard" {
		t.Errorf("XRD enforcedCompositionRef = %+v, want xcluster-standard", xrd.Spec.EnforcedCompositionRef)
	}

	if len(xrd.Spec.Versions) != 2 {
		t.Fatalf("XRD has %d versions, want 2", len(xrd.Spec.Versions))
	}

	alpha, beta := xrd.Spec.Versions[0], xrd.Spec.Versions[1]
	if alpha.Name != "v1alpha1" || beta.Name != "v1beta1" {
		t.Fatalf("version names = %q, %q", alpha.Name, beta.Name)
	}
	if alpha.Referenceable || !beta.Referenceable {
		t.Errorf("referenceable: v1alpha1 = %t, v1beta1 = %t; want the storage version v1beta1 only", alpha.Referenceable, beta.Referenceable)
	}
	if !alpha.Served || !beta.Served {
		t.Errorf("served: v1alpha1 = %t, v1beta1 = %t; want both", alpha.Served, beta.Served)
	}
	if alpha.Deprecated == nil || !*alpha.Deprecated || alpha.DeprecationWarning == nil {
		t.Errorf("v1alpha1 deprecated = %v, warning = %v; want deprecated with warning", alpha.Deprecated, alpha.DeprecationWarning)
	}
	if beta.Deprecated != nil {
		t.Errorf("v1beta1 deprecated = %v, want unset", beta.Deprecated)
	}
}

func TestGenerateForDirReservedAndMultiKind(t *testing.T) {
	xrds, warnings, err := GenerateForDir(testdata(t, "reserved"), false)
	if err != nil {
		t.Fatalf("GenerateForDir() unexpected error: %v", err)
	}
	if len(xrds) != 2 {
		t.Fatalf("GenerateForDir() returned %d XRDs, want 2", len(xrds))
	}

	// Output is sorted by XRD name.
	if xrds[0].Name != "xfirsts.reserved.example.crossplane.io" || xrds[1].Name != "xseconds.reserved.example.crossplane.io" {
		t.Fatalf("XRD names = %q, %q", xrds[0].Name, xrds[1].Name)
	}

	wantWarnings := []string{
		"XFirst v1: dropped spec.crossplane from the schema: Crossplane injects this field into composite resource CRDs",
		"XFirst v1: dropped status.conditions from the schema: Crossplane injects this field into composite resource CRDs",
	}
	if diff := cmp.Diff(wantWarnings, warnings); diff != "" {
		t.Errorf("GenerateForDir() warnings -want, +got:\n%s", diff)
	}

	var schema extv1.JSONSchemaProps
	if err := json.Unmarshal(xrds[0].Spec.Versions[0].Schema.OpenAPIV3Schema.Raw, &schema); err != nil {
		t.Fatal(err)
	}

	spec := schema.Properties["spec"]
	if _, ok := spec.Properties["crossplane"]; ok {
		t.Error("spec.crossplane survived; want it stripped")
	}
	endpoint, ok := spec.Properties["endpoint"]
	if !ok {
		t.Fatal("spec.endpoint missing; cross-package type was not resolved")
	}
	if _, ok := endpoint.Properties["host"]; !ok {
		t.Error("spec.endpoint.host missing; cross-package type was not resolved")
	}

	status := schema.Properties["status"]
	if _, ok := status.Properties["conditions"]; ok {
		t.Error("status.conditions survived; want it stripped")
	}
	if _, ok := status.Properties["ready"]; !ok {
		t.Error("status.ready missing")
	}
}

func TestGenerateForDirNoKinds(t *testing.T) {
	_, _, err := GenerateForDir(testdata(t, "empty"), false)
	if err == nil {
		t.Fatal("GenerateForDir() expected an error for a package with no kinds")
	}
	if !strings.Contains(err.Error(), "found no Kubernetes types") {
		t.Errorf("GenerateForDir() error = %q, want it to mention that no Kubernetes types were found", err.Error())
	}
}
