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

package dependency

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/spf13/afero"
	"sigs.k8s.io/yaml"

	"github.com/crossplane/crossplane-runtime/v2/pkg/errors"
	runtimexpkg "github.com/crossplane/crossplane-runtime/v2/pkg/xpkg"
	"github.com/crossplane/crossplane-runtime/v2/pkg/xpkg/parser"

	"github.com/crossplane/cli/v2/apis/dev/v1alpha1"
	"github.com/crossplane/cli/v2/internal/async"
	"github.com/crossplane/cli/v2/internal/project/metafile"
	"github.com/crossplane/cli/v2/internal/schemas/generator"
	clixpkg "github.com/crossplane/cli/v2/internal/xpkg"
)

const configurationPackageYAML = `apiVersion: meta.pkg.crossplane.io/v1
kind: Configuration
metadata:
  name: example
spec:
  crossplane:
    version: ">=v1.14.0"
---
apiVersion: apiextensions.k8s.io/v1
kind: CustomResourceDefinition
metadata:
  name: things.example.com
spec:
  group: example.com
  names:
    plural: things
    kind: Thing
    listKind: ThingList
    singular: thing
  scope: Namespaced
  versions:
  - name: v1
    served: true
    storage: true
    schema:
      openAPIV3Schema:
        type: object
`

// configurationWithXRDPackageYAML is a Configuration package that bundles an
// XRD (rather than a raw CRD, like configurationPackageYAML above) - the
// shape that previously produced zero schemas.
const configurationWithXRDPackageYAML = `apiVersion: meta.pkg.crossplane.io/v1
kind: Configuration
metadata:
  name: example
spec:
  crossplane:
    version: ">=v1.14.0"
---
apiVersion: apiextensions.crossplane.io/v1
kind: CompositeResourceDefinition
metadata:
  name: xdatabases.acme.example.com
spec:
  group: acme.example.com
  names:
    kind: XDatabase
    plural: xdatabases
    singular: xdatabase
    listKind: XDatabaseList
  claimNames:
    kind: Database
    plural: databases
    singular: database
    listKind: DatabaseList
  scope: LegacyCluster
  versions:
  - name: v1alpha1
    served: true
    referenceable: true
    schema:
      openAPIV3Schema:
        type: object
        properties:
          spec:
            type: object
`

const providerPackageYAML = `apiVersion: meta.pkg.crossplane.io/v1
kind: Provider
metadata:
  name: example
spec:
  crossplane:
    version: ">=v1.14.0"
`

const functionPackageYAML = `apiVersion: meta.pkg.crossplane.io/v1beta1
kind: Function
metadata:
  name: example
spec:
  crossplane:
    version: ">=v1.14.0"
`

// providerDependsOnPackageYAML is a provider meta with a new-style dependsOn
// entry; fill in the dependency repo and version.
const providerDependsOnPackageYAML = `apiVersion: meta.pkg.crossplane.io/v1
kind: Provider
metadata:
  name: example
spec:
  crossplane:
    version: ">=v1.14.0"
  dependsOn:
  - apiVersion: pkg.crossplane.io/v1
    kind: Provider
    package: %s
    version: %q
`

// providerDependsOnProviderYAML is a provider meta with a deprecated-style
// dependsOn entry; fill in the dependency repo and version.
const providerDependsOnProviderYAML = `apiVersion: meta.pkg.crossplane.io/v1
kind: Provider
metadata:
  name: example
spec:
  crossplane:
    version: ">=v1.14.0"
  dependsOn:
  - provider: %s
    version: %q
`

// parsedPackage parses the given package YAML into a *parser.Package that the
// fake client can hand back from Get.
func parsedPackage(t *testing.T, body string) *parser.Package {
	t.Helper()
	metaScheme, err := runtimexpkg.BuildMetaScheme()
	if err != nil {
		t.Fatalf("build meta scheme: %v", err)
	}
	objScheme, err := runtimexpkg.BuildObjectScheme()
	if err != nil {
		t.Fatalf("build object scheme: %v", err)
	}
	pkg, err := parser.New(metaScheme, objScheme).Parse(context.Background(), io.NopCloser(strings.NewReader(body)))
	if err != nil {
		t.Fatalf("parse package: %v", err)
	}
	return pkg
}

// fakeClient is a fake xpkg.Client. Get returns a pre-canned Package per ref;
// ListVersions returns the tags for the requested repo, falling back to a
// fixed tag list, so a real Resolver can be wired on top.
type fakeClient struct {
	packages   map[string]*runtimexpkg.Package
	tags       []string
	tagsByRepo map[string][]string

	mu   sync.Mutex
	gets map[string]int
}

func (f *fakeClient) Get(_ context.Context, ref string, _ ...runtimexpkg.GetOption) (*runtimexpkg.Package, error) {
	f.mu.Lock()
	if f.gets == nil {
		f.gets = make(map[string]int)
	}
	f.gets[ref]++
	f.mu.Unlock()

	pkg, ok := f.packages[ref]
	if !ok {
		return nil, errors.New("not found")
	}
	return pkg, nil
}

func (f *fakeClient) ListVersions(_ context.Context, repo string, _ ...runtimexpkg.GetOption) ([]string, error) {
	if tags, ok := f.tagsByRepo[repo]; ok {
		return tags, nil
	}
	return f.tags, nil
}

func (f *fakeClient) getCount(ref string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.gets[ref]
}

