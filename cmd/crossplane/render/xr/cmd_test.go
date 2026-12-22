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

package xr

import (
	"bytes"
	"context"
	"io"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/alecthomas/kong"
	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"
	"github.com/spf13/afero"
	"google.golang.org/protobuf/types/known/structpb"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"

	"github.com/crossplane/crossplane-runtime/v2/pkg/errors"
	"github.com/crossplane/crossplane-runtime/v2/pkg/logging"
	ucomposite "github.com/crossplane/crossplane-runtime/v2/pkg/resource/unstructured/composite"

	apiextensionsv1 "github.com/crossplane/crossplane/apis/v2/apiextensions/v1"
	pkgv1 "github.com/crossplane/crossplane/apis/v2/pkg/v1"

	"github.com/crossplane/cli/v2/internal/config"
	"github.com/crossplane/cli/v2/internal/terminal"
	"github.com/crossplane/cli/v2/pkg/render"
	renderv1alpha1 "github.com/crossplane/cli/v2/proto/render/v1alpha1"

	_ "embed"
)

//go:embed testdata/cmd/xr.yaml
var xrYAML string

//go:embed testdata/cmd/xr-extra-spec.yaml
var xrWithExtraSpecYAML string

//go:embed testdata/cmd/xr-wrong-kind.yaml
var xrWrongKindYAML string

//go:embed testdata/cmd/xr-wrong-apiversion.yaml
var xrWrongAPIVersionYAML string

//go:embed testdata/cmd/xr-with-selector.yaml
var xrWithSelectorYAML string

//go:embed testdata/cmd/composition.yaml
var compositionYAML string

//go:embed testdata/cmd/composition-label-mismatch.yaml
var compositionLabelMismatchYAML string

//go:embed testdata/cmd/composition-not-pipeline.yaml
var compositionNotPipelineYAML string

//go:embed testdata/cmd/composition-oci.yaml
var compositionOCIYAML string

//go:embed testdata/cmd/composition-oci-only.yaml
var compositionOCIOnlyYAML string

//go:embed testdata/cmd/composition-oci-invalid.yaml
var compositionOCIInvalidYAML string

//go:embed testdata/cmd/functions.yaml
var functionsYAML string

//go:embed testdata/cmd/output/oci.yaml
var ociOutput string

//go:embed testdata/cmd/output/success.yaml
var successOutput string

//go:embed testdata/cmd/output/include-function-results.yaml
var includeFunctionResultsOutput string

//go:embed testdata/cmd/output/include-full-xr.yaml
var includeFullXROutput string

//go:embed testdata/cmd/output/include-deleted-resources.yaml
var includeDeletedResourcesOutput string

//go:embed testdata/cmd/xrd.yaml
var xrdYAML string

func newEngineFunc(engine render.Engine) func(*render.EngineFlags, logging.Logger) render.Engine {
	return func(*render.EngineFlags, logging.Logger) render.Engine {
		return engine
	}
}

// newTestFS builds an in-memory filesystem seeded with the default happy-path
// fixtures. Entries in extra are overlaid on top; an entry with an empty value
// removes the file from the FS.
func newTestFS(extra map[string]string) afero.Fs {
	files := map[string]*fstest.MapFile{
		"xr.yaml":          {Data: []byte(xrYAML)},
		"composition.yaml": {Data: []byte(compositionYAML)},
		"functions.yaml":   {Data: []byte(functionsYAML)},
	}
	for k, v := range extra {
		if v == "" {
			delete(files, k)
			continue
		}
		files[k] = &fstest.MapFile{Data: []byte(v)}
	}
	return afero.FromIOFS{FS: fstest.MapFS(files)}
}

const ociRef = "xpkg.crossplane.io/example/function-oci@sha256:1234567890abcdef1234567890abcdef1234567890abcdef1234567890abcdef"

// checkFunctions returns a render function that checks the render request
// contains the wanted function inputs, then echoes the request's XR.
func checkFunctions(t *testing.T, want map[string]string) func(context.Context, *renderv1alpha1.RenderRequest) (*renderv1alpha1.RenderResponse, error) {
	t.Helper()
	return func(ctx context.Context, req *renderv1alpha1.RenderRequest) (*renderv1alpha1.RenderResponse, error) {
		got := map[string]string{}
		for _, fn := range req.GetComposite().GetFunctions() {
			got[fn.GetName()] = fn.GetAddress()
		}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("render request functions: -want, +got:\n%s", diff)
		}
		return (&render.MockEngine{}).Render(ctx, req)
	}
}

func mustNewStruct(t *testing.T, data map[string]any) *structpb.Struct {
	t.Helper()
	s, err := structpb.NewStruct(data)
	if err != nil {
		t.Fatalf("structpb.NewStruct: %v", err)
	}
	return s
}

func fillResourceRefs(t *testing.T, xr *structpb.Struct) *structpb.Struct {
	t.Helper()

	xr.Fields["spec"] = structpb.NewStructValue(mustNewStruct(t, map[string]any{
		"crossplane": map[string]any{
			"resourceRefs": "these are the resource refs",
		},
	}))

	return xr
}

