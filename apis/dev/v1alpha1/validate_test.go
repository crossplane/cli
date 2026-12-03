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

package v1alpha1

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	pkgmetav1 "github.com/crossplane/crossplane/apis/v2/pkg/meta/v1"
)

func TestValidate(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		input          *Project
		expectedErrors []string
	}{
		"MinimalValid": {
			input: &Project{
				Name: "my-project",
				Spec: ProjectSpec{
					Repository: "xpkg.upbound.io/acmeco/my-project",
				},
			},
		},
		"MaximalValid": {
			input: &Project{
				Name: "my-project",
				Spec: ProjectSpec{
					Repository: "xpkg.upbound.io/acmeco/my-project",
					ProjectPackageMetadata: ProjectPackageMetadata{
						Maintainer:  "Acme Corporation",
						Source:      "https://github.com/acmeco/my-project.git",
						License:     "Apache-2.0",
						Description: "I'm a unit test",
						Readme:      "Don't use me, I'm a unit test",
					},
					Crossplane: &pkgmetav1.CrossplaneConstraints{
						Version: ">=1.17.0",
					},
					Dependencies: []Dependency{{
						Type: "xpkg",
						Xpkg: &XpkgDependency{
							Package:    "xpkg.upbound.io/upbound/provider-aws-s3",
							Version:    ">=0.2.1",
							APIVersion: "pkg.crossplane.io/v1",
							Kind:       "Provider",
						},
					}},
					Paths: &ProjectPaths{
						APIs:       "apis/",
						Functions:  "functions/",
						Examples:   "examples/",
						Tests:      "tests/",
						Operations: "operations/",
					},
					Runtime: &Runtime{
						Registry: RegistryConfig{
							Storage: StorageConfig{
								Type: "bind",
							},
						},
						Kind: RuntimeKind{
							Config: RuntimeConfig{
								Path: "kind.yaml",
							},
							Internal: false,
							Network: RuntimeNetwork{
								AttachContainers: []string{
									"container-1",
								},
							},
						},
					},
					Architectures: []string{"arch1"},
				},
			},
		},
		"MissingName": {
			input: &Project{
				ObjectMeta: metav1.ObjectMeta{},
				Spec: ProjectSpec{
					Repository: "xpkg.upbound.io/acmeco/my-project",
				},
			},
			expectedErrors: []string{
				"name must not be empty",
			},
		},
		"MissingRepository": {
			input: &Project{
				Name: "my-project",
				Spec: ProjectSpec{},
			},
			expectedErrors: []string{
				"repository must not be empty",
			},
		},
		"AbsolutePaths": {
			input: &Project{
				Name: "my-project",
				Spec: ProjectSpec{
					Repository: "xpkg.upbound.io/acmeco/my-project",
					Paths: &ProjectPaths{
						APIs:       "/tmp/apis",
						Functions:  "/tmp/functions",
						Examples:   "/tmp/examples",
						Tests:      "/tmp/tests",
						Operations: "/tmp/operations",
					},
				},
			},
			expectedErrors: []string{
				"apis path must be relative",
				"functions path must be relative",
				"examples path must be relative",
				"tests path must be relative",
				"operations path must be relative",
			},
		},
		"EmptyArchitectures": {
			input: &Project{
				Name: "my-project",
				Spec: ProjectSpec{
					Repository:    "xpkg.upbound.io/acmeco/my-project",
					Architectures: []string{},
				},
			},
			expectedErrors: []string{
				"architectures must not be empty",
			},
		},
		"ValidSchemaLanguages": {
			input: &Project{
				Name: "my-project",
				Spec: ProjectSpec{
					Repository: "xpkg.upbound.io/acmeco/my-project",
					Schemas: &ProjectSchemas{
						Languages: []string{"python"},
					},
				},
			},
		},
		"EmptySchemaLanguages": {
			input: &Project{
				Name: "my-project",
				Spec: ProjectSpec{
					Repository: "xpkg.upbound.io/acmeco/my-project",
					Schemas: &ProjectSchemas{
						Languages: []string{},
					},
				},
			},
			expectedErrors: []string{
				"schemas.languages must not be empty when specified",
			},
		},
		"UnsupportedSchemaLanguage": {
			input: &Project{
				Name: "my-project",
				Spec: ProjectSpec{
					Repository: "xpkg.upbound.io/acmeco/my-project",
					Schemas: &ProjectSchemas{
						Languages: []string{"python", "fortran"},
					},
				},
			},
			expectedErrors: []string{
				`schemas.languages[1]: "fortran" is not a supported schema language`,
			},
		},
		"ValidAPIDependency": {
			input: &Project{
				Name: "my-project",
				Spec: ProjectSpec{
					Repository: "xpkg.upbound.io/acmeco/my-project",
					Dependencies: []Dependency{
						{
							Type: "crd",
							Git: &GitDependency{
								Repository: "https://github.com/crossplane/crossplane.git",
								Ref:        "v1.14.0",
								Path:       "cluster/crds",
							},
						},
					},
				},
			},
		},
		"ValidAPIDependencyLocal": {
			input: &Project{
				Name: "my-project",
				Spec: ProjectSpec{
					Repository: "xpkg.upbound.io/acmeco/my-project",
					Dependencies: []Dependency{
						{
							Type:  "crd",
							Local: &LocalDependency{Path: "vendor/crds"},
						},
					},
				},
			},
		},
		"ValidAPIDependencyLocalDotSlash": {
			input: &Project{
				Name: "my-project",
				Spec: ProjectSpec{
					Repository: "xpkg.upbound.io/acmeco/my-project",
					Dependencies: []Dependency{
						{
							Type:  "crd",
							Local: &LocalDependency{Path: "./vendor/crds"},
						},
					},
				},
			},
		},
		"InvalidAPIDependencyLocalEmptyPath": {
			input: &Project{
				Name: "my-project",
				Spec: ProjectSpec{
					Repository: "xpkg.upbound.io/acmeco/my-project",
					Dependencies: []Dependency{
						{
							Type:  "crd",
							Local: &LocalDependency{Path: ""},
						},
					},
				},
			},
			expectedErrors: []string{
				"dependency 0: local: path must not be empty",
			},
		},
		"InvalidAPIDependencyLocalAbsolutePath": {
			input: &Project{
				Name: "my-project",
				Spec: ProjectSpec{
					Repository: "xpkg.upbound.io/acmeco/my-project",
					Dependencies: []Dependency{
						{
							Type:  "crd",
							Local: &LocalDependency{Path: "/etc/crds"},
						},
					},
				},
			},
			expectedErrors: []string{
				"dependency 0: local: path must be relative to the project directory",
			},
		},
		"InvalidAPIDependencyLocalEscapesProject": {
			input: &Project{
				Name: "my-project",
				Spec: ProjectSpec{
					Repository: "xpkg.upbound.io/acmeco/my-project",
					Dependencies: []Dependency{
						{
							Type:  "crd",
							Local: &LocalDependency{Path: "../crds"},
						},
					},
				},
			},
			expectedErrors: []string{
				"dependency 0: local: path must not escape the project directory",
			},
		},
		"InvalidAPIDependencyLocalEscapesProjectNested": {
			input: &Project{
				Name: "my-project",
				Spec: ProjectSpec{
					Repository: "xpkg.upbound.io/acmeco/my-project",
					Dependencies: []Dependency{
						{
							Type:  "crd",
							Local: &LocalDependency{Path: "vendor/../../crds"},
						},
					},
				},
			},
			expectedErrors: []string{
				"dependency 0: local: path must not escape the project directory",
			},
		},
		"InvalidAPIDependencyNoType": {
			input: &Project{
				Name: "my-project",
				Spec: ProjectSpec{
					Repository: "xpkg.upbound.io/acmeco/my-project",
					Dependencies: []Dependency{
						{
							Git: &GitDependency{
								Repository: "https://github.com/crossplane/crossplane.git",
							},
						},
					},
				},
			},
			expectedErrors: []string{
				"dependency 0: type must not be empty",
			},
		},
		"InvalidAPIDependencyNoSource": {
			input: &Project{
				Name: "my-project",
				Spec: ProjectSpec{
					Repository: "xpkg.upbound.io/acmeco/my-project",
					Dependencies: []Dependency{
						{
							Type: "crd",
						},
					},
				},
			},
			expectedErrors: []string{
				"dependency 0: exactly one source (xpkg, git, http, local, k8s, or crossplane) must be specified",
			},
		},
		"InvalidAPIDependencyMultipleSources": {
			input: &Project{
				Name: "my-project",
				Spec: ProjectSpec{
					Repository: "xpkg.upbound.io/acmeco/my-project",
					Dependencies: []Dependency{
						{
							Type: "crd",
							Git: &GitDependency{
								Repository: "https://github.com/crossplane/crossplane.git",
							},
							HTTP: &HTTPDependency{
								URL: "https://example.com/api.yaml",
							},
						},
					},
				},
			},
			expectedErrors: []string{
				"dependency 0: exactly one source (xpkg, git, http, local, k8s, or crossplane) must be specified",
			},
		},
		"InvalidAPIDependencyGitEmptyRepository": {
			input: &Project{
				Name: "my-project",
				Spec: ProjectSpec{
					Repository: "xpkg.upbound.io/acmeco/my-project",
					Dependencies: []Dependency{
						{
							Type: "crd",
							Git: &GitDependency{
								Repository: "",
							},
						},
					},
				},
			},
			expectedErrors: []string{
				"dependency 0: git: repository must not be empty",
			},
		},
		"InvalidAPIDependencyHTTPEmptyURL": {
			input: &Project{
				Name: "my-project",
				Spec: ProjectSpec{
					Repository: "xpkg.upbound.io/acmeco/my-project",
					Dependencies: []Dependency{
						{
							Type: "crd",
							HTTP: &HTTPDependency{
								URL: "",
							},
						},
					},
				},
			},
			expectedErrors: []string{
				"dependency 0: http: url must not be empty",
			},
		},
		"InvalidAPIDependencyK8sEmptyVersion": {
			input: &Project{
				Name: "my-project",
				Spec: ProjectSpec{
					Repository: "xpkg.upbound.io/acmeco/my-project",
					Dependencies: []Dependency{
						{
							Type: "k8s",
							K8s: &K8sDependency{
								Version: "",
							},
						},
					},
				},
			},
			expectedErrors: []string{
				"dependency 0: k8s: version must not be empty",
			},
		},
		"ValidDirectoryFunction": {
			input: &Project{
				Name: "my-project",
				Spec: ProjectSpec{
					Repository: "xpkg.upbound.io/acmeco/my-project",
					Functions: []Function{{
						Source:    FunctionSourceDirectory,
						Directory: &FunctionDirectory{Name: "fn-one"},
					}},
				},
			},
		},
		"ValidTarballFunction": {
			input: &Project{
				Name: "my-project",
				Spec: ProjectSpec{
					Repository: "xpkg.upbound.io/acmeco/my-project",
					Functions: []Function{{
						Source:  FunctionSourceTarball,
						Tarball: &FunctionTarball{Name: "fn-two", PathPrefix: "build/fn-two"},
					}},
				},
			},
		},
		"FunctionMissingSource": {
			input: &Project{
				Name: "my-project",
				Spec: ProjectSpec{
					Repository: "xpkg.upbound.io/acmeco/my-project",
					Functions: []Function{{
						Directory: &FunctionDirectory{Name: "fn-one"},
					}},
				},
			},
			expectedErrors: []string{
				"function 0: source must not be empty",
			},
		},
		"FunctionUnknownSource": {
			input: &Project{
				Name: "my-project",
				Spec: ProjectSpec{
					Repository: "xpkg.upbound.io/acmeco/my-project",
					Functions: []Function{{
						Source:    "Mystery",
						Directory: &FunctionDirectory{Name: "fn-one"},
					}},
				},
			},
			expectedErrors: []string{
				`function 0: source "Mystery" is not supported`,
			},
		},
		"FunctionDirectorySourceMissingDirectory": {
			input: &Project{
				Name: "my-project",
				Spec: ProjectSpec{
					Repository: "xpkg.upbound.io/acmeco/my-project",
					Functions: []Function{{
						Source:  FunctionSourceDirectory,
						Tarball: &FunctionTarball{Name: "fn-one", PathPrefix: "build/fn-one"},
					}},
				},
			},
			expectedErrors: []string{
				`function 0: directory: source "Directory" requires the directory field to be set`,
			},
		},
		"FunctionTarballSourceMissingTarball": {
			input: &Project{
				Name: "my-project",
				Spec: ProjectSpec{
					Repository: "xpkg.upbound.io/acmeco/my-project",
					Functions: []Function{{
						Source:    FunctionSourceTarball,
						Directory: &FunctionDirectory{Name: "fn-one"},
					}},
				},
			},
			expectedErrors: []string{
				`function 0: tarball: source "Tarball" requires the tarball field to be set`,
			},
		},
		"FunctionMultipleSources": {
			input: &Project{
				Name: "my-project",
				Spec: ProjectSpec{
					Repository: "xpkg.upbound.io/acmeco/my-project",
					Functions: []Function{{
						Source:    FunctionSourceDirectory,
						Directory: &FunctionDirectory{Name: "fn-one"},
						Tarball:   &FunctionTarball{Name: "fn-one", PathPrefix: "build/fn-one"},
					}},
				},
			},
			expectedErrors: []string{
				"function 0: exactly one source (directory or tarball) must be specified",
			},
		},
		"FunctionDirectoryEmptyName": {
			input: &Project{
				Name: "my-project",
				Spec: ProjectSpec{
					Repository: "xpkg.upbound.io/acmeco/my-project",
					Functions: []Function{{
						Source:    FunctionSourceDirectory,
						Directory: &FunctionDirectory{},
					}},
				},
			},
			expectedErrors: []string{
				"function 0: directory: name must not be empty",
			},
		},
		"FunctionTarballEmptyPathPrefix": {
			input: &Project{
				Name: "my-project",
				Spec: ProjectSpec{
					Repository: "xpkg.upbound.io/acmeco/my-project",
					Functions: []Function{{
						Source:  FunctionSourceTarball,
						Tarball: &FunctionTarball{Name: "fn-one"},
					}},
				},
			},
			expectedErrors: []string{
				"function 0: tarball: pathPrefix must not be empty",
			},
		},
		"FunctionTarballAbsolutePathPrefix": {
			input: &Project{
				Name: "my-project",
				Spec: ProjectSpec{
					Repository: "xpkg.upbound.io/acmeco/my-project",
					Functions: []Function{{
						Source:  FunctionSourceTarball,
						Tarball: &FunctionTarball{Name: "fn-one", PathPrefix: "/abs/prefix"},
					}},
				},
			},
			expectedErrors: []string{
				"function 0: tarball: pathPrefix must be relative",
			},
		},
		"FunctionDuplicateName": {
			input: &Project{
				Name: "my-project",
				Spec: ProjectSpec{
					Repository: "xpkg.upbound.io/acmeco/my-project",
					Functions: []Function{
						{Source: FunctionSourceDirectory, Directory: &FunctionDirectory{Name: "shared"}},
						{Source: FunctionSourceTarball, Tarball: &FunctionTarball{Name: "shared", PathPrefix: "build/shared"}},
					},
				},
			},
			expectedErrors: []string{
				`function 1: name "shared" is already used by function 0`,
			},
		},
		"ValidRuntimeConfig": {
			input: &Project{
				Name: "my-project",
				Spec: ProjectSpec{
					Repository: "xpkg.upbound.io/acmeco/my-project",
					Runtime: &Runtime{
						Registry: RegistryConfig{
							Storage: StorageConfig{
								Type: "bind",
							},
						},
					},
				},
			},
		},
		"InvalidRuntimeConfig": {
			input: &Project{
				Name: "my-project",
				Spec: ProjectSpec{
					Repository: "xpkg.upbound.io/acmeco/my-project",
					Runtime: &Runtime{
						Kind: RuntimeKind{
							Config: RuntimeConfig{
								Path: "/tmp/kind.yaml",
							},
							CABundlePath: "/etc/ssl/certs/proxy-ca.pem",
						},
						Registry: RegistryConfig{
							Storage: StorageConfig{
								Type: "invalid",
							},
						},
					},
				},
			},
			expectedErrors: []string{
				fmt.Sprintf(`"invalid" is not a supported storage type; set it to one of %v`, SupportedStorageTypes()),
				"runtime kind config path must be relative",
				"runtime kind CA bundle path must be relative",
			},
		},
		"InvalidRuntimeCrossplaneConfig": {
			input: &Project{
				Name: "my-project",
				Spec: ProjectSpec{
					Repository: "xpkg.upbound.io/acmeco/my-project",
					Runtime: &Runtime{
						Crossplane: RuntimeCrossplane{
							ExtraHelmValues: json.RawMessage(`"this is just a string"`),
						},
					},
				},
			},
			expectedErrors: []string{
				"extraHelmValues must be a map",
			},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			err := tc.input.Validate()
			if len(tc.expectedErrors) == 0 {
				if err != nil {
					t.Errorf("Validate(): unexpected error: %v", err)
				}
				return
			}
			for _, expected := range tc.expectedErrors {
				if err == nil || !strings.Contains(err.Error(), expected) {
					t.Errorf("Validate(): expected error containing %q, got %v", expected, err)
				}
			}
		})
	}
}