func makePackageWithBody(t *testing.T, source, digest, version, body string) *runtimexpkg.Package {
	t.Helper()
	return &runtimexpkg.Package{
		Package: parsedPackage(t, body),
		Source:  source,
		Digest:  digest,
		Version: version,
	}
}

func newTestManager(t *testing.T, fc *fakeClient, generators ...generator.Interface) (*Manager, afero.Fs) {
	t.Helper()
	schemaFS := afero.NewMemMapFs()
	m := NewManager(
		&v1alpha1.Project{
			Spec: v1alpha1.ProjectSpec{
				Paths: &v1alpha1.ProjectPaths{Schemas: "schemas"},
			},
		},
		afero.NewMemMapFs(),
		WithSchemaFS(schemaFS),
		WithSchemaGenerators(generators),
		WithXpkgClient(clixpkg.WrapClient(fc)),
	)
	return m, schemaFS
}

// xpkgDep builds an xpkg dependency the same way cmd/crossplane/dependency/add.go
// does for the given package string.
func xpkgDep(pkg, version string) *v1alpha1.Dependency {
	return &v1alpha1.Dependency{
		Type: v1alpha1.DependencyTypeXpkg,
		Xpkg: &v1alpha1.XpkgDependency{
			Package: pkg,
			Version: version,
		},
	}
}