const deletedXRYAML = `apiVersion: nop.example.org/v1alpha1
kind: XNopResource
metadata:
  name: test-render
  deletionTimestamp: "2026-01-01T00:00:00Z"
spec:
  coolField: "I'm cool!"
`

func TestCmdRun(t *testing.T) {
	// Run leases this run in the user's cache directory, and reaps the dead
	// runs it finds there; keep both off the developer's real one.
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())

	type args struct {
		cmd Cmd
	}
	type want struct {
		err    error
		stdout string
	}
	cases := map[string]struct {
		reason string
		args   args
		want   want
	}{
		"Success": {
			reason: "Happy path: load fixtures, render, and emit YAML for the composite and one composed resource.",
			args: args{
				cmd: Cmd{
					CompositeResource: "xr.yaml",
					Composition:       "composition.yaml",
					Functions:         "functions.yaml",
					Timeout:           time.Minute,
					fs:                newTestFS(nil),
					newEngine: newEngineFunc(&render.MockEngine{
						MockRender: func(_ context.Context, req *renderv1alpha1.RenderRequest) (*renderv1alpha1.RenderResponse, error) {
							return &renderv1alpha1.RenderResponse{
								Output: &renderv1alpha1.RenderResponse_Composite{
									Composite: &renderv1alpha1.CompositeOutput{
										CompositeResource: fillResourceRefs(t, req.GetComposite().GetCompositeResource()),
										ComposedResources: []*structpb.Struct{
											mustNewStruct(t, map[string]any{
												"apiVersion": "example.org/v1alpha1",
												"kind":       "ComposedResource",
												"metadata": map[string]any{
													"name": "composed-foo",
													"annotations": map[string]any{
														"crossplane.io/composition-resource-name": "composed-foo",
													},
												},
												"spec": map[string]any{"coolField": "composed!"},
											}),
										},
									},
								},
							}, nil
						},
					}),
				},
			},
			want: want{
				stdout: successOutput,
			},
		},
		"LoadCompositeResourceError": {
			reason: "Missing XR file should return a wrapped load error.",
			args: args{
				cmd: Cmd{
					CompositeResource: "missing.yaml",
					Composition:       "composition.yaml",
					Functions:         "functions.yaml",
					Timeout:           time.Minute,
					fs:                newTestFS(nil),
				},
			},
			want: want{
				err: cmpopts.AnyError,
			},
		},
		"LoadCompositionError": {
			reason: "Missing Composition file should return a wrapped load error.",
			args: args{
				cmd: Cmd{
					CompositeResource: "xr.yaml",
					Composition:       "missing.yaml",
					Functions:         "functions.yaml",
					Timeout:           time.Minute,
					fs:                newTestFS(nil),
				},
			},
			want: want{err: cmpopts.AnyError},
		},
		"CompositeTypeRefKindMismatch": {
			reason: "XR kind must match Composition's compositeTypeRef.kind.",
			args: args{
				cmd: Cmd{
					CompositeResource: "xr.yaml",
					Composition:       "composition.yaml",
					Functions:         "functions.yaml",
					Timeout:           time.Minute,
					fs:                newTestFS(map[string]string{"xr.yaml": xrWrongKindYAML}),
				},
			},
			want: want{err: cmpopts.AnyError},
		},
		"CompositeTypeRefAPIVersionMismatch": {
			reason: "XR apiVersion must match Composition's compositeTypeRef.apiVersion.",
			args: args{
				cmd: Cmd{
					CompositeResource: "xr.yaml",
					Composition:       "composition.yaml",
					Functions:         "functions.yaml",
					Timeout:           time.Minute,
					fs:                newTestFS(map[string]string{"xr.yaml": xrWrongAPIVersionYAML}),
				},
			},
			want: want{err: cmpopts.AnyError},
		},
		"MatchLabelMissing": {
			reason: "Composition must carry every label declared in the XR's compositionSelector.matchLabels.",
			args: args{
				cmd: Cmd{
					CompositeResource: "xr.yaml",
					Composition:       "composition.yaml",
					Functions:         "functions.yaml",
					Timeout:           time.Minute,
					fs:                newTestFS(map[string]string{"xr.yaml": xrWithSelectorYAML}),
				},
			},
			want: want{err: cmpopts.AnyError},
		},
		"MatchLabelMismatch": {
			reason: "Composition's label value must equal the XR's matchLabels value.",
			args: args{
				cmd: Cmd{
					CompositeResource: "xr.yaml",
					Composition:       "composition.yaml",
					Functions:         "functions.yaml",
					Timeout:           time.Minute,
					fs: newTestFS(map[string]string{
						"xr.yaml":          xrWithSelectorYAML,
						"composition.yaml": compositionLabelMismatchYAML,
					}),
				},
			},
			want: want{err: cmpopts.AnyError},
		},
		"NotPipelineMode": {
			reason: "render only supports Composition function pipelines.",
			args: args{
				cmd: Cmd{
					CompositeResource: "xr.yaml",
					Composition:       "composition.yaml",
					Functions:         "functions.yaml",
					Timeout:           time.Minute,
					fs:                newTestFS(map[string]string{"composition.yaml": compositionNotPipelineYAML}),
				},
			},
			want: want{err: cmpopts.AnyError},
		},
		"LoadFunctionsError": {
			reason: "Missing functions file should return a wrapped load error.",
			args: args{
				cmd: Cmd{
					CompositeResource: "xr.yaml",
					Composition:       "composition.yaml",
					Functions:         "missing.yaml",
					Timeout:           time.Minute,
					fs:                newTestFS(nil),
				},
			},
			want: want{err: cmpopts.AnyError},
		},
		"InvalidAnnotationOverride": {
			reason: "Function annotation overrides must be in key=value form.",
			args: args{
				cmd: Cmd{
					CompositeResource:   "xr.yaml",
					Composition:         "composition.yaml",
					Functions:           "functions.yaml",
					FunctionAnnotations: []string{"not-a-key-value"},
					Timeout:             time.Minute,
					fs:                  newTestFS(nil),
				},
			},
			want: want{err: cmpopts.AnyError},
		},
		"FunctionAnnotationNetworkDefaultsEngineNetwork": {
			reason: "A runtime Docker network supplied by --function-annotations should default the Crossplane engine Docker network before the engine is created.",
			args: args{
				cmd: Cmd{
					CompositeResource:   "xr.yaml",
					Composition:         "composition.yaml",
					Functions:           "functions.yaml",
					FunctionAnnotations: []string{render.AnnotationKeyRuntimeDockerNetwork + "=override-network"},
					Timeout:             time.Minute,
					fs:                  newTestFS(nil),
					newEngine: func(flags *render.EngineFlags, _ logging.Logger) render.Engine {
						if diff := cmp.Diff("override-network", flags.CrossplaneDockerNetwork); diff != "" {
							t.Errorf("CrossplaneDockerNetwork: -want, +got:\n%s", diff)
						}
						return &render.MockEngine{
							MockSetup: func(_ context.Context, _ []pkgv1.Function) (func(), error) {
								return func() {}, errors.New("setup blew up")
							},
						}
					},
				},
			},
			want: want{err: cmpopts.AnyError},
		},
		"LoadXRDError": {
			reason: "Missing XRD file should return a wrapped load error.",
			args: args{
				cmd: Cmd{
					CompositeResource: "xr.yaml",
					Composition:       "composition.yaml",
					Functions:         "functions.yaml",
					XRD:               "missing.yaml",
					Timeout:           time.Minute,
					fs:                newTestFS(nil),
				},
			},
			want: want{err: cmpopts.AnyError},
		},
		"LoadFunctionCredentialsError": {
			reason: "Missing function credentials file should return a wrapped load error.",
			args: args{
				cmd: Cmd{
					CompositeResource:   "xr.yaml",
					Composition:         "composition.yaml",
					Functions:           "functions.yaml",
					FunctionCredentials: "missing.yaml",
					Timeout:             time.Minute,
					fs:                  newTestFS(nil),
				},
			},
			want: want{err: cmpopts.AnyError},
		},
		"LoadObservedResourcesError": {
			reason: "Missing observed resources file should return a wrapped load error.",
			args: args{
				cmd: Cmd{
					CompositeResource: "xr.yaml",
					Composition:       "composition.yaml",
					Functions:         "functions.yaml",
					ObservedResources: "missing.yaml",
					Timeout:           time.Minute,
					fs:                newTestFS(nil),
				},
			},
			want: want{err: cmpopts.AnyError},
		},
		"LoadRequiredResourcesError": {
			reason: "Missing required resources file should return a wrapped load error.",
			args: args{
				cmd: Cmd{
					CompositeResource: "xr.yaml",
					Composition:       "composition.yaml",
					Functions:         "functions.yaml",
					RequiredResources: []string{"missing.yaml"},
					Timeout:           time.Minute,
					fs:                newTestFS(nil),
				},
			},
			want: want{err: cmpopts.AnyError},
		},
		"MultipleRequiredResourcesFirstMissing": {
			reason: "An error loading the first of multiple --required-resources files should propagate, not be silently dropped.",
			args: args{
				cmd: Cmd{
					CompositeResource: "xr.yaml",
					Composition:       "composition.yaml",
					Functions:         "functions.yaml",
					RequiredResources: []string{"missing.yaml", "resources-b.yaml"},
					Timeout:           time.Minute,
					fs: newTestFS(map[string]string{
						"resources-b.yaml": "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: resource-b\n",
					}),
				},
			},
			want: want{err: cmpopts.AnyError},
		},
		"MultipleExtraResourcesFirstMissing": {
			reason: "An error loading the first of multiple --extra-resources files should propagate, not be silently dropped.",
			args: args{
				cmd: Cmd{
					CompositeResource: "xr.yaml",
					Composition:       "composition.yaml",
					Functions:         "functions.yaml",
					ExtraResources:    []string{"missing.yaml", "resources-b.yaml"},
					Timeout:           time.Minute,
					fs: newTestFS(map[string]string{
						"resources-b.yaml": "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: resource-b\n",
					}),
				},
			},
			want: want{err: cmpopts.AnyError},
		},
		"LoadRequiredSchemasError": {
			reason: "Missing required schemas directory should return a wrapped load error.",
			args: args{
				cmd: Cmd{
					CompositeResource: "xr.yaml",
					Composition:       "composition.yaml",
					Functions:         "functions.yaml",
					RequiredSchemas:   "missing",
					Timeout:           time.Minute,
					fs:                newTestFS(nil),
				},
			},
			want: want{err: cmpopts.AnyError},
		},
		"EngineSetupError": {
			reason: "Engine.Setup failures should propagate.",
			args: args{
				cmd: Cmd{
					CompositeResource: "xr.yaml",
					Composition:       "composition.yaml",
					Functions:         "functions.yaml",
					Timeout:           time.Minute,
					fs:                newTestFS(nil),
					newEngine: newEngineFunc(&render.MockEngine{
						MockSetup: func(_ context.Context, _ []pkgv1.Function) (func(), error) {
							return func() {}, errors.New("setup blew up")
						},
					}),
				},
			},
			want: want{err: cmpopts.AnyError},
		},
		"EngineRenderError": {
			reason: "Engine.Render failures should be wrapped.",
			args: args{
				cmd: Cmd{
					CompositeResource: "xr.yaml",
					Composition:       "composition.yaml",
					Functions:         "functions.yaml",
					Timeout:           time.Minute,
					fs:                newTestFS(nil),
					newEngine: newEngineFunc(&render.MockEngine{
						MockRender: func(_ context.Context, _ *renderv1alpha1.RenderRequest) (*renderv1alpha1.RenderResponse, error) {
							return nil, errors.New("render blew up")
						},
					}),
				},
			},
			want: want{err: cmpopts.AnyError},
		},
		"RenderResponseMissingComposite": {
			reason: "A RenderResponse without a composite output should error.",
			args: args{
				cmd: Cmd{
					CompositeResource: "xr.yaml",
					Composition:       "composition.yaml",
					Functions:         "functions.yaml",
					Timeout:           time.Minute,
					fs:                newTestFS(nil),
					newEngine: newEngineFunc(&render.MockEngine{
						MockRender: func(_ context.Context, _ *renderv1alpha1.RenderRequest) (*renderv1alpha1.RenderResponse, error) {
							return &renderv1alpha1.RenderResponse{}, nil
						},
					}),
				},
			},
			want: want{err: cmpopts.AnyError},
		},
		"IncludeFunctionResults": {
			reason: "When --include-function-results is set, Result documents should appear in stdout.",
			args: args{
				cmd: Cmd{
					CompositeResource:      "xr.yaml",
					Composition:            "composition.yaml",
					Functions:              "functions.yaml",
					IncludeFunctionResults: true,
					Timeout:                time.Minute,
					fs:                     newTestFS(nil),
					newEngine: newEngineFunc(&render.MockEngine{
						MockRender: func(_ context.Context, req *renderv1alpha1.RenderRequest) (*renderv1alpha1.RenderResponse, error) {
							return &renderv1alpha1.RenderResponse{
								Output: &renderv1alpha1.RenderResponse_Composite{
									Composite: &renderv1alpha1.CompositeOutput{
										CompositeResource: fillResourceRefs(t, req.GetComposite().GetCompositeResource()),
										Events: []*renderv1alpha1.Event{{
											Type:    "Normal",
											Reason:  "Hello",
											Message: "function says hi",
										}},
									},
								},
							}, nil
						},
					}),
				},
			},
			want: want{
				stdout: includeFunctionResultsOutput,
			},
		},
		"EnableFunctionControlledDeletion": {
			reason: "--enable-function-controlled-deletion should enable function-controlled deletion in the render engine.",
			args: args{
				cmd: Cmd{
					CompositeResource:                "xr.yaml",
					Composition:                      "composition.yaml",
					Functions:                        "functions.yaml",
					EnableFunctionControlledDeletion: true,
					Timeout:                          time.Minute,
					fs:                               newTestFS(nil),
					newEngine: func(f *render.EngineFlags, _ logging.Logger) render.Engine {
						return &render.MockEngine{
							MockRender: func(_ context.Context, req *renderv1alpha1.RenderRequest) (*renderv1alpha1.RenderResponse, error) {
								if !f.FunctionControlledDeletion {
									return nil, errors.New("function-controlled deletion isn't enabled")
								}
								return &renderv1alpha1.RenderResponse{
									Output: &renderv1alpha1.RenderResponse_Composite{
										Composite: &renderv1alpha1.CompositeOutput{
											CompositeResource: fillResourceRefs(t, req.GetComposite().GetCompositeResource()),
										},
									},
								}, nil
							},
						}
					},
				},
			},
			want: want{
				stdout: `---
apiVersion: nop.example.org/v1alpha1
kind: XNopResource
metadata:
  name: test-render
spec:
  crossplane:
    resourceRefs: these are the resource refs
`,
			},
		},
		"ObservedResourcesFromRenderOutput": {
			reason: "Render's output passed as observed resources should send only the composed resources to the engine, without the XR or render's own documents.",
			args: args{
				cmd: Cmd{
					CompositeResource: "xr.yaml",
					Composition:       "composition.yaml",
					Functions:         "functions.yaml",
					ObservedResources: "observed.yaml",
					Timeout:           time.Minute,
					fs: newTestFS(map[string]string{"observed.yaml": `---
apiVersion: nop.example.org/v1alpha1
kind: XNopResource
metadata:
  name: test-render
---
apiVersion: example.org/v1alpha1
kind: ComposedResource
metadata:
  name: composed-foo
---
apiVersion: render.crossplane.io/v1beta1
kind: DeletedResource
resource:
  apiVersion: example.org/v1alpha1
  kind: ComposedResource
  metadata:
    name: composed-bar
`}),
					newEngine: newEngineFunc(&render.MockEngine{
						MockRender: func(_ context.Context, req *renderv1alpha1.RenderRequest) (*renderv1alpha1.RenderResponse, error) {
							names := make([]string, 0, len(req.GetComposite().GetObservedResources()))
							for _, o := range req.GetComposite().GetObservedResources() {
								names = append(names, o.GetFields()["kind"].GetStringValue()+"/"+o.GetFields()["metadata"].GetStructValue().GetFields()["name"].GetStringValue())
							}
							if diff := cmp.Diff([]string{"ComposedResource/composed-foo"}, names); diff != "" {
								return nil, errors.Errorf("observed resources: -want, +got:\n%s", diff)
							}
							return &renderv1alpha1.RenderResponse{
								Output: &renderv1alpha1.RenderResponse_Composite{
									Composite: &renderv1alpha1.CompositeOutput{
										CompositeResource: fillResourceRefs(t, req.GetComposite().GetCompositeResource()),
									},
								},
							}, nil
						},
					}),
				},
			},
			want: want{
				stdout: `---
apiVersion: nop.example.org/v1alpha1
kind: XNopResource
metadata:
  name: test-render
spec:
  crossplane:
    resourceRefs: these are the resource refs
`,
			},
		},
		"IncludeFullXRDeletedDone": {
			reason: "With --include-full-xr, the input XR's finalizers shouldn't survive the merge once Crossplane is done deleting the XR.",
			args: args{
				cmd: Cmd{
					CompositeResource: "xr.yaml",
					Composition:       "composition.yaml",
					Functions:         "functions.yaml",
					IncludeFullXR:     true,
					Timeout:           time.Minute,
					fs:                newTestFS(map[string]string{"xr.yaml": strings.Replace(deletedXRYAML, "metadata:\n", "metadata:\n  finalizers:\n  - composite.apiextensions.crossplane.io\n", 1)}),
					newEngine: newEngineFunc(&render.MockEngine{
						// Crossplane is done deleting the XR, so the rendered
						// XR has no finalizers.
						MockRender: func(_ context.Context, req *renderv1alpha1.RenderRequest) (*renderv1alpha1.RenderResponse, error) {
							xr := fillResourceRefs(t, req.GetComposite().GetCompositeResource())
							delete(xr.GetFields()["metadata"].GetStructValue().GetFields(), "finalizers")
							return &renderv1alpha1.RenderResponse{
								Output: &renderv1alpha1.RenderResponse_Composite{
									Composite: &renderv1alpha1.CompositeOutput{CompositeResource: xr},
								},
							}, nil
						},
					}),
				},
			},
			want: want{
				stdout: `---
apiVersion: nop.example.org/v1alpha1
kind: XNopResource
metadata:
  deletionTimestamp: "2026-01-01T00:00:00Z"
  name: test-render
spec:
  coolField: I'm cool!
  crossplane:
    resourceRefs: these are the resource refs
`,
			},
		},
		"IncludeDeletedResources": {
			reason: "When --include-deleted-resources is set, the resources Crossplane deleted should appear in stdout as DeletedResource documents, sorted by composition-resource-name.",
			args: args{
				cmd: Cmd{
					CompositeResource:       "xr.yaml",
					Composition:             "composition.yaml",
					Functions:               "functions.yaml",
					IncludeDeletedResources: true,
					Timeout:                 time.Minute,
					fs:                      newTestFS(nil),
					newEngine: newEngineFunc(&render.MockEngine{
						MockRender: func(_ context.Context, req *renderv1alpha1.RenderRequest) (*renderv1alpha1.RenderResponse, error) {
							return &renderv1alpha1.RenderResponse{
								Output: &renderv1alpha1.RenderResponse_Composite{
									Composite: &renderv1alpha1.CompositeOutput{
										CompositeResource: fillResourceRefs(t, req.GetComposite().GetCompositeResource()),
										DeletedResources: []*structpb.Struct{
											mustNewStruct(t, map[string]any{
												"apiVersion": "example.org/v1alpha1",
												"kind":       "ComposedResource",
												"metadata": map[string]any{
													"name":        "composed-second",
													"annotations": map[string]any{"crossplane.io/composition-resource-name": "resource-a"},
												},
											}),
											mustNewStruct(t, map[string]any{
												"apiVersion": "example.org/v1alpha1",
												"kind":       "ComposedResource",
												"metadata": map[string]any{
													"name":        "composed-first",
													"annotations": map[string]any{"crossplane.io/composition-resource-name": "resource-b"},
												},
											}),
										},
									},
								},
							}, nil
						},
					}),
				},
			},
			want: want{
				stdout: includeDeletedResourcesOutput,
			},
		},
		"MissingFunctionsArgNoProject": {
			reason: "Omitting the Functions arg without a project file should return a clear error.",
			args: args{
				cmd: Cmd{
					CompositeResource: "xr.yaml",
					Composition:       "composition.yaml",
					// Functions intentionally empty.
					ProjectFile: "/nonexistent/path/crossplane-project.yaml",
					Timeout:     time.Minute,
					fs:          newTestFS(nil),
					newEngine:   newEngineFunc(&render.MockEngine{}),
				},
			},
			want: want{err: cmpopts.AnyError},
		},
		"OCIFunction": {
			reason: "Pipeline steps that reference a function by OCI reference should run that function alongside the supplied Functions, named after the reference.",
			args: args{
				cmd: Cmd{
					CompositeResource:   "xr.yaml",
					Composition:         "composition.yaml",
					Functions:           "functions.yaml",
					FunctionAnnotations: []string{"render.crossplane.io/runtime=Development", "render.crossplane.io/runtime-development-target=oci:9443"},
					Timeout:             time.Minute,
					fs:                  newTestFS(map[string]string{"composition.yaml": compositionOCIYAML}),
					newEngine: newEngineFunc(&render.MockEngine{
						MockRender: checkFunctions(t, map[string]string{
							"function-dummy": "oci:9443",
							ociRef:           "oci:9443",
						}),
					}),
				},
			},
			want: want{
				stdout: ociOutput,
			},
		},
		"OCIFunctionOnlyNoFunctionsArg": {
			reason: "The Functions arg should be optional outside a project when every pipeline step references its function by OCI reference. Equivalent references should run one function.",
			args: args{
				cmd: Cmd{
					CompositeResource: "xr.yaml",
					Composition:       "composition.yaml",
					// Functions and ProjectFile intentionally empty.
					FunctionAnnotations: []string{"render.crossplane.io/runtime=Development", "render.crossplane.io/runtime-development-target=oci:9443"},
					Timeout:             time.Minute,
					fs:                  newTestFS(map[string]string{"composition.yaml": compositionOCIOnlyYAML}),
					newEngine: newEngineFunc(&render.MockEngine{
						MockRender: checkFunctions(t, map[string]string{
							ociRef: "oci:9443",
						}),
					}),
				},
			},
			want: want{
				stdout: ociOutput,
			},
		},
		"OCIFunctionUnsupportedEngine": {
			reason: "Rendering a Composition with a pipeline step that references a function by OCI reference should return an error if the engine's Crossplane version doesn't support it.",
			args: args{
				cmd: Cmd{
					CompositeResource:   "xr.yaml",
					Composition:         "composition.yaml",
					Functions:           "functions.yaml",
					FunctionAnnotations: []string{"render.crossplane.io/runtime=Development"},
					Timeout:             time.Minute,
					fs:                  newTestFS(map[string]string{"composition.yaml": compositionOCIYAML}),
					newEngine: newEngineFunc(&render.MockEngine{
						MockVersion: func(context.Context) (string, error) { return "v2.4.0", nil },
						MockRender: func(context.Context, *renderv1alpha1.RenderRequest) (*renderv1alpha1.RenderResponse, error) {
							t.Error("Render(...): unexpected call with an unsupported engine")
							return nil, nil
						},
					}),
				},
			},
			want: want{err: cmpopts.AnyError},
		},
		"NamedFunctionsOldEngine": {
			reason: "The engine's Crossplane version shouldn't matter when no pipeline step references a function by OCI reference.",
			args: args{
				cmd: Cmd{
					CompositeResource: "xr.yaml",
					Composition:       "composition.yaml",
					Functions:         "functions.yaml",
					Timeout:           time.Minute,
					fs:                newTestFS(nil),
					newEngine: newEngineFunc(&render.MockEngine{
						MockVersion: func(context.Context) (string, error) {
							t.Error("Version(...): unexpected call with no OCI function references")
							return "v2.4.0", nil
						},
					}),
				},
			},
			want: want{stdout: ociOutput},
		},
		"OCIFunctionInvalidRef": {
			reason: "A pipeline step that references a function by an OCI reference that isn't by digest should return an error.",
			args: args{
				cmd: Cmd{
					CompositeResource: "xr.yaml",
					Composition:       "composition.yaml",
					Functions:         "functions.yaml",
					Timeout:           time.Minute,
					fs:                newTestFS(map[string]string{"composition.yaml": compositionOCIInvalidYAML}),
					newEngine:         newEngineFunc(&render.MockEngine{}),
				},
			},
			want: want{err: cmpopts.AnyError},
		},
		"XRDPassedToEngine": {
			reason: "When --xrd is set, the XRD should be forwarded to the render engine so it can determine the composite schema (Legacy vs Modern).",
			args: args{
				cmd: Cmd{
					CompositeResource: "xr.yaml",
					Composition:       "composition.yaml",
					Functions:         "functions.yaml",
					XRD:               "xrd.yaml",
					Timeout:           time.Minute,
					fs:                newTestFS(map[string]string{"xrd.yaml": xrdYAML}),
					newEngine: newEngineFunc(&render.MockEngine{
						MockRender: func(_ context.Context, req *renderv1alpha1.RenderRequest) (*renderv1alpha1.RenderResponse, error) {
							if req.GetComposite().GetCompositeResourceDefinition() == nil {
								t.Error("expected render request to contain the XRD, got nil")
							}
							return &renderv1alpha1.RenderResponse{
								Output: &renderv1alpha1.RenderResponse_Composite{
									Composite: &renderv1alpha1.CompositeOutput{
										CompositeResource: fillResourceRefs(t, req.GetComposite().GetCompositeResource()),
										ComposedResources: []*structpb.Struct{
											mustNewStruct(t, map[string]any{
												"apiVersion": "example.org/v1alpha1",
												"kind":       "ComposedResource",
												"metadata": map[string]any{
													"name": "composed-foo",
													"annotations": map[string]any{
														"crossplane.io/composition-resource-name": "composed-foo",
													},
												},
												"spec": map[string]any{"coolField": "composed!"},
											}),
										},
									},
								},
							}, nil
						},
					}),
				},
			},
			want: want{
				stdout: successOutput,
			},
		},
		"IncludeFullXR": {
			reason: "With --include-full-xr, the rendered XR is merged into the input XR so the input's spec.fromXR survives alongside any updated fields.",
			args: args{
				cmd: Cmd{
					CompositeResource: "xr.yaml",
					Composition:       "composition.yaml",
					Functions:         "functions.yaml",
					IncludeFullXR:     true,
					Timeout:           time.Minute,
					fs:                newTestFS(map[string]string{"xr.yaml": xrWithExtraSpecYAML}),
					newEngine: newEngineFunc(&render.MockEngine{
						MockRender: func(_ context.Context, req *renderv1alpha1.RenderRequest) (*renderv1alpha1.RenderResponse, error) {
							return &renderv1alpha1.RenderResponse{
								Output: &renderv1alpha1.RenderResponse_Composite{
									Composite: &renderv1alpha1.CompositeOutput{
										CompositeResource: fillResourceRefs(t, req.GetComposite().GetCompositeResource()),
									},
								},
							}, nil
						},
					}),
				},
			},
			want: want{
				stdout: includeFullXROutput,
			},
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			buf := &bytes.Buffer{}
			kctx := &kong.Context{Kong: &kong.Kong{Stdout: buf, Stderr: io.Discard}}

			err := tc.args.cmd.Run(t.Context(), kctx, logging.NewNopLogger(), terminal.NewSpinnerPrinter(io.Discard, false), &config.Config{})
			if diff := cmp.Diff(tc.want.err, err, cmpopts.EquateErrors()); diff != "" {
				t.Errorf("\n%s\nRun(...): -want error, +got error:\n%s", tc.reason, diff)
			}

			if diff := cmp.Diff(tc.want.stdout, buf.String()); diff != "" {
				t.Errorf("\n%s\nRun(...): -want stdout +got stdout:\n%s", tc.reason, diff)
			}
		})
	}
}