func TestDefault(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		input *Project
		want  *Project
	}{
		"FullySpecified": {
			input: &Project{
				Name: "my-project",
				Spec: ProjectSpec{
					Repository: "xpkg.upbound.io/acmeco/my-project",
					ProjectPackageMetadata: ProjectPackageMetadata{
						Maintainer:  "Acme Corporation",
						Source:      "https://github.com/acmeco/my-project.git",
						License:     "Apache-2.0",
						Description: "I'm a unit test",
						Readme:      "Don't use me, I'm a unit test",
					},
					Crossplane: &pkgmetav1.CrossplaneConstraints{
						Version: ">=1.17.0",
					},
					Dependencies: []Dependency{{
						Type: "xpkg",
						Xpkg: &XpkgDependency{
							Package:    "xpkg.upbound.io/upbound/provider-aws-s3",
							Version:    ">=0.2.1",
							APIVersion: "pkg.crossplane.io/v1",
							Kind:       "Provider",
						},
					}},
					Paths: &ProjectPaths{
						APIs:       "not-default-apis/",
						Functions:  "not-default-functions/",
						Examples:   "not-default-examples/",
						Tests:      "not-default-tests/",
						Operations: "not-default-operations/",
					},
					Architectures: []string{"arch1"},
				},
			},
			want: &Project{
				Name: "my-project",
				Spec: ProjectSpec{
					Repository: "xpkg.upbound.io/acmeco/my-project",
					ProjectPackageMetadata: ProjectPackageMetadata{
						Maintainer:  "Acme Corporation",
						Source:      "https://github.com/acmeco/my-project.git",
						License:     "Apache-2.0",
						Description: "I'm a unit test",
						Readme:      "Don't use me, I'm a unit test",
					},
					Crossplane: &pkgmetav1.CrossplaneConstraints{
						Version: ">=1.17.0",
					},
					Dependencies: []Dependency{{
						Type: "xpkg",
						Xpkg: &XpkgDependency{
							Package:    "xpkg.upbound.io/upbound/provider-aws-s3",
							Version:    ">=0.2.1",
							APIVersion: "pkg.crossplane.io/v1",
							Kind:       "Provider",
						},
					}},
					Paths: &ProjectPaths{
						APIs:       "not-default-apis/",
						Functions:  "not-default-functions/",
						Examples:   "not-default-examples/",
						Tests:      "not-default-tests/",
						Operations: "not-default-operations/",
						Schemas:    "schemas",
					},
					Architectures: []string{"arch1"},
					Runtime: &Runtime{
						Registry: RegistryConfig{
							Storage: StorageConfig{Type: string(StorageTypeBindMount)},
						},
					},
				},
			},
		},
		"MinimalValid": {
			input: &Project{
				Name: "my-project",
				Spec: ProjectSpec{
					Repository: "xpkg.upbound.io/acmeco/my-project",
				},
			},
			want: &Project{
				Name: "my-project",
				Spec: ProjectSpec{
					Repository: "xpkg.upbound.io/acmeco/my-project",
					Paths: &ProjectPaths{
						APIs:       "apis",
						Examples:   "examples",
						Functions:  "functions",
						Tests:      "tests",
						Operations: "operations",
						Schemas:    "schemas",
					},
					Architectures: []string{"amd64", "arm64"},
					Runtime: &Runtime{
						Registry: RegistryConfig{
							Storage: StorageConfig{Type: string(StorageTypeBindMount)},
						},
					},
				},
			},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			tc.input.Default()
			if diff := cmp.Diff(tc.want, tc.input); diff != "" {
				t.Errorf("Default(): -want, +got:\n%s", diff)
			}
		})
	}
}