func TestManager_AddDependency(t *testing.T) {
	const (
		fnPkg     = "xpkg.crossplane.io/crossplane-contrib/function-auto-ready"
		provPkg   = "xpkg.crossplane.io/crossplane-contrib/provider-nop"
		cfgPkg    = "xpkg.crossplane.io/crossplane-contrib/configuration-empty"
		fnTag     = "v0.2.1"
		provTag   = "v0.2.1"
		cfgTag    = "v0.1.0"
		digestVal = "sha256:5891b5b522d5df086d0ff0b110fbd9d21bb4fc7163af34d08286a2e846f6be03"
	)

	type pkgInfo struct {
		body string
		// expectedAPIVersion / expectedKind that AddDependency should
		// populate on the runtime Xpkg fields.
		apiVersion string
		kind       string
	}
	fnInfo := pkgInfo{body: functionPackageYAML, apiVersion: "pkg.crossplane.io/v1beta1", kind: "Function"}
	provInfo := pkgInfo{body: providerPackageYAML, apiVersion: "pkg.crossplane.io/v1", kind: "Provider"}
	cfgInfo := pkgInfo{body: configurationPackageYAML, apiVersion: "pkg.crossplane.io/v1", kind: "Configuration"}

	tcs := map[string]struct {
		inputDeps    []v1alpha1.Dependency
		dep          *v1alpha1.Dependency
		pkg          pkgInfo
		fetchAt      string   // exact ref the fake client should serve.
		tags         []string // tags ListVersions returns.
		expectedDeps []v1alpha1.Dependency
		expectError  bool
	}{
		"AddFunctionWithoutVersion": {
			dep:     xpkgDep(fnPkg, ">=v0.0.0"),
			pkg:     fnInfo,
			fetchAt: fnPkg + ":" + fnTag,
			tags:    []string{fnTag},
			expectedDeps: []v1alpha1.Dependency{{
				Type: v1alpha1.DependencyTypeXpkg,
				Xpkg: &v1alpha1.XpkgDependency{
					APIVersion: fnInfo.apiVersion,
					Kind:       fnInfo.kind,
					Package:    fnPkg,
					Version:    ">=v0.0.0",
				},
			}},
		},
		"AddProviderWithoutVersion": {
			dep:     xpkgDep(provPkg, ">=v0.0.0"),
			pkg:     provInfo,
			fetchAt: provPkg + ":" + provTag,
			tags:    []string{provTag},
			expectedDeps: []v1alpha1.Dependency{{
				Type: v1alpha1.DependencyTypeXpkg,
				Xpkg: &v1alpha1.XpkgDependency{
					APIVersion: provInfo.apiVersion,
					Kind:       provInfo.kind,
					Package:    provPkg,
					Version:    ">=v0.0.0",
				},
			}},
		},
		"AddConfigurationWithoutVersion": {
			dep:     xpkgDep(cfgPkg, ">=v0.0.0"),
			pkg:     cfgInfo,
			fetchAt: cfgPkg + ":" + cfgTag,
			tags:    []string{cfgTag},
			expectedDeps: []v1alpha1.Dependency{{
				Type: v1alpha1.DependencyTypeXpkg,
				Xpkg: &v1alpha1.XpkgDependency{
					APIVersion: cfgInfo.apiVersion,
					Kind:       cfgInfo.kind,
					Package:    cfgPkg,
					Version:    ">=v0.0.0",
				},
			}},
		},
		"AddFunctionWithVersion": {
			dep:     xpkgDep(fnPkg, fnTag),
			pkg:     fnInfo,
			fetchAt: fnPkg + ":" + fnTag,
			tags:    []string{fnTag},
			expectedDeps: []v1alpha1.Dependency{{
				Type: v1alpha1.DependencyTypeXpkg,
				Xpkg: &v1alpha1.XpkgDependency{
					APIVersion: fnInfo.apiVersion,
					Kind:       fnInfo.kind,
					Package:    fnPkg,
					Version:    fnTag,
				},
			}},
		},
		"AddFunctionWithSemVersion": {
			dep:     xpkgDep(fnPkg, ">=v0.1.0"),
			pkg:     fnInfo,
			fetchAt: fnPkg + ":" + fnTag,
			tags:    []string{fnTag},
			expectedDeps: []v1alpha1.Dependency{{
				Type: v1alpha1.DependencyTypeXpkg,
				Xpkg: &v1alpha1.XpkgDependency{
					APIVersion: fnInfo.apiVersion,
					Kind:       fnInfo.kind,
					Package:    fnPkg,
					Version:    ">=v0.1.0",
				},
			}},
		},
		"AddFunctionWithSemVersionGreaterThan": {
			dep:     xpkgDep(fnPkg, ">v0.1.0"),
			pkg:     fnInfo,
			fetchAt: fnPkg + ":" + fnTag,
			tags:    []string{fnTag},
			expectedDeps: []v1alpha1.Dependency{{
				Type: v1alpha1.DependencyTypeXpkg,
				Xpkg: &v1alpha1.XpkgDependency{
					APIVersion: fnInfo.apiVersion,
					Kind:       fnInfo.kind,
					Package:    fnPkg,
					Version:    ">v0.1.0",
				},
			}},
		},
		"AddFunctionWithSemVersionLessThan": {
			dep:     xpkgDep(fnPkg, "<v0.3.0"),
			pkg:     fnInfo,
			fetchAt: fnPkg + ":" + fnTag,
			tags:    []string{fnTag},
			expectedDeps: []v1alpha1.Dependency{{
				Type: v1alpha1.DependencyTypeXpkg,
				Xpkg: &v1alpha1.XpkgDependency{
					APIVersion: fnInfo.apiVersion,
					Kind:       fnInfo.kind,
					Package:    fnPkg,
					Version:    "<v0.3.0",
				},
			}},
		},
		"AddFunctionWithSemVersionLessThanError": {
			dep:         xpkgDep(fnPkg, "<v0.2.0"),
			pkg:         fnInfo,
			tags:        []string{fnTag}, // only v0.2.1 available; <v0.2.0 has no match.
			expectError: true,
		},
		"AddProviderWithSemVersion": {
			dep:     xpkgDep(provPkg, "<=v0.3.0"),
			pkg:     provInfo,
			fetchAt: provPkg + ":" + provTag,
			tags:    []string{provTag},
			expectedDeps: []v1alpha1.Dependency{{
				Type: v1alpha1.DependencyTypeXpkg,
				Xpkg: &v1alpha1.XpkgDependency{
					APIVersion: provInfo.apiVersion,
					Kind:       provInfo.kind,
					Package:    provPkg,
					Version:    "<=v0.3.0",
				},
			}},
		},
		"AddConfigurationWithSemVersionNotAvailable": {
			dep:         xpkgDep(cfgPkg, ">=v1.0.0"),
			pkg:         cfgInfo,
			tags:        []string{cfgTag},
			expectError: true,
		},
		"AddProviderWithExistingDeps": {
			inputDeps: []v1alpha1.Dependency{{
				Type: v1alpha1.DependencyTypeXpkg,
				Xpkg: &v1alpha1.XpkgDependency{
					APIVersion: fnInfo.apiVersion,
					Kind:       fnInfo.kind,
					Package:    fnPkg,
					Version:    fnTag,
				},
			}},
			dep:     xpkgDep(provPkg, provTag),
			pkg:     provInfo,
			fetchAt: provPkg + ":" + provTag,
			tags:    []string{provTag},
			expectedDeps: []v1alpha1.Dependency{
				{
					Type: v1alpha1.DependencyTypeXpkg,
					Xpkg: &v1alpha1.XpkgDependency{
						APIVersion: fnInfo.apiVersion,
						Kind:       fnInfo.kind,
						Package:    fnPkg,
						Version:    fnTag,
					},
				},
				{
					Type: v1alpha1.DependencyTypeXpkg,
					Xpkg: &v1alpha1.XpkgDependency{
						APIVersion: provInfo.apiVersion,
						Kind:       provInfo.kind,
						Package:    provPkg,
						Version:    provTag,
					},
				},
			},
		},
		"UpdateFunction": {
			inputDeps: []v1alpha1.Dependency{{
				Type: v1alpha1.DependencyTypeXpkg,
				Xpkg: &v1alpha1.XpkgDependency{
					APIVersion: fnInfo.apiVersion,
					Kind:       fnInfo.kind,
					Package:    fnPkg,
					Version:    "v0.1.0",
				},
			}},
			dep:     xpkgDep(fnPkg, fnTag),
			pkg:     fnInfo,
			fetchAt: fnPkg + ":" + fnTag,
			tags:    []string{fnTag},
			expectedDeps: []v1alpha1.Dependency{{
				Type: v1alpha1.DependencyTypeXpkg,
				Xpkg: &v1alpha1.XpkgDependency{
					APIVersion: fnInfo.apiVersion,
					Kind:       fnInfo.kind,
					Package:    fnPkg,
					Version:    fnTag,
				},
			}},
		},
		"AddByDigest": {
			dep:     xpkgDep(fnPkg, digestVal),
			pkg:     fnInfo,
			fetchAt: fnPkg + "@" + digestVal,
			tags:    nil,
			expectedDeps: []v1alpha1.Dependency{{
				Type: v1alpha1.DependencyTypeXpkg,
				Xpkg: &v1alpha1.XpkgDependency{
					APIVersion: fnInfo.apiVersion,
					Kind:       fnInfo.kind,
					Package:    fnPkg,
					Version:    digestVal,
				},
			}},
		},
	}

	for tname, tc := range tcs {
		t.Run(tname, func(t *testing.T) {
			fc := &fakeClient{
				packages: map[string]*runtimexpkg.Package{},
				tags:     tc.tags,
			}
			if tc.fetchAt != "" {
				fc.packages[tc.fetchAt] = makePackageWithBody(t, tc.dep.Xpkg.Package, digestVal, "", tc.pkg.body)
			}

			projFS := afero.NewMemMapFs()
			proj := &v1alpha1.Project{
				APIVersion: "dev.crossplane.io/v1alpha1",
				Kind:       "Project",
				Name:       "test-project",
				Spec: v1alpha1.ProjectSpec{
					Repository:   "xpkg.crossplane.io/test/test",
					Dependencies: tc.inputDeps,
					Paths:        &v1alpha1.ProjectPaths{Schemas: "schemas"},
				},
			}
			bs, err := yaml.Marshal(proj)
			if err != nil {
				t.Fatal(err)
			}
			if err := afero.WriteFile(projFS, "crossplane-project.yaml", bs, 0o644); err != nil {
				t.Fatal(err)
			}

			m := NewManager(proj, projFS,
				WithProjectFile("crossplane-project.yaml"),
				WithSchemaFS(afero.NewMemMapFs()),
				WithSchemaGenerators([]generator.Interface{}),
				WithXpkgClient(clixpkg.WrapClient(fc)),
			)

			err = m.AddDependency(context.Background(), tc.dep)
			if tc.expectError {
				if err == nil {
					t.Fatal("expected error, got nil")
				}
				return
			}
			if err != nil {
				t.Fatalf("AddDependency: %v", err)
			}

			if diff := cmp.Diff(tc.expectedDeps, proj.Spec.Dependencies); diff != "" {
				t.Errorf("project deps (-want +got):\n%s", diff)
			}

			// Verify the project file on disk reflects the updated deps.
			gotBytes, err := afero.ReadFile(projFS, "crossplane-project.yaml")
			if err != nil {
				t.Fatal(err)
			}
			var gotProj v1alpha1.Project
			if err := yaml.Unmarshal(gotBytes, &gotProj); err != nil {
				t.Fatal(err)
			}
			if diff := cmp.Diff(tc.expectedDeps, gotProj.Spec.Dependencies); diff != "" {
				t.Errorf("on-disk project deps (-want +got):\n%s", diff)
			}
		})
	}
}