func TestIgnoredDeletionPolicyWarning(t *testing.T) {
	xrWith := func(deleted bool, recorded apiextensionsv1.CompositionDeletionPolicy) *ucomposite.Unstructured {
		xr := ucomposite.New()
		if deleted {
			xr.SetDeletionTimestamp(&metav1.Time{Time: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)})
		}
		xr.SetDeletionPolicy(recorded)
		return xr
	}
	compWith := func(p apiextensionsv1.CompositionDeletionPolicy) *apiextensionsv1.Composition {
		return &apiextensionsv1.Composition{Spec: apiextensionsv1.CompositionSpec{DeletionPolicy: p}}
	}

	type args struct {
		xr      *ucomposite.Unstructured
		comp    *apiextensionsv1.Composition
		legacy  bool
		enabled bool
	}

	type want struct {
		warning string
	}

	cases := map[string]struct {
		reason string
		args   args
		want   want
	}{
		"NotDeleted": {
			reason: "An XR that isn't deleted should produce no warning.",
			args: args{
				xr:   xrWith(false, ""),
				comp: compWith(apiextensionsv1.CompositionDeletionPolicyPipeline),
			},
		},
		"Enabled": {
			reason: "With function-controlled deletion enabled the deletion policy is used, so there should be no warning.",
			args: args{
				xr:      xrWith(true, ""),
				comp:    compWith(apiextensionsv1.CompositionDeletionPolicyPipeline),
				enabled: true,
			},
		},
		"NoPolicy": {
			reason: "Without a deletion policy Crossplane behaves the same either way, so there should be no warning.",
			args: args{
				xr:   xrWith(true, ""),
				comp: compWith(""),
			},
		},
		"Background": {
			reason: "The Background policy behaves the same either way, so there should be no warning.",
			args: args{
				xr:   xrWith(true, ""),
				comp: compWith(apiextensionsv1.CompositionDeletionPolicyBackground),
			},
		},
		"Foreground": {
			reason: "A deleted XR whose Composition uses Foreground should warn that the policy is ignored.",
			args: args{
				xr:   xrWith(true, ""),
				comp: compWith(apiextensionsv1.CompositionDeletionPolicyForeground),
			},
			want: want{
				warning: "warning: the deletionPolicy Foreground is ignored without --enable-function-controlled-deletion, so Crossplane deletes no composed resources",
			},
		},
		"Pipeline": {
			reason: "A deleted XR whose Composition uses Pipeline should warn that the policy is ignored.",
			args: args{
				xr:   xrWith(true, ""),
				comp: compWith(apiextensionsv1.CompositionDeletionPolicyPipeline),
			},
			want: want{
				warning: "warning: the deletionPolicy Pipeline is ignored without --enable-function-controlled-deletion, so Crossplane deletes no composed resources",
			},
		},
		"RecordedPolicy": {
			reason: "Crossplane uses the policy recorded in the XR's status over the Composition's, so a recorded Foreground policy should warn.",
			args: args{
				xr:   xrWith(true, apiextensionsv1.CompositionDeletionPolicyForeground),
				comp: compWith(""),
			},
			want: want{
				warning: "warning: the deletionPolicy Foreground is ignored without --enable-function-controlled-deletion, so Crossplane deletes no composed resources",
			},
		},
		"RecordedBackground": {
			reason: "Crossplane uses the policy recorded in the XR's status over the Composition's, so a recorded Background policy should produce no warning.",
			args: args{
				xr:   xrWith(true, apiextensionsv1.CompositionDeletionPolicyBackground),
				comp: compWith(apiextensionsv1.CompositionDeletionPolicyPipeline),
			},
		},
		"Legacy": {
			reason: "Legacy XRs have no deletion policy, so there should be no warning.",
			args: args{
				xr:     xrWith(true, ""),
				comp:   compWith(apiextensionsv1.CompositionDeletionPolicyPipeline),
				legacy: true,
			},
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			got := ignoredDeletionPolicyWarning(tc.args.xr, tc.args.comp, tc.args.legacy, tc.args.enabled)
			if diff := cmp.Diff(tc.want.warning, got); diff != "" {
				t.Errorf("\n%s\nignoredDeletionPolicyWarning(...): -want, +got:\n%s", tc.reason, diff)
			}
		})
	}
}