func TestManager_AddPackage(t *testing.T) {
	const (
		cfgXRDPkg = "xpkg.crossplane.io/crossplane-contrib/configuration-xrd"
		cfgXRDTag = "v0.1.0"
	)

	tests := map[string]struct {
		ref     string
		tags    []string
		fetchAt string
		// body is the package YAML served by the fake client; empty
		// defaults to configurationPackageYAML.
		body string
		// generators are the schema generators wired into the manager;
		// empty/nil means no schema files are actually rendered.
		generators []generator.Interface
		wantKey    string
		// wantSchemaGlob, when set, must match at least one file in
		// schemaFS after AddPackage.
		wantSchemaGlob string
	}{
		"ConstraintCollapsesToResolvedVersion": {
			ref:     "pkg.example/foo:>=v0.0.0",
			tags:    []string{"v0.5.2"},
			fetchAt: "pkg.example/foo:v0.5.2",
			wantKey: "xpkg://pkg.example/foo:v0.5.2",
		},
		"ExactVersionMatchesResolved": {
			ref:     "pkg.example/foo:v0.5.2",
			tags:    []string{"v0.5.2"},
			fetchAt: "pkg.example/foo:v0.5.2",
			wantKey: "xpkg://pkg.example/foo:v0.5.2",
		},
		"DigestRefUsesDigestForm": {
			ref:     "pkg.example/foo@sha256:5891b5b522d5df086d0ff0b110fbd9d21bb4fc7163af34d08286a2e846f6be03",
			fetchAt: "pkg.example/foo@sha256:5891b5b522d5df086d0ff0b110fbd9d21bb4fc7163af34d08286a2e846f6be03",
			wantKey: "xpkg://pkg.example/foo@sha256:5891b5b522d5df086d0ff0b110fbd9d21bb4fc7163af34d08286a2e846f6be03",
		},
		// ConfigurationWithXRDGeneratesSchemas verifies that adding a
		// Configuration dependency that bundles XRDs (rather than raw
		// CRDs) generates real schema output, not just an empty
		// successful pass. Before internal/xpkg.CRDFilesystem learned to
		// convert XRDs to their derived CRD form, this produced a lock
		// entry but zero schema content.
		"ConfigurationWithXRDGeneratesSchemas": {
			ref:            cfgXRDPkg + ":" + cfgXRDTag,
			tags:           []string{cfgXRDTag},
			fetchAt:        cfgXRDPkg + ":" + cfgXRDTag,
			body:           configurationWithXRDPackageYAML,
			generators:     generator.Filter(generator.AllLanguages(), []string{v1alpha1.SchemaLanguageJSON}),
			wantKey:        "xpkg://" + cfgXRDPkg + ":" + cfgXRDTag,
			wantSchemaGlob: "json/*.schema.json",
		},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			body := tc.body
			if body == "" {
				body = configurationPackageYAML
			}
			fc := &fakeClient{
				packages: map[string]*runtimexpkg.Package{
					tc.fetchAt: makePackageWithBody(t, refRepo(tc.ref), "sha256:5891b5b522d5df086d0ff0b110fbd9d21bb4fc7163af34d08286a2e846f6be03", "", body),
				},
				tags: tc.tags,
			}
			m, schemaFS := newTestManager(t, fc, tc.generators...)

			if _, err := m.AddPackage(context.Background(), tc.ref, false); err != nil {
				t.Fatalf("AddPackage: %v", err)
			}

			bs, err := afero.ReadFile(schemaFS, ".lock.json")
			if err != nil {
				t.Fatalf("read lock: %v", err)
			}
			var got struct {
				Packages map[string]string `json:"packages"`
			}
			if err := json.Unmarshal(bs, &got); err != nil {
				t.Fatalf("unmarshal lock: %v", err)
			}
			if _, ok := got.Packages[tc.wantKey]; !ok {
				t.Errorf("lock has no entry for %q; keys = %v", tc.wantKey, slices.Collect(maps.Keys(got.Packages)))
			}
			if len(got.Packages) != 1 {
				t.Errorf("lock packages = %d, want 1; got %v", len(got.Packages), got.Packages)
			}

			if tc.wantSchemaGlob != "" {
				files, err := afero.Glob(schemaFS, tc.wantSchemaGlob)
				if err != nil {
					t.Fatalf("glob generated schemas: %v", err)
				}
				if len(files) == 0 {
					t.Errorf("no files matched %q; no schemas were generated", tc.wantSchemaGlob)
				}
			}
		})
	}
}

// refRepo returns the repository portion of an OCI ref, stripping a digest or
// tag suffix.
func refRepo(ref string) string {
	if repo, _, ok := strings.Cut(ref, "@"); ok {
		return repo
	}
	if before, _, ok := strings.CutLast(ref, ":"); ok {
		return before
	}
	return ref
}

// readLockKeys returns the package keys recorded in the schema lock file.
func readLockKeys(t *testing.T, schemaFS afero.Fs) []string {
	t.Helper()
	bs, err := afero.ReadFile(schemaFS, ".lock.json")
	if err != nil {
		t.Fatalf("read lock: %v", err)
	}
	var lock struct {
		Packages map[string]string `json:"packages"`
	}
	if err := json.Unmarshal(bs, &lock); err != nil {
		t.Fatalf("unmarshal lock: %v", err)
	}
	keys := slices.Collect(maps.Keys(lock.Packages))
	slices.Sort(keys)
	return keys
}

func TestManager_AddPackage_TransitiveDeps(t *testing.T) {
	const (
		provA     = "xpkg.example/prov-a"
		provB     = "xpkg.example/prov-b"
		family    = "xpkg.example/family"
		digestVal = "sha256:5891b5b522d5df086d0ff0b110fbd9d21bb4fc7163af34d08286a2e846f6be03"
	)

	type pkgFixture struct {
		ref  string // exact ref the fake client serves.
		body string
	}

	tests := map[string]struct {
		packages     []pkgFixture
		tagsByRepo   map[string][]string
		addRefs      []string
		wantLockKeys []string
		wantErr      string
		wantGets     map[string]int
	}{
		"TransitiveDepGeneratesSchemas": {
			packages: []pkgFixture{
				{ref: provA + ":v0.1.0", body: fmt.Sprintf(providerDependsOnPackageYAML, family, "v1.0.0")},
				{ref: family + ":v1.0.0", body: providerPackageYAML},
			},
			tagsByRepo: map[string][]string{
				provA:  {"v0.1.0"},
				family: {"v1.0.0"},
			},
			addRefs: []string{provA + ":v0.1.0"},
			wantLockKeys: []string{
				"xpkg://" + family + ":v1.0.0",
				"xpkg://" + provA + ":v0.1.0",
			},
		},
		"TransitiveDepWithConstraint": {
			packages: []pkgFixture{
				{ref: provA + ":v0.1.0", body: fmt.Sprintf(providerDependsOnPackageYAML, family, ">=v1.0.0")},
				{ref: family + ":v1.2.3", body: providerPackageYAML},
			},
			tagsByRepo: map[string][]string{
				provA:  {"v0.1.0"},
				family: {"v1.2.3"},
			},
			addRefs: []string{provA + ":v0.1.0"},
			wantLockKeys: []string{
				"xpkg://" + family + ":v1.2.3",
				"xpkg://" + provA + ":v0.1.0",
			},
		},
		"TransitiveDepByDigest": {
			packages: []pkgFixture{
				{ref: provA + ":v0.1.0", body: fmt.Sprintf(providerDependsOnPackageYAML, family, digestVal)},
				{ref: family + "@" + digestVal, body: providerPackageYAML},
			},
			tagsByRepo: map[string][]string{
				provA: {"v0.1.0"},
			},
			addRefs: []string{provA + ":v0.1.0"},
			wantLockKeys: []string{
				"xpkg://" + family + "@" + digestVal,
				"xpkg://" + provA + ":v0.1.0",
			},
		},
		"DeprecatedProviderField": {
			packages: []pkgFixture{
				{ref: provA + ":v0.1.0", body: fmt.Sprintf(providerDependsOnProviderYAML, family, "v1.0.0")},
				{ref: family + ":v1.0.0", body: providerPackageYAML},
			},
			tagsByRepo: map[string][]string{
				provA:  {"v0.1.0"},
				family: {"v1.0.0"},
			},
			addRefs: []string{provA + ":v0.1.0"},
			wantLockKeys: []string{
				"xpkg://" + family + ":v1.0.0",
				"xpkg://" + provA + ":v0.1.0",
			},
		},
		"DiamondSharedDepFetchedOnce": {
			packages: []pkgFixture{
				{ref: provA + ":v0.1.0", body: fmt.Sprintf(providerDependsOnPackageYAML, family, "v1.0.0")},
				{ref: provB + ":v0.2.0", body: fmt.Sprintf(providerDependsOnPackageYAML, family, "v1.0.0")},
				{ref: family + ":v1.0.0", body: providerPackageYAML},
			},
			tagsByRepo: map[string][]string{
				provA:  {"v0.1.0"},
				provB:  {"v0.2.0"},
				family: {"v1.0.0"},
			},
			addRefs: []string{provA + ":v0.1.0", provB + ":v0.2.0"},
			wantLockKeys: []string{
				"xpkg://" + family + ":v1.0.0",
				"xpkg://" + provA + ":v0.1.0",
				"xpkg://" + provB + ":v0.2.0",
			},
			wantGets: map[string]int{
				family + ":v1.0.0": 1,
			},
		},
		"CycleTerminates": {
			packages: []pkgFixture{
				{ref: provA + ":v0.1.0", body: fmt.Sprintf(providerDependsOnPackageYAML, provB, "v0.2.0")},
				{ref: provB + ":v0.2.0", body: fmt.Sprintf(providerDependsOnPackageYAML, provA, "v0.1.0")},
			},
			tagsByRepo: map[string][]string{
				provA: {"v0.1.0"},
				provB: {"v0.2.0"},
			},
			addRefs: []string{provA + ":v0.1.0"},
			wantLockKeys: []string{
				"xpkg://" + provA + ":v0.1.0",
				"xpkg://" + provB + ":v0.2.0",
			},
		},
		"TransitiveFetchFailure": {
			packages: []pkgFixture{
				{ref: provA + ":v0.1.0", body: fmt.Sprintf(providerDependsOnPackageYAML, family, "v9.9.9")},
			},
			tagsByRepo: map[string][]string{
				provA:  {"v0.1.0"},
				family: {},
			},
			addRefs: []string{provA + ":v0.1.0"},
			wantErr: family + ":v9.9.9",
		},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			fc := &fakeClient{
				packages:   map[string]*runtimexpkg.Package{},
				tagsByRepo: tc.tagsByRepo,
			}
			for _, p := range tc.packages {
				fc.packages[p.ref] = makePackageWithBody(t, refRepo(p.ref), "sha256:5891b5b522d5df086d0ff0b110fbd9d21bb4fc7163af34d08286a2e846f6be03", "", p.body)
			}
			m, schemaFS := newTestManager(t, fc)

			var err error
			for _, ref := range tc.addRefs {
				if _, err = m.AddPackage(context.Background(), ref, false); err != nil {
					break
				}
			}
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("expected error containing %q, got %v", tc.wantErr, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("AddPackage: %v", err)
			}

			want := slices.Clone(tc.wantLockKeys)
			slices.Sort(want)
			if diff := cmp.Diff(want, readLockKeys(t, schemaFS)); diff != "" {
				t.Errorf("lock keys (-want +got):\n%s", diff)
			}

			for ref, wantCount := range tc.wantGets {
				if got := fc.getCount(ref); got != wantCount {
					t.Errorf("fetch count for %s = %d, want %d", ref, got, wantCount)
				}
			}
		})
	}
}