func TestLegacyXRD(t *testing.T) {
	const v2 = "apiextensions.crossplane.io/v2"

	type args struct {
		apiVersion string
		scope      *apiextensionsv1.CompositeResourceScope
	}
	type want struct {
		legacy bool
	}

	cases := map[string]struct {
		reason string
		args   args
		want   want
	}{
		"V1NoScope": {
			reason: "A v1 XRD without a scope defaults to LegacyCluster.",
			args:   args{apiVersion: apiextensionsv1.SchemeGroupVersion.String()},
			want:   want{legacy: true},
		},
		"V1LegacyCluster": {
			reason: "A v1 XRD with scope LegacyCluster defines legacy XRs.",
			args:   args{apiVersion: apiextensionsv1.SchemeGroupVersion.String(), scope: ptr.To(apiextensionsv1.CompositeResourceScopeLegacyCluster)},
			want:   want{legacy: true},
		},
		"V1Cluster": {
			reason: "A v1 XRD with scope Cluster doesn't define legacy XRs.",
			args:   args{apiVersion: apiextensionsv1.SchemeGroupVersion.String(), scope: ptr.To(apiextensionsv1.CompositeResourceScopeCluster)},
			want:   want{legacy: false},
		},
		"V2NoScope": {
			reason: "A v2 XRD without a scope defaults to Namespaced.",
			args:   args{apiVersion: v2},
			want:   want{legacy: false},
		},
		"V2LegacyCluster": {
			reason: "A v2 XRD with scope LegacyCluster defines legacy XRs.",
			args:   args{apiVersion: v2, scope: ptr.To(apiextensionsv1.CompositeResourceScopeLegacyCluster)},
			want:   want{legacy: true},
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			xrd := &apiextensionsv1.CompositeResourceDefinition{}
			xrd.APIVersion = tc.args.apiVersion
			xrd.Spec.Scope = tc.args.scope

			got := legacyXRD(xrd)
			if diff := cmp.Diff(tc.want.legacy, got); diff != "" {
				t.Errorf("\n%s\nlegacyXRD(...): -want, +got:\n%s", tc.reason, diff)
			}
		})
	}
}