func TestManager_AddAll_SharedTransitiveDep(t *testing.T) {
	const (
		provA  = "xpkg.example/prov-a"
		provB  = "xpkg.example/prov-b"
		family = "xpkg.example/family"
		digest = "sha256:5891b5b522d5df086d0ff0b110fbd9d21bb4fc7163af34d08286a2e846f6be03"
	)

	fc := &fakeClient{
		packages: map[string]*runtimexpkg.Package{
			provA + ":v0.1.0":  makePackageWithBody(t, provA, digest, "", fmt.Sprintf(providerDependsOnPackageYAML, family, "v1.0.0")),
			provB + ":v0.2.0":  makePackageWithBody(t, provB, digest, "", fmt.Sprintf(providerDependsOnPackageYAML, family, "v1.0.0")),
			family + ":v1.0.0": makePackageWithBody(t, family, digest, "", providerPackageYAML),
		},
		tagsByRepo: map[string][]string{
			provA:  {"v0.1.0"},
			provB:  {"v0.2.0"},
			family: {"v1.0.0"},
		},
	}

	schemaFS := afero.NewMemMapFs()
	m := NewManager(
		&v1alpha1.Project{
			Spec: v1alpha1.ProjectSpec{
				Dependencies: []v1alpha1.Dependency{
					*xpkgDep(provA, "v0.1.0"),
					*xpkgDep(provB, "v0.2.0"),
				},
				Paths: &v1alpha1.ProjectPaths{Schemas: "schemas"},
			},
		},
		afero.NewMemMapFs(),
		WithSchemaFS(schemaFS),
		WithSchemaGenerators([]generator.Interface{}),
		WithXpkgClient(clixpkg.WrapClient(fc)),
	)

	var ch async.EventChannel // nil channel; SendEvent is a no-op.
	if err := m.AddAll(context.Background(), ch); err != nil {
		t.Fatalf("AddAll: %v", err)
	}

	want := []string{
		"xpkg://" + family + ":v1.0.0",
		"xpkg://" + provA + ":v0.1.0",
		"xpkg://" + provB + ":v0.2.0",
	}
	if diff := cmp.Diff(want, readLockKeys(t, schemaFS)); diff != "" {
		t.Errorf("lock keys (-want +got):\n%s", diff)
	}
	if got := fc.getCount(family + ":v1.0.0"); got != 1 {
		t.Errorf("fetch count for %s = %d, want 1", family+":v1.0.0", got)
	}
}

func TestManager_AddDependency_TransitiveNotPersisted(t *testing.T) {
	const (
		provA  = "xpkg.example/prov-a"
		family = "xpkg.example/family"
		digest = "sha256:5891b5b522d5df086d0ff0b110fbd9d21bb4fc7163af34d08286a2e846f6be03"
	)

	fc := &fakeClient{
		packages: map[string]*runtimexpkg.Package{
			provA + ":v0.1.0":  makePackageWithBody(t, provA, digest, "", fmt.Sprintf(providerDependsOnPackageYAML, family, "v1.0.0")),
			family + ":v1.0.0": makePackageWithBody(t, family, digest, "", providerPackageYAML),
		},
		tagsByRepo: map[string][]string{
			provA:  {"v0.1.0"},
			family: {"v1.0.0"},
		},
	}

	projFS := afero.NewMemMapFs()
	proj := &v1alpha1.Project{
		APIVersion: "dev.crossplane.io/v1alpha1",
		Kind:       "Project",
		Name:       "test-project",
		Spec: v1alpha1.ProjectSpec{
			Repository: "xpkg.crossplane.io/test/test",
			Paths:      &v1alpha1.ProjectPaths{Schemas: "schemas"},
		},
	}
	bs, err := yaml.Marshal(proj)
	if err != nil {
		t.Fatal(err)
	}
	if err := afero.WriteFile(projFS, "crossplane-project.yaml", bs, 0o644); err != nil {
		t.Fatal(err)
	}

	schemaFS := afero.NewMemMapFs()
	m := NewManager(proj, projFS,
		WithProjectFile("crossplane-project.yaml"),
		WithSchemaFS(schemaFS),
		WithSchemaGenerators([]generator.Interface{}),
		WithXpkgClient(clixpkg.WrapClient(fc)),
	)

	if err := m.AddDependency(context.Background(), xpkgDep(provA, "v0.1.0")); err != nil {
		t.Fatalf("AddDependency: %v", err)
	}

	// Schemas were generated for both the declared and the transitive package.
	wantKeys := []string{
		"xpkg://" + family + ":v1.0.0",
		"xpkg://" + provA + ":v0.1.0",
	}
	if diff := cmp.Diff(wantKeys, readLockKeys(t, schemaFS)); diff != "" {
		t.Errorf("lock keys (-want +got):\n%s", diff)
	}

	// Only the declared dependency is persisted to the project file.
	wantDeps := []v1alpha1.Dependency{{
		Type: v1alpha1.DependencyTypeXpkg,
		Xpkg: &v1alpha1.XpkgDependency{
			APIVersion: "pkg.crossplane.io/v1",
			Kind:       "Provider",
			Package:    provA,
			Version:    "v0.1.0",
		},
	}}
	if diff := cmp.Diff(wantDeps, proj.Spec.Dependencies); diff != "" {
		t.Errorf("project deps (-want +got):\n%s", diff)
	}
	gotBytes, err := afero.ReadFile(projFS, "crossplane-project.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var gotProj v1alpha1.Project
	if err := yaml.Unmarshal(gotBytes, &gotProj); err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff(wantDeps, gotProj.Spec.Dependencies); diff != "" {
		t.Errorf("on-disk project deps (-want +got):\n%s", diff)
	}
}

func TestManager_AddDependency_PackageMetadata(t *testing.T) {
	const (
		prov   = "xpkg.example/prov"
		digest = "sha256:5891b5b522d5df086d0ff0b110fbd9d21bb4fc7163af34d08286a2e846f6be03"
		meta   = `apiVersion: meta.pkg.crossplane.io/v1
kind: Configuration
metadata:
  name: test-config
`
	)

	fc := &fakeClient{
		packages: map[string]*runtimexpkg.Package{
			prov + ":v0.1.0": makePackageWithBody(t, prov, digest, "", providerPackageYAML),
		},
		tags: []string{"v0.1.0"},
	}

	projFS := afero.NewMemMapFs()
	if err := afero.WriteFile(projFS, "crossplane.yaml", []byte(meta), 0o644); err != nil {
		t.Fatal(err)
	}
	proj := &v1alpha1.Project{}
	proj.Default()

	m := NewManager(proj, projFS,
		WithStore(metafile.NewStore(projFS, "crossplane.yaml")),
		WithSchemaFS(afero.NewMemMapFs()),
		WithSchemaGenerators([]generator.Interface{}),
		WithXpkgClient(clixpkg.WrapClient(fc)),
	)

	if err := m.AddDependency(t.Context(), xpkgDep(prov, "v0.1.0")); err != nil {
		t.Fatalf("AddDependency: %v", err)
	}

	// The dependency is persisted to spec.dependsOn and loads back.
	gotPkg, err := metafile.Parse(projFS, "crossplane.yaml")
	if err != nil {
		t.Fatal(err)
	}
	got := metafile.ToProject(gotPkg)
	want := []v1alpha1.Dependency{{
		Type: v1alpha1.DependencyTypeXpkg,
		Xpkg: &v1alpha1.XpkgDependency{
			APIVersion: "pkg.crossplane.io/v1",
			Kind:       "Provider",
			Package:    prov,
			Version:    "v0.1.0",
		},
	}}
	if diff := cmp.Diff(want, got.Spec.Dependencies); diff != "" {
		t.Errorf("on-disk deps (-want +got):\n%s", diff)
	}

	// Dependencies package metadata can't express are rejected.
	k8s := &v1alpha1.Dependency{Type: v1alpha1.DependencyTypeK8s, K8s: &v1alpha1.K8sDependency{Version: "v1.33.0"}}
	if err := m.AddDependency(t.Context(), k8s); err == nil {
		t.Error("expected error adding k8s dependency to package metadata, got nil")
	}
}

func TestManager_AddDependency_Local(t *testing.T) {
	localDep := func(path string) *v1alpha1.Dependency {
		return &v1alpha1.Dependency{
			Type:  v1alpha1.DependencyTypeCRD,
			Local: &v1alpha1.LocalDependency{Path: path},
		}
	}

	projFS := afero.NewMemMapFs()
	for path, body := range map[string]string{
		"vendor/crds/things.yaml": configurationPackageYAML,
		"vendor/crds/README.md":   "not a CRD",
		"other/widgets.yaml":      configurationPackageYAML,
	} {
		if err := afero.WriteFile(projFS, path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	proj := &v1alpha1.Project{
		APIVersion: "dev.crossplane.io/v1alpha1",
		Kind:       "Project",
		Name:       "test-project",
		Spec: v1alpha1.ProjectSpec{
			Repository: "xpkg.crossplane.io/test/test",
			Paths:      &v1alpha1.ProjectPaths{Schemas: "schemas"},
		},
	}
	bs, err := yaml.Marshal(proj)
	if err != nil {
		t.Fatal(err)
	}
	if err := afero.WriteFile(projFS, "crossplane-project.yaml", bs, 0o644); err != nil {
		t.Fatal(err)
	}

	schemaFS := afero.NewMemMapFs()
	m := NewManager(proj, projFS,
		WithProjectFile("crossplane-project.yaml"),
		WithSchemaFS(schemaFS),
		WithSchemaGenerators([]generator.Interface{}),
	)

	// A directory and a single file are both supported.
	if err := m.AddDependency(context.Background(), localDep("vendor/crds")); err != nil {
		t.Fatalf("AddDependency(directory): %v", err)
	}
	if err := m.AddDependency(context.Background(), localDep("other/widgets.yaml")); err != nil {
		t.Fatalf("AddDependency(file): %v", err)
	}
	wantKeys := []string{"fs://other/widgets.yaml", "fs://vendor/crds"}
	if diff := cmp.Diff(wantKeys, readLockKeys(t, schemaFS)); diff != "" {
		t.Errorf("lock keys (-want +got):\n%s", diff)
	}

	// Adding the same path spelled differently updates the existing entry.
	if err := m.AddDependency(context.Background(), localDep("./vendor/crds/")); err != nil {
		t.Fatalf("AddDependency(duplicate): %v", err)
	}
	wantDeps := []v1alpha1.Dependency{
		{Type: v1alpha1.DependencyTypeCRD, Local: &v1alpha1.LocalDependency{Path: "./vendor/crds/"}},
		{Type: v1alpha1.DependencyTypeCRD, Local: &v1alpha1.LocalDependency{Path: "other/widgets.yaml"}},
	}
	if diff := cmp.Diff(wantDeps, proj.Spec.Dependencies); diff != "" {
		t.Errorf("project deps (-want +got):\n%s", diff)
	}

	// A missing path is an error.
	if err := m.AddDependency(context.Background(), localDep("missing")); err == nil {
		t.Error("expected an error for a missing path")
	}

	// Changing a CRD changes the recorded version, so schemas are regenerated.
	before := readLockPackages(t, schemaFS)
	if err := afero.WriteFile(projFS, "vendor/crds/things.yaml", []byte(configurationPackageYAML+"# changed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var ch async.EventChannel // nil channel; SendEvent is a no-op.
	if err := m.AddAll(context.Background(), ch); err != nil {
		t.Fatalf("AddAll: %v", err)
	}
	after := readLockPackages(t, schemaFS)
	if before["fs://vendor/crds"] == after["fs://vendor/crds"] {
		t.Error("version of changed directory was not updated")
	}
	if before["fs://other/widgets.yaml"] != after["fs://other/widgets.yaml"] {
		t.Error("version of unchanged file was updated")
	}
}

func readLockPackages(t *testing.T, schemaFS afero.Fs) map[string]string {
	t.Helper()
	bs, err := afero.ReadFile(schemaFS, ".lock.json")
	if err != nil {
		t.Fatalf("read lock: %v", err)
	}
	var lock struct {
		Packages map[string]string `json:"packages"`
	}
	if err := json.Unmarshal(bs, &lock); err != nil {
		t.Fatalf("unmarshal lock: %v", err)
	}
	return lock.Packages
}
