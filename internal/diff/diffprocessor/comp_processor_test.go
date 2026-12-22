/*
Copyright 2025 The Crossplane Authors.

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

package diffprocessor

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	gcmp "github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	un "k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	k8stypes "k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/sets"

	"github.com/crossplane/crossplane-runtime/v2/pkg/logging"

	apiextensionsv1 "github.com/crossplane/crossplane/apis/v2/apiextensions/v1"

	xp "github.com/crossplane/cli/v2/internal/diff/client/crossplane"
	"github.com/crossplane/cli/v2/internal/diff/renderer"
	dt "github.com/crossplane/cli/v2/internal/diff/result"
	tu "github.com/crossplane/cli/v2/internal/diff/testutils"
	"github.com/crossplane/cli/v2/internal/diff/types"
	"github.com/crossplane/cli/v2/internal/health"
	"github.com/crossplane/cli/v2/internal/objref"
	"github.com/crossplane/cli/v2/pkg/render"
)

func TestDefaultCompDiffProcessor_findResourcesUsingComposition(t *testing.T) {
	ctx := t.Context()

	// Create test XR data
	xr1 := tu.NewResource("example.org/v1", "XResource", "xr-1").
		WithNamespace("default").
		Build()
	xr2 := tu.NewResource("example.org/v1", "XResource", "xr-2").
		WithNamespace("custom-ns").
		Build()

	tests := map[string]struct {
		compositionName string
		namespace       string
		setupMocks      func() xp.Clients
		want            []*un.Unstructured
		wantErr         bool
	}{
		"SuccessfulFind": {
			compositionName: "test-composition",
			namespace:       "default",
			setupMocks: func() xp.Clients {
				return xp.Clients{
					Composition: tu.NewMockCompositionClient().
						WithResourcesForComposition("test-composition", "default", []*un.Unstructured{xr1}).
						Build(),
				}
			},
			want:    []*un.Unstructured{xr1},
			wantErr: false,
		},
		"DifferentNamespace": {
			compositionName: "test-composition",
			namespace:       "custom-ns",
			setupMocks: func() xp.Clients {
				return xp.Clients{
					Composition: tu.NewMockCompositionClient().
						WithResourcesForComposition("test-composition", "custom-ns", []*un.Unstructured{xr2}).
						Build(),
				}
			},
			want:    []*un.Unstructured{xr2},
			wantErr: false,
		},
		"ClientError": {
			compositionName: "test-composition",
			namespace:       "default",
			setupMocks: func() xp.Clients {
				return xp.Clients{
					Composition: tu.NewMockCompositionClient().
						WithFindResourcesError("client error").
						Build(),
				}
			},
			want:    nil,
			wantErr: true,
		},
		"NoXRsFound": {
			compositionName: "test-composition",
			namespace:       "default",
			setupMocks: func() xp.Clients {
				return xp.Clients{
					Composition: tu.NewMockCompositionClient().
						WithResourcesForComposition("test-composition", "default", []*un.Unstructured{}).
						Build(),
				}
			},
			want:    []*un.Unstructured{},
			wantErr: false,
		},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			// Create processor
			mocks := tt.setupMocks()
			processor := &DefaultCompDiffProcessor{
				definitionClient:  tu.NewMockDefinitionClient().WithV2XRDForXR().Build(),
				compositionClient: mocks.Composition,
				config: ProcessorConfig{
					Logger: tu.TestLogger(t, false),
				},
			}

			comp := &un.Unstructured{}
			comp.SetName(tt.compositionName)
			got, err := processor.compositionClient.FindComposites(ctx, comp, types.FindCompositesOptions{Namespace: tt.namespace})

			if (err != nil) != tt.wantErr {
				t.Errorf("findResourcesUsingComposition() error = %v, wantErr %v", err, tt.wantErr)
				return
			}

			if diff := gcmp.Diff(tt.want, got); diff != "" {
				t.Errorf("findResourcesUsingComposition() mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

func TestDefaultCompDiffProcessor_DiffComposition(t *testing.T) {
	ctx := t.Context()

	// Create test composition
	testComp := tu.NewComposition("test-composition").
		WithCompositeTypeRef("example.org/v1", "XResource").
		WithPipelineMode().
		Build()

	// Create test XR
	testXR := tu.NewResource("example.org/v1", "XResource", "test-xr").
		WithNamespace("default").
		Build()

	// changedComp is the input composition for cases that need impact analysis to actually run: it
	// carries a label testComp (the cluster copy) lacks, so the composition compares as changed.
	changedComp := func() *un.Unstructured {
		return tu.NewComposition("test-composition").
			WithCompositeTypeRef("example.org/v1", "XResource").
			WithPipelineMode().
			WithLabels(map[string]string{"version": "0.0.2"}).
			BuildAsUnstructured()
	}

	// unchangedComp is byte-identical to testComp, so the composition compares as equal.
	unchangedComp := func() *un.Unstructured {
		return tu.NewComposition("test-composition").
			WithCompositeTypeRef("example.org/v1", "XResource").
			WithPipelineMode().
			BuildAsUnstructured()
	}

	singleXRMocks := func() xp.Clients {
		return xp.Clients{
			Composition: tu.NewMockCompositionClient().
				WithSuccessfulCompositionFetch(testComp).
				WithResourcesForComposition("test-composition", "default", []*un.Unstructured{testXR}).
				Build(),
			Definition:   tu.NewMockDefinitionClient().WithV2XRDForXR().Build(),
			Function:     tu.NewMockFunctionClient().Build(),
			ResourceTree: tu.NewMockResourceTreeClient().Build(),
		}
	}

	// malformedComp's spec.pipeline is a string, so the composition cannot be converted to typed to
	// predict its revision and fails to process. The loader rejects such a file before the processor sees
	// it, so this failure is reachable only here, not from an integration test.
	malformedComp := func() *un.Unstructured {
		return tu.NewResource("apiextensions.crossplane.io/v1", "Composition", "test-composition").
			WithNestedField(map[string]any{"apiVersion": "example.org/v1", "kind": "XResource"}, "spec", "compositeTypeRef").
			WithNestedField("Pipeline", "spec", "mode").
			WithNestedField("not-a-list-of-steps", "spec", "pipeline").
			Build()
	}

	tests := map[string]struct {
		compositions []*un.Unstructured
		namespace    string
		analyzeOn    AnalyzeOn
		setupMocks   func() xp.Clients
		// verifyOutput runs whether or not DiffComposition returns an error, since a failed composition
		// is still reported, and so still rendered.
		verifyOutput func(t *testing.T, output string)
		// verifyReport checks the report itself, before rendering.
		verifyReport func(t *testing.T, output *dt.CompDiffOutput)
		wantErr      bool
		// wantErrContains, when set, must appear in the returned error.
		wantErrContains string
	}{
		// A composition that fails to process carries its error on its own entry. (project simulate's
		// mapper also lists it in the top-level errors; see simulate's report tests.)
		"FailedCompositionReportsStructuredErrors": {
			namespace:    "default",
			compositions: []*un.Unstructured{malformedComp()},
			setupMocks:   singleXRMocks,
			verifyReport: func(t *testing.T, output *dt.CompDiffOutput) {
				t.Helper()

				i := slices.IndexFunc(output.Compositions, func(c dt.CompositionDiff) bool { return c.Name == "test-composition" })
				if i < 0 {
					t.Fatalf("Compositions: got %+v, want test-composition", output.Compositions)
				}

				if e := output.Compositions[i].Error; e == nil || e.ResourceID != "Composition/test-composition" ||
					!strings.Contains(e.Message, "cannot convert composition") {
					t.Errorf("Compositions[test-composition].Error: got %+v, want Composition/test-composition containing %q", e, "cannot convert composition")
				}
			},
			wantErr: true,
			// The renderer prints no errors, so the returned one must name the composition.
			wantErrContains: "failed to process all compositions: unable to process resource Composition/test-composition: cannot convert composition",
		},
		// A user without list RBAC must not read "no impact": only NotFound means net-new.
		"FindCompositesForbiddenFailsComposition": {
			namespace:    "default",
			compositions: []*un.Unstructured{changedComp()},
			setupMocks: func() xp.Clients {
				comp := tu.NewMockCompositionClient().WithSuccessfulCompositionFetch(testComp).Build()
				comp.FindCompositesFn = func(context.Context, *un.Unstructured, types.FindCompositesOptions) ([]*un.Unstructured, error) {
					return nil, apierrors.NewForbidden(schema.GroupResource{Group: "example.org", Resource: "xresources"}, "", errors.New("denied"))
				}

				return xp.Clients{
					Composition:  comp,
					Definition:   tu.NewMockDefinitionClient().WithV2XRDForXR().Build(),
					Function:     tu.NewMockFunctionClient().Build(),
					ResourceTree: tu.NewMockResourceTreeClient().Build(),
				}
			},
			wantErr:         true,
			wantErrContains: "denied",
		},
		// A NotFound from default discovery means a net-new composition: no affected composites, no error.
		// The error is wrapped, as the composition client wraps it.
		"FindCompositesNotFoundIsNetNew": {
			namespace:    "default",
			compositions: []*un.Unstructured{changedComp()},
			setupMocks: func() xp.Clients {
				comp := tu.NewMockCompositionClient().WithSuccessfulCompositionFetch(testComp).Build()
				comp.FindCompositesFn = func(context.Context, *un.Unstructured, types.FindCompositesOptions) ([]*un.Unstructured, error) {
					return nil, fmt.Errorf("cannot get composition %s: %w", "test-composition",
						apierrors.NewNotFound(schema.GroupResource{Group: "apiextensions.crossplane.io", Resource: "compositions"}, "test-composition"))
				}

				return xp.Clients{
					Composition:  comp,
					Definition:   tu.NewMockDefinitionClient().WithV2XRDForXR().Build(),
					Function:     tu.NewMockFunctionClient().Build(),
					ResourceTree: tu.NewMockResourceTreeClient().Build(),
				}
			},
			verifyReport: func(t *testing.T, output *dt.CompDiffOutput) {
				t.Helper()

				i := slices.IndexFunc(output.Compositions, func(c dt.CompositionDiff) bool { return c.Name == "test-composition" })
				if i < 0 {
					t.Fatalf("Compositions: got %+v, want test-composition", output.Compositions)
				}

				got := output.Compositions[i]
				if got.Error != nil {
					t.Errorf("Compositions[test-composition].Error: got %+v, want nil", got.Error)
				}

				if got.AffectedResources.Total != 0 || len(got.ImpactAnalysis) != 0 {
					t.Errorf("affected composites: got total %d, impact %+v, want none", got.AffectedResources.Total, got.ImpactAnalysis)
				}
			},
			wantErr: false,
		},
		"SuccessfulDiff": {
			namespace:    "default",
			compositions: []*un.Unstructured{changedComp()},
			setupMocks:   singleXRMocks,
			verifyOutput: func(t *testing.T, output string) {
				t.Helper()
				// Should contain composition changes section
				if !strings.Contains(output, "=== Composition Changes ===") {
					t.Errorf("Expected output to contain composition changes section")
				}
				// Should contain affected XRs section
				if !strings.Contains(output, "=== Affected Composite Resources ===") {
					t.Errorf("Expected output to contain affected XRs section")
				}
			},
			wantErr: false,
		},
		// Issue #453: any revision an unchanged composition produced would carry the same spec, so its
		// XRs are not evaluated at all and the two impact sections are replaced by an explicit skip note.
		"UnchangedCompositionSkipsImpactAnalysis": {
			namespace:    "default",
			compositions: []*un.Unstructured{unchangedComp()},
			setupMocks:   singleXRMocks,
			verifyOutput: func(t *testing.T, output string) {
				t.Helper()

				if !strings.Contains(output, "No changes detected in composition test-composition") {
					t.Errorf("Expected output to report the composition as unchanged, got:\n%s", output)
				}

				if !strings.Contains(output, "Impact analysis skipped") {
					t.Errorf("Expected output to contain the impact-analysis skip note, got:\n%s", output)
				}

				if !strings.Contains(output, "--analyze-on=always") {
					t.Errorf("Expected the skip note to name the flag that opts back in, got:\n%s", output)
				}

				// The distinction the two skip messages must preserve: an identical composition creates
				// no revision, so this message may claim nothing could change. The metadata-only skip
				// may not.
				if !strings.Contains(output, "creates no new CompositionRevision") {
					t.Errorf("Expected the identical-composition skip note to say no revision is created, got:\n%s", output)
				}

				if strings.Contains(output, "=== Affected Composite Resources ===") {
					t.Errorf("Expected no affected-resources section for a skipped composition, got:\n%s", output)
				}

				if strings.Contains(output, "=== Impact Analysis ===") {
					t.Errorf("Expected no impact-analysis section for a skipped composition, got:\n%s", output)
				}
			},
			wantErr: false,
		},
		// --analyze-unchanged opts back into the analysis (the pre-edit convergence-baseline workflow).
		"UnchangedCompositionWithAnalyzeUnchanged": {
			namespace:    "default",
			compositions: []*un.Unstructured{unchangedComp()},
			analyzeOn:    AnalyzeOnAlways,
			setupMocks:   singleXRMocks,
			verifyOutput: func(t *testing.T, output string) {
				t.Helper()

				if !strings.Contains(output, "No changes detected in composition test-composition") {
					t.Errorf("Expected output to report the composition as unchanged, got:\n%s", output)
				}

				if strings.Contains(output, "Impact analysis skipped") {
					t.Errorf("Expected no skip note with --analyze-unchanged, got:\n%s", output)
				}

				if !strings.Contains(output, "=== Affected Composite Resources ===") {
					t.Errorf("Expected the affected-resources section with --analyze-unchanged, got:\n%s", output)
				}
			},
			wantErr: false,
		},
		// Issue #478: at --analyze-on=spec-change a metadata-only change skips the per-XR renders, but
		// the composites ruled out by the local filter pass are still reported — and their count must
		// agree with the repointedComposites the same run reports, rather than the run claiming zero
		// affected composites beside one that would re-point.
		"AnalyzeOnSpecChangeStillReportsFilteredComposites": {
			namespace:    "default",
			compositions: []*un.Unstructured{changedComp()},
			analyzeOn:    AnalyzeOnSpecChange,
			setupMocks: func() xp.Clients {
				deletingXR := tu.NewResource("example.org/v1", "XResource", "deleting-xr").
					WithNamespace("default").
					WithDeletionTimestamp("2026-09-07T11:25:03Z").
					Build()

				return xp.Clients{
					Composition: tu.NewMockCompositionClient().
						WithSuccessfulCompositionFetch(testComp).
						WithResourcesForComposition("test-composition", "default", []*un.Unstructured{testXR, deletingXR}).
						Build(),
					Definition:   tu.NewMockDefinitionClient().WithV2XRDForXR().Build(),
					Function:     tu.NewMockFunctionClient().Build(),
					ResourceTree: tu.NewMockResourceTreeClient().Build(),
				}
			},
			verifyOutput: func(t *testing.T, output string) {
				t.Helper()

				for _, want := range []string{
					"Impact analysis skipped",
					// The metadata-only skip note may not claim nothing could change, and the composite it
					// names as re-pointing is the one the filter pass kept.
					"creates a new CompositionRevision that 1 composite would adopt",
					"1 of 2 XR(s) using composition test-composition would not adopt this revision",
					"1 being deleted",
				} {
					if !strings.Contains(output, want) {
						t.Errorf("Expected %q in output, got:\n%s", want, output)
					}
				}

				// The kept composite went unevaluated, so no changed/unchanged verdict may be printed.
				if strings.Contains(output, "=== Affected Composite Resources ===") {
					t.Errorf("Expected no affected-resources section for a skipped composition, got:\n%s", output)
				}
			},
			wantErr: false,
		},
		"NoCompositions": {
			namespace:    "default",
			compositions: []*un.Unstructured{},
			setupMocks: func() xp.Clients {
				return xp.Clients{}
			},
			wantErr: true,
		},
		// Aggregation across compositions: one section per input, each with its own affected XRs.
		// Both inputs must genuinely differ from their cluster copies (hence the labels) and must have
		// affected XRs — otherwise the skip added for issue #453 short-circuits before the per-XR work,
		// and the case would silently stop covering aggregation while still rendering two headers.
		// The end-to-end variant is TestCompDiffIntegration/MultipleChangedCompositionsBothReportImpact.
		"MultipleCompositions": {
			namespace: "default",
			compositions: []*un.Unstructured{
				tu.NewComposition("test-composition-1").
					WithCompositeTypeRef("example.org/v1", "XResource").
					WithPipelineMode().
					WithLabels(map[string]string{"version": "0.0.2"}).
					BuildAsUnstructured(),
				tu.NewComposition("test-composition-2").
					WithCompositeTypeRef("example.org/v1", "XResource").
					WithPipelineMode().
					WithLabels(map[string]string{"version": "0.0.2"}).
					BuildAsUnstructured(),
			},
			setupMocks: func() xp.Clients {
				// Cluster copies carry no labels, so both inputs compare as changed.
				testComp1 := tu.NewComposition("test-composition-1").
					WithCompositeTypeRef("example.org/v1", "XResource").
					WithPipelineMode().
					Build()

				testComp2 := tu.NewComposition("test-composition-2").
					WithCompositeTypeRef("example.org/v1", "XResource").
					WithPipelineMode().
					Build()

				xr1 := tu.NewResource("example.org/v1", "XResource", "xr-one").WithNamespace("default").Build()
				xr2 := tu.NewResource("example.org/v1", "XResource", "xr-two").WithNamespace("default").Build()

				return xp.Clients{
					Composition: tu.NewMockCompositionClient().
						WithSuccessfulCompositionFetches([]*apiextensionsv1.Composition{testComp1, testComp2}).
						WithResourcesForComposition("test-composition-1", "default", []*un.Unstructured{xr1}).
						WithResourcesForComposition("test-composition-2", "default", []*un.Unstructured{xr2}).
						Build(),
					Definition:   tu.NewMockDefinitionClient().WithV2XRDForXR().Build(),
					Function:     tu.NewMockFunctionClient().Build(),
					ResourceTree: tu.NewMockResourceTreeClient().Build(),
				}
			},
			verifyOutput: func(t *testing.T, output string) {
				t.Helper()
				// Should contain composition changes sections for both compositions
				compositionChangesSections := strings.Count(output, "=== Composition Changes ===")
				if compositionChangesSections != 2 {
					t.Errorf("Expected 2 composition changes sections, got %d", compositionChangesSections)
				}
				// Should contain separator between compositions
				if !strings.Contains(output, strings.Repeat("=", 80)) {
					t.Errorf("Expected output to contain composition separator")
				}

				// Each composition's own affected XR must be evaluated and surfaced. Without this the
				// case passes even when the aggregation loop only processes the first composition, since
				// the section headers above are printed regardless.
				for _, want := range []string{"XResource/xr-one", "XResource/xr-two"} {
					if !strings.Contains(output, want) {
						t.Errorf("Expected %s in the affected-resources output, got:\n%s", want, output)
					}
				}

				// Neither composition changed → skipped would be wrong here; both must be analyzed.
				if strings.Contains(output, "Impact analysis skipped") {
					t.Errorf("Both compositions changed, so neither should be skipped, got:\n%s", output)
				}
			},
			wantErr: false,
		},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			xpClients := tt.setupMocks()

			// Create mock XR processor
			mockXRProc := &tu.MockDiffProcessor{
				PerformDiffFn: func(_ context.Context, _ []*un.Unstructured, _ types.CompositionProvider) (*dt.XRReport, error) {
					return &dt.XRReport{}, nil
				},
			}

			// Create processor using constructor to ensure all fields are initialized
			logger := tu.TestLogger(t, false)

			config := ProcessorConfig{
				AnalyzeOn:  tt.analyzeOn,
				Logger:     logger,
				Advisories: NewAdvisoryCollector(nil),
				RenderFunc: func(_ context.Context, _ logging.Logger, in RenderInputs) (render.CompositionOutputs, error) {
					return render.CompositionOutputs{
						CompositeResource: in.CompositeResource,
					}, nil
				},
			}
			config.SetDefaultFactories()

			processor := &DefaultCompDiffProcessor{
				definitionClient:  tu.NewMockDefinitionClient().WithV2XRDForXR().Build(),
				compositionClient: xpClients.Composition,
				xrProc:            mockXRProc,
				config:            config,
			}

			output, err := processor.DiffComposition(ctx, tt.compositions, tt.namespace, nil)

			if (err != nil) != tt.wantErr {
				t.Errorf("DiffComposition() error = %v, wantErr %v", err, tt.wantErr)
				return
			}

			if tt.wantErrContains != "" && !strings.Contains(err.Error(), tt.wantErrContains) {
				t.Errorf("DiffComposition() error = %v, want it to contain %q", err, tt.wantErrContains)
			}

			if tt.verifyReport != nil {
				tt.verifyReport(t, output)
			}

			if tt.verifyOutput != nil {
				tt.verifyOutput(t, renderCompReport(t, output))
			}
		})
	}
}

// TestDefaultCompDiffProcessor_runCompositionsAppliesDefaults pins that a Composition is compared with
// the cluster's copy, and its revision predicted, as the apiserver would store it. The cluster's copy
// carries the CRD's defaults (spec.mode, spec.unusedRevisionHistoryLimit), so a file that omits a
// defaulted field must not read as removing it, nor predict a revision other than the one the cluster
// would produce.
func TestDefaultCompDiffProcessor_runCompositionsAppliesDefaults(t *testing.T) {
	ctx := t.Context()

	const name = "test-composition"

	limit := func(v int64) *int64 { return &v }

	// The cluster's copy, as the apiserver stores it: with the CRD's defaults for mode and
	// unusedRevisionHistoryLimit.
	clusterComp := tu.NewComposition(name).
		WithCompositeTypeRef("example.org/v1", "XResource").
		WithPipelineMode().
		Build()
	clusterComp.Spec.UnusedRevisionHistoryLimit = limit(1)

	type file struct {
		omitMode                   bool
		unusedRevisionHistoryLimit *int64
	}

	fileComp := func(f file) *un.Unstructured {
		b := tu.NewComposition(name).WithCompositeTypeRef("example.org/v1", "XResource")
		if !f.omitMode {
			b = b.WithPipelineMode()
		}

		u := b.BuildAsUnstructured()
		if f.unusedRevisionHistoryLimit != nil {
			_ = un.SetNestedField(u.Object, *f.unusedRevisionHistoryLimit, "spec", "unusedRevisionHistoryLimit")
		}

		return u
	}

	// crdDefaults applies the Composition CRD's defaults for spec.mode and
	// spec.unusedRevisionHistoryLimit, as the CRDDefaulter does from the real schema.
	crdDefaults := &tu.MockDefaulter{DefaultFn: func(_ context.Context, obj *un.Unstructured) (*un.Unstructured, string, error) {
		out := obj.DeepCopy()
		if m, _, _ := un.NestedString(out.Object, "spec", "mode"); m == "" {
			_ = un.SetNestedField(out.Object, "Pipeline", "spec", "mode")
		}

		if _, found, _ := un.NestedFieldNoCopy(out.Object, "spec", "unusedRevisionHistoryLimit"); !found {
			_ = un.SetNestedField(out.Object, int64(1), "spec", "unusedRevisionHistoryLimit")
		}

		return out, "", nil
	}}

	type want struct {
		err     bool
		hasDiff bool
		scope   ChangeScope
		// sameRevision is whether the predicted revision is the one the cluster's copy already has.
		sameRevision bool
	}

	// appliedWith returns the cluster's copy as a client-side kubectl apply of f leaves it: kubectl
	// records the file as written, without the CRD's defaults, in its last-applied-configuration.
	appliedWith := func(f file) *apiextensionsv1.Composition {
		raw, err := json.Marshal(fileComp(f).Object)
		if err != nil {
			t.Fatalf("cannot encode last-applied-configuration: %v", err)
		}

		c := clusterComp.DeepCopy()
		c.SetAnnotations(map[string]string{corev1.LastAppliedConfigAnnotation: string(raw)})

		return c
	}

	tests := map[string]struct {
		// cluster is the cluster's copy, when not clusterComp.
		cluster   *apiextensionsv1.Composition
		input     *un.Unstructured
		defaulter Defaulter
		want      want
		// ignoreRevision skips sameRevision. The cluster's copy carries an annotation the file doesn't,
		// so the hashes differ whatever the defaults; that is the unpredictable-name case of #474.
		ignoreRevision bool
	}{
		"UnusedRevisionHistoryLimitOmitted_Unchanged": {
			input:     fileComp(file{}),
			defaulter: crdDefaults,
			want:      want{hasDiff: false, scope: ChangeScopeNone, sameRevision: true},
		},
		"ModeOmitted_Unchanged": {
			input:     fileComp(file{omitMode: true}),
			defaulter: crdDefaults,
			want:      want{hasDiff: false, scope: ChangeScopeNone, sameRevision: true},
		},
		"DefaultsSetInFile_Unchanged": {
			input:     fileComp(file{unusedRevisionHistoryLimit: limit(1)}),
			defaulter: crdDefaults,
			want:      want{hasDiff: false, scope: ChangeScopeNone, sameRevision: true},
		},
		// A file that sets a value other than the default changes the composition, defaults or not.
		// Composition.Hash() leaves unusedRevisionHistoryLimit out, so the revision is the same.
		"UnusedRevisionHistoryLimitChanged_Changed": {
			input:     fileComp(file{unusedRevisionHistoryLimit: limit(5)}),
			defaulter: crdDefaults,
			want:      want{hasDiff: true, scope: ChangeScopeSpec, sameRevision: true},
		},
		// Without a Defaulter the file is compared as written: an omitted default reads as a removal,
		// and, for a hashed field such as mode, predicts a revision the cluster would not produce. This
		// is what a caller that does not set WithCompositionDefaulter gets.
		"NoDefaulter_ModeOmitted_ReadsAsChanged": {
			input: fileComp(file{omitMode: true}),
			want:  want{hasDiff: true, scope: ChangeScopeSpec, sameRevision: false},
		},
		// The file was applied with client-side kubectl apply, so the cluster's copy also carries the
		// last-applied-configuration annotation, which records the file without the default. Applying
		// the file again writes the same annotation, so nothing changes. The annotation must be compared
		// with the file as supplied: compared with the defaulted file it would never match, and the
		// Composition would read as one that creates a new revision.
		"ClientSideApplied_UnusedRevisionHistoryLimitOmitted_Unchanged": {
			cluster:        appliedWith(file{}),
			input:          fileComp(file{}),
			defaulter:      crdDefaults,
			want:           want{hasDiff: false, scope: ChangeScopeNone},
			ignoreRevision: true,
		},
		// The same cluster, but the file now sets the default explicitly. Client-side kubectl apply
		// rewrites the annotation to include it, which changes the Composition's hash, so this one does
		// create a revision even though the spec is the same.
		"ClientSideApplied_DefaultNowSetInFile_Changed": {
			cluster:        appliedWith(file{}),
			input:          fileComp(file{unusedRevisionHistoryLimit: limit(1)}),
			defaulter:      crdDefaults,
			want:           want{hasDiff: false, scope: ChangeScopeMetadata},
			ignoreRevision: true,
		},
		"DefaulterError_Reported": {
			input: fileComp(file{}),
			defaulter: &tu.MockDefaulter{DefaultFn: func(context.Context, *un.Unstructured) (*un.Unstructured, string, error) {
				return nil, "", errors.New("boom")
			}},
			want: want{err: true},
		},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			cluster := clusterComp
			if tt.cluster != nil {
				cluster = tt.cluster
			}

			processor := &DefaultCompDiffProcessor{
				compositionClient: tu.NewMockCompositionClient().
					WithSuccessfulCompositionFetch(cluster).
					Build(),
				config: ProcessorConfig{
					Logger:               tu.TestLogger(t, false),
					CompositionDefaulter: tt.defaulter,
				},
			}

			rc, ok := processor.runCompositions(ctx, []*un.Unstructured{tt.input})[tt.input.GetName()]
			if !ok {
				t.Fatalf("runCompositions() did not return composition %q", tt.input.GetName())
			}

			if tt.want.err {
				if rc.err == nil {
					t.Fatal("runCompositions() expected an error, got none")
				}

				return
			}

			if rc.err != nil {
				t.Fatalf("runCompositions() unexpected error: %v", rc.err)
			}

			got := want{
				hasDiff:      rc.comparison.diff != nil,
				scope:        rc.comparison.scope,
				sameRevision: rc.pred == predictRevision(cluster),
			}
			if tt.ignoreRevision {
				got.sameRevision = tt.want.sameRevision
			}

			if diff := gcmp.Diff(tt.want, got, gcmp.AllowUnexported(want{})); diff != "" {
				t.Errorf("runCompositions() mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

// TestDefaultCompDiffProcessor_calculateCompositionDiff pins the split between the diff the user is
// shown and whether the composition changed at all (issue #453).
//
// The two come apart only under --ignore-paths. Gating impact analysis on the *displayed* diff would
// mean that masking a path which is load-bearing for rendering silently skips the analysis for a
// composition that genuinely changes the rendered output — so `changed` must ignore the mask.
func TestDefaultCompDiffProcessor_calculateCompositionDiff(t *testing.T) {
	ctx := t.Context()

	compWithLabels := func(labels map[string]string) *un.Unstructured {
		return tu.NewComposition("test-composition").
			WithCompositeTypeRef("example.org/v1", "XResource").
			WithPipelineMode().
			WithLabels(labels).
			BuildAsUnstructured()
	}

	// lastAppliedFor is the last-applied-configuration a client-side `kubectl apply` of c writes: c minus
	// the annotation, JSON-encoded, keeping the emptied annotations map as kubectl does.
	lastAppliedFor := func(c *un.Unstructured) string {
		obj := c.DeepCopy()
		annotations := obj.GetAnnotations()
		delete(annotations, "kubectl.kubernetes.io/last-applied-configuration")
		_ = un.SetNestedStringMap(obj.Object, annotations, "metadata", "annotations")

		b, err := json.Marshal(obj.Object)
		if err != nil {
			t.Fatalf("cannot encode last-applied-configuration: %v", err)
		}

		return string(b)
	}

	type want struct {
		hasDiff bool
		scope   ChangeScope
		// revisionNamePredictable is false only when the compositions differ by nothing but kubectl's
		// last-applied-configuration, whose post-apply value depends on how the user applies rather than
		// on the file — so the resulting revision's name cannot be derived. See issue #474.
		revisionNamePredictable bool
	}

	tests := map[string]struct {
		input *un.Unstructured
		// clusterAnnotations are annotations present only on the in-cluster copy, modelling what
		// a deploy tool stamps on apply.
		clusterAnnotations map[string]string
		ignorePaths        []string
		want               want
	}{
		"Identical_NoIgnorePaths": {
			input: compWithLabels(map[string]string{"version": "0.0.1"}),
			want:  want{hasDiff: false, scope: ChangeScopeNone, revisionNamePredictable: true},
		},
		"Different_NoIgnorePaths": {
			input: compWithLabels(map[string]string{"version": "0.0.2"}),
			want:  want{hasDiff: true, scope: ChangeScopeMetadata, revisionNamePredictable: true},
		},
		"Identical_WithIgnorePaths": {
			input:       compWithLabels(map[string]string{"version": "0.0.1"}),
			ignorePaths: []string{"metadata.labels[version]"},
			want:        want{hasDiff: false, scope: ChangeScopeNone, revisionNamePredictable: true},
		},
		// The only difference is masked: nothing to show the user, but the composition DID change, so
		// impact analysis must still run.
		"DifferenceMaskedByIgnorePaths_StillChanged": {
			input:       compWithLabels(map[string]string{"version": "0.0.2"}),
			ignorePaths: []string{"metadata.labels[version]"},
			want:        want{hasDiff: false, scope: ChangeScopeMetadata, revisionNamePredictable: true},
		},
		// The cluster copy carries the annotation a client-side kubectl apply stamps; the file copy
		// never does. It is suppressed from the rendered diff because showing a multi-KB serialization
		// of the object is useless — but Crossplane's Composition.Hash() covers annotations, so
		// applying this does create a new CompositionRevision that composites re-point to. A
		// readability suppression must not decide that away: changed is true, and the composites get
		// evaluated.
		"LastAppliedConfigurationOnly_Changed": {
			input: compWithLabels(map[string]string{"version": "0.0.1"}),
			clusterAnnotations: map[string]string{
				"kubectl.kubernetes.io/last-applied-configuration": `{"apiVersion":"apiextensions.crossplane.io/v1","kind":"Composition"}`,
			},
			want: want{hasDiff: false, scope: ChangeScopeMetadata, revisionNamePredictable: false},
		},
		// Same, with the user explicitly masking the annotation. --ignore-paths is a display
		// preference, so it does not change the verdict either — same reason a load-bearing
		// spec.pipeline[].input mask does not (see DifferenceMaskedByIgnorePaths_StillChanged).
		"LastAppliedConfigurationExplicitlyMasked_StillChanged": {
			input: compWithLabels(map[string]string{"version": "0.0.1"}),
			clusterAnnotations: map[string]string{
				"kubectl.kubernetes.io/last-applied-configuration": `{"apiVersion":"apiextensions.crossplane.io/v1","kind":"Composition"}`,
			},
			ignorePaths: []string{"metadata.annotations[kubectl.kubernetes.io/last-applied-configuration]"},
			want:        want{hasDiff: false, scope: ChangeScopeMetadata, revisionNamePredictable: false},
		},
		// Issue #500: the cluster's annotation is the one a client-side apply of this very file writes, so
		// re-applying it produces an empty patch and kubectl writes nothing. No revision is created.
		"LastAppliedConfigurationDescribesFile_Unchanged": {
			input: compWithLabels(map[string]string{"version": "0.0.1"}),
			clusterAnnotations: map[string]string{
				"kubectl.kubernetes.io/last-applied-configuration": lastAppliedFor(compWithLabels(map[string]string{"version": "0.0.1"})),
			},
			want: want{hasDiff: false, scope: ChangeScopeNone, revisionNamePredictable: true},
		},
		// A file that carries the annotation itself would have it written verbatim under server-side
		// apply, so the outcome again depends on the apply mode, even though the cluster's value describes
		// the file.
		"LastAppliedConfigurationInFile_StillChanged": {
			input: tu.NewComposition("test-composition").
				WithCompositeTypeRef("example.org/v1", "XResource").
				WithPipelineMode().
				WithLabels(map[string]string{"version": "0.0.1"}).
				WithAnnotations(map[string]string{"kubectl.kubernetes.io/last-applied-configuration": `{}`}).
				BuildAsUnstructured(),
			clusterAnnotations: map[string]string{
				"kubectl.kubernetes.io/last-applied-configuration": lastAppliedFor(compWithLabels(map[string]string{"version": "0.0.1"})),
			},
			want: want{hasDiff: false, scope: ChangeScopeMetadata, revisionNamePredictable: false},
		},
		// A value that is not JSON was not written by kubectl, so what applying does is unknown.
		"LastAppliedConfigurationUnparseable_StillChanged": {
			input: compWithLabels(map[string]string{"version": "0.0.1"}),
			clusterAnnotations: map[string]string{
				"kubectl.kubernetes.io/last-applied-configuration": `not json`,
			},
			want: want{hasDiff: false, scope: ChangeScopeMetadata, revisionNamePredictable: false},
		},
		// The discriminator for the guard: the cluster copy carries the kubectl annotation AND the
		// compositions genuinely differ. The annotation is no longer the *sole* delta, so the hash
		// difference is driven by real content and the name follows from the composition as supplied.
		// (For a client-side-apply user the eventual suffix may still differ, since kubectl rewrites the
		// annotation on apply — the change is detected either way, its predicted value is just imprecise.)
		"LastAppliedConfigurationPlusRealEdit_StillPredictable": {
			input: compWithLabels(map[string]string{"version": "0.0.2"}),
			clusterAnnotations: map[string]string{
				"kubectl.kubernetes.io/last-applied-configuration": `{"apiVersion":"apiextensions.crossplane.io/v1","kind":"Composition"}`,
			},
			want: want{hasDiff: true, scope: ChangeScopeMetadata, revisionNamePredictable: true},
		},
		// A spec difference, which --analyze-on=spec-change is the only setting to distinguish. Every
		// other case in this table changes metadata only.
		"SpecDifference_ScopeIsSpec": {
			input: tu.NewComposition("test-composition").
				WithCompositeTypeRef("example.org/v1", "XResource").
				WithPipelineMode().
				WithLabels(map[string]string{"version": "0.0.1"}).
				WithPipelineStep("step-a", "function-a", nil).
				BuildAsUnstructured(),
			want: want{hasDiff: true, scope: ChangeScopeSpec, revisionNamePredictable: true},
		},
		// A spec difference masked from display is still a spec change: --ignore-paths must not be able
		// to downgrade the scope, or --analyze-on=spec-change would skip a composition that genuinely
		// renders differently.
		"SpecDifferenceMasked_ScopeStillSpec": {
			input: tu.NewComposition("test-composition").
				WithCompositeTypeRef("example.org/v1", "XResource").
				WithPipelineMode().
				WithLabels(map[string]string{"version": "0.0.1"}).
				WithPipelineStep("step-a", "function-a", nil).
				BuildAsUnstructured(),
			ignorePaths: []string{"spec.pipeline"},
			want:        want{hasDiff: false, scope: ChangeScopeSpec, revisionNamePredictable: true},
		},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			clusterComp := tu.NewComposition("test-composition").
				WithCompositeTypeRef("example.org/v1", "XResource").
				WithPipelineMode().
				WithLabels(map[string]string{"version": "0.0.1"}).
				WithAnnotations(tt.clusterAnnotations).
				Build()

			processor := &DefaultCompDiffProcessor{
				definitionClient: tu.NewMockDefinitionClient().WithV2XRDForXR().Build(),
				compositionClient: tu.NewMockCompositionClient().
					WithSuccessfulCompositionFetch(clusterComp).
					Build(),
				config: ProcessorConfig{
					Logger:      tu.TestLogger(t, false),
					IgnorePaths: tt.ignorePaths,
				},
			}

			got, err := processor.calculateCompositionDiff(ctx, tt.input, nil)
			if err != nil {
				t.Fatalf("calculateCompositionDiff() unexpected error: %v", err)
			}

			if diff := gcmp.Diff(tt.want, want{hasDiff: got.diff != nil, scope: got.scope, revisionNamePredictable: got.revisionNamePredictable}, gcmp.AllowUnexported(want{})); diff != "" {
				t.Errorf("calculateCompositionDiff() mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

// TestChangeScope_triggersAnalysis pins the --analyze-on decision table (issue #472). The values are
// ordered, so the matrix should be monotonic: anything spec-change analyses, any-change also
// analyses, and always analyses everything.
func TestChangeScope_triggersAnalysis(t *testing.T) {
	type want struct {
		specChange bool
		anyChange  bool
		always     bool
		// unset is the zero-value AnalyzeOn, which callers constructing a ProcessorConfig directly
		// will hit; it must behave as the CLI default rather than analysing nothing.
		unset bool
	}

	tests := map[string]struct {
		scope ChangeScope
		want  want
	}{
		"None": {
			scope: ChangeScopeNone,
			want:  want{specChange: false, anyChange: false, always: true, unset: false},
		},
		// The case the whole flag exists for: a new CompositionRevision is created, but the user may
		// not want to pay a render per composite to find out whether it propagates.
		"Metadata": {
			scope: ChangeScopeMetadata,
			want:  want{specChange: false, anyChange: true, always: true, unset: true},
		},
		"Spec": {
			scope: ChangeScopeSpec,
			want:  want{specChange: true, anyChange: true, always: true, unset: true},
		},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			got := want{
				specChange: tt.scope.triggersAnalysis(AnalyzeOnSpecChange),
				anyChange:  tt.scope.triggersAnalysis(AnalyzeOnAnyChange),
				always:     tt.scope.triggersAnalysis(AnalyzeOnAlways),
				unset:      tt.scope.triggersAnalysis(""),
			}

			if diff := gcmp.Diff(tt.want, got, gcmp.AllowUnexported(want{})); diff != "" {
				t.Errorf("triggersAnalysis() mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

func TestDefaultCompDiffProcessor_partitionXRsByUpdatePolicy(t *testing.T) {
	// compLabels are the labels of the edited composition being diffed (which the resulting
	// CompositionRevision would inherit). An Automatic XR's compositionRevisionSelector is evaluated
	// against these to decide whether the XR would adopt the new revision.
	type droppedWant struct {
		name   string
		reason dt.FilterReason
	}

	errBackingXRGone := errors.New("backing XR gone")

	tests := map[string]struct {
		reason        string
		includeManual bool
		xrTimeout     time.Duration // the per-XR budget; zero adds none
		compName      string        // defaults to "test-comp" when empty
		compLabels    map[string]string
		xrs           []*un.Unstructured
		wantKept      []string
		wantDropped   []droppedWant
		// wantRepointing names which of wantKept would actually adopt the resulting revision, and so
		// are counted in RepointedComposites and seeded with its predicted name. It equals wantKept
		// except where --include-pinned keeps a Manual-policy XR, which stays pinned by its
		// compositionRevisionRef (issue #479).
		wantRepointing []string
		// resolve stands in for DiffProcessor.ResolveComposite, which a Manual claim naming no revision
		// itself is resolved with to read its backing XR's; unset, a composite is its own.
		resolve func(context.Context, *un.Unstructured) (*un.Unstructured, error)
		// wantUnresolved maps the name of each kept composite whose pin could not be read to the error it
		// carries.
		wantUnresolved map[string]error
		// wantUnresolvedClaim records, by name, whether each wantUnresolved error took the claim wording
		// (backing XR) rather than the supplied XR's own; unchecked when nil.
		wantUnresolvedClaim map[string]bool
		// liveSupplied names each composite supplied by --resource-file that the cluster has.
		liveSupplied []string
		// legacyXRD makes the composition's XRD a v1 XRD, whose composites hold their policy, pin and
		// revision selector at spec; a Namespaced v2 XRD otherwise.
		legacyXRD bool
		// xrdErr, when set, is the error getting the composition's XRD returns.
		xrdErr  error
		wantErr bool
		// wantErrIs, when set, is an error the returned one must wrap.
		wantErrIs error
	}{
		"LegacyXRReadsSpecUpdatePolicy": {
			reason:    "A v1 XRD's XR reads its policy and pin at spec, so a business spec.crossplane.compositionUpdatePolicy neither fails it nor unpins it.",
			legacyXRD: true,
			xrs: []*un.Unstructured{
				tu.NewResource("example.org/v1", "XResource", "legacy-xr").
					WithNestedField("Manual", "spec", "compositionUpdatePolicy").
					WithNestedField(map[string]any{"name": "test-comp-0ld0001"}, "spec", "compositionRevisionRef").
					WithNestedField(int64(3), "spec", "crossplane", "compositionUpdatePolicy").Build(),
			},
			wantDropped: []droppedWant{{name: "legacy-xr", reason: dt.FilterReasonManualPolicy}},
		},
		"LegacyXRIgnoresSpecCrossplanePin": {
			reason:    "A v1 XRD's Manual XR naming no revision at spec is not pinned by a business spec.crossplane.compositionRevisionRef, so it re-points.",
			legacyXRD: true,
			xrs: []*un.Unstructured{
				tu.NewResource("example.org/v1", "XResource", "legacy-xr").
					WithNestedField("Manual", "spec", "compositionUpdatePolicy").
					WithNestedField(map[string]any{"name": "business"}, "spec", "crossplane", "compositionRevisionRef").Build(),
			},
			wantKept:       []string{"legacy-xr"},
			wantRepointing: []string{"legacy-xr"},
		},
		"LegacyXRReadsSpecRevisionSelector": {
			reason:     "A v1 XRD's XR matches the revision selector at spec, not a business spec.crossplane.compositionRevisionSelector.",
			legacyXRD:  true,
			compLabels: map[string]string{"channel": "stable"},
			xrs: []*un.Unstructured{
				tu.NewResource("example.org/v1", "XResource", "legacy-xr").
					WithCompositionRevisionSelector(xp.CrossplaneAPIExtGroupV1, map[string]string{"channel": "stable"}, nil).
					WithNestedField(map[string]any{"matchLabels": map[string]any{"channel": "beta"}}, "spec", "crossplane", "compositionRevisionSelector").Build(),
			},
			wantKept:       []string{"legacy-xr"},
			wantRepointing: []string{"legacy-xr"},
		},
		"NamespacedXRReadsSpecCrossplane": {
			reason:     "A Namespaced v2 XRD's XR still prefers spec.crossplane, so its Automatic policy there wins over a spec Manual pin and its selector is honored.",
			compLabels: map[string]string{"channel": "stable"},
			xrs: []*un.Unstructured{
				tu.NewResource("example.org/v1", "XResource", "v2-xr").
					WithNestedField("Manual", "spec", "compositionUpdatePolicy").
					WithNestedField(map[string]any{"name": "test-comp-0ld0001"}, "spec", "compositionRevisionRef").
					WithNestedField("Automatic", "spec", "crossplane", "compositionUpdatePolicy").
					WithCompositionRevisionSelector(xp.CrossplaneAPIExtGroupV2, map[string]string{"channel": "beta"}, nil).Build(),
			},
			wantDropped: []droppedWant{{name: "v2-xr", reason: dt.FilterReasonRevisionSelectorMismatch}},
		},
		"XRDLookupErrorIsAnError": {
			reason:    "Without the XRD the paths are unknown, so classifying fails rather than guess.",
			xrdErr:    errBackingXRGone,
			xrs:       []*un.Unstructured{tu.NewResource("example.org/v1", "XResource", "xr").Build()},
			wantErr:   true,
			wantErrIs: errBackingXRGone,
		},
		// Crossplane pins a Manual composite only once it names a revision (crossplane v2.4.3
		// internal/controller/apiextensions/composite/api.go:163); one that names none gets the latest
		// revision, so it re-points like an Automatic one. Both the v2 and the legacy field paths count.
		"ManualWithRevisionRefV2PathIsDropped": {
			reason: "A Manual composite naming a revision at the v2 path is pinned to it, so applying the change does not reach it.",
			xrs: []*un.Unstructured{
				tu.NewResource("example.org/v1", "XResource", "manual-xr").WithNamespace("default").
					WithNestedField("Manual", "spec", "crossplane", "compositionUpdatePolicy").
					WithNestedField(map[string]any{"name": "test-comp-0ld0001"}, "spec", "crossplane", "compositionRevisionRef").Build(),
			},
			wantDropped: []droppedWant{{name: "manual-xr", reason: dt.FilterReasonManualPolicy}},
		},
		"ManualWithRevisionRefV1PathIsDropped": {
			reason: "A Manual composite naming a revision at the legacy path is pinned to it too.",
			xrs: []*un.Unstructured{
				tu.NewResource("example.org/v1", "XResource", "manual-xr").
					WithNestedField("Manual", "spec", "compositionUpdatePolicy").
					WithNestedField(map[string]any{"name": "test-comp-0ld0001"}, "spec", "compositionRevisionRef").Build(),
			},
			wantDropped: []droppedWant{{name: "manual-xr", reason: dt.FilterReasonManualPolicy}},
		},
		"ManualWithoutRevisionRefV2PathIsKeptAndRepoints": {
			reason: "A Manual composite naming no revision at the v2 path gets the latest one, so it is kept and re-points.",
			xrs: []*un.Unstructured{
				tu.NewResource("example.org/v1", "XResource", "manual-xr").WithNamespace("default").
					WithNestedField("Manual", "spec", "crossplane", "compositionUpdatePolicy").Build(),
			},
			wantKept:       []string{"manual-xr"},
			wantRepointing: []string{"manual-xr"},
		},
		"ManualWithoutRevisionRefV1PathIsKeptAndRepoints": {
			reason: "A Manual composite naming no revision at the legacy path gets the latest one, so it is kept and re-points.",
			xrs: []*un.Unstructured{
				tu.NewResource("example.org/v1", "XResource", "manual-xr").
					WithNestedField("Manual", "spec", "compositionUpdatePolicy").Build(),
			},
			wantKept:       []string{"manual-xr"},
			wantRepointing: []string{"manual-xr"},
		},
		// --include-pinned has nothing to unpin: the composite already re-points.
		"ManualWithoutRevisionRefUnderIncludeManualRepoints": {
			reason:        "--include-pinned has nothing to unpin: the composite already re-points.",
			includeManual: true,
			xrs: []*un.Unstructured{
				tu.NewResource("example.org/v1", "XResource", "manual-xr").WithNamespace("default").
					WithNestedField("Manual", "spec", "crossplane", "compositionUpdatePolicy").Build(),
			},
			wantKept:       []string{"manual-xr"},
			wantRepointing: []string{"manual-xr"},
		},
		// Crossplane ignores a compositionRevisionSelector under Manual (api.go:203), so one that
		// rejects the new revision does not keep a Manual composite with no revision off it.
		"ManualWithoutRevisionRefIgnoresRejectingSelector": {
			reason:     "Crossplane ignores a compositionRevisionSelector under Manual, so a rejecting one does not keep a Manual composite with no revision off the new revision.",
			compLabels: map[string]string{"version": "0.0.2"},
			xrs: []*un.Unstructured{
				tu.NewResource("example.org/v1", "XResource", "manual-xr").WithNamespace("default").
					WithNestedField("Manual", "spec", "crossplane", "compositionUpdatePolicy").
					WithCompositionRevisionSelector(xp.CrossplaneAPIExtGroupV2, map[string]string{"version": "0.0.1"}, nil).Build(),
			},
			wantKept:       []string{"manual-xr"},
			wantRepointing: []string{"manual-xr"},
		},
		// A Manual claim usually names no revision itself: Crossplane writes the pin onto its backing XR
		// alone (claim/syncer_ssa.go:147-152, :211). So it is pinned by its backing XR's ref.
		"ManualClaimWithoutRevisionRefBackingXRPinnedIsDropped": {
			reason: "A Manual claim usually names no revision itself, because Crossplane writes the pin onto its backing XR alone, so the backing XR's ref pins it.",
			xrs: []*un.Unstructured{
				tu.NewResource("example.org/v1", "Resource", "my-claim").WithNamespace("default").
					WithNestedField("Manual", "spec", "compositionUpdatePolicy").Build(),
			},
			resolve: func(context.Context, *un.Unstructured) (*un.Unstructured, error) {
				return tu.NewResource("example.org/v1", "XResource", "my-claim-x7k2p").
					WithNestedField("Manual", "spec", "compositionUpdatePolicy").
					WithNestedField(map[string]any{"name": "test-comp-0ld0001"}, "spec", "compositionRevisionRef").Build(), nil
			},
			wantDropped: []droppedWant{{name: "my-claim", reason: dt.FilterReasonManualPolicy}},
		},
		"ManualClaimWithoutRevisionRefBackingXRUnpinnedIsKeptAndRepoints": {
			reason: "A Manual claim whose backing XR names no revision either is not pinned, so it is kept and re-points.",
			xrs: []*un.Unstructured{
				tu.NewResource("example.org/v1", "Resource", "my-claim").WithNamespace("default").
					WithNestedField("Manual", "spec", "compositionUpdatePolicy").Build(),
			},
			resolve: func(context.Context, *un.Unstructured) (*un.Unstructured, error) {
				return tu.NewResource("example.org/v1", "XResource", "my-claim").
					WithNestedField("Manual", "spec", "compositionUpdatePolicy").Build(), nil
			},
			wantKept:       []string{"my-claim"},
			wantRepointing: []string{"my-claim"},
		},
		// Whether the claim is pinned is unknown, so it is neither filtered nor counted as re-pointing:
		// it is that claim's own error, not the run's.
		"ManualClaimWithoutRevisionRefResolveFailureIsKeptAsError": {
			reason: "Whether the claim is pinned is unknown when its backing XR cannot be resolved, so it is neither filtered nor counted as re-pointing: it is that claim's own error, not the run's.",
			xrs: []*un.Unstructured{
				tu.NewResource("example.org/v1", "Resource", "my-claim").WithNamespace("default").
					WithNestedField("Manual", "spec", "compositionUpdatePolicy").Build(),
			},
			resolve: func(context.Context, *un.Unstructured) (*un.Unstructured, error) {
				return nil, errBackingXRGone
			},
			wantKept:            []string{"my-claim"},
			wantUnresolved:      map[string]error{"my-claim": errBackingXRGone},
			wantUnresolvedClaim: map[string]bool{"my-claim": true},
		},
		"ManualClaimWithoutRevisionRefSlowLookupTimesOutAlone": {
			reason:    "The backing XR read runs under the claim's own XRTimeout, so a slow one fails that claim alone, as a failed read does.",
			xrTimeout: 10 * time.Millisecond,
			xrs: []*un.Unstructured{
				tu.NewResource("example.org/v1", "Resource", "my-claim").WithNamespace("default").
					WithNestedField("Manual", "spec", "compositionUpdatePolicy").Build(),
			},
			resolve: func(ctx context.Context, _ *un.Unstructured) (*un.Unstructured, error) {
				<-ctx.Done()

				return nil, context.Cause(ctx)
			},
			wantKept:       []string{"my-claim"},
			wantUnresolved: map[string]error{"my-claim": ErrXRTimedOut},
		},
		// A claim naming its own revision is pinned by it, without resolving its backing XR.
		"ManualClaimWithRevisionRefIsDroppedWithoutResolving": {
			reason: "A claim naming its own revision is pinned by it, without resolving its backing XR.",
			xrs: []*un.Unstructured{
				tu.NewResource("example.org/v1", "Resource", "my-claim").WithNamespace("default").
					WithNestedField("Manual", "spec", "compositionUpdatePolicy").
					WithNestedField(map[string]any{"name": "test-comp-0ld0001"}, "spec", "compositionRevisionRef").Build(),
			},
			resolve: func(context.Context, *un.Unstructured) (*un.Unstructured, error) {
				return nil, errors.New("resolved a claim that names its revision")
			},
			wantDropped: []droppedWant{{name: "my-claim", reason: dt.FilterReasonManualPolicy}},
		},
		"ManualClaimBackingXRBusinessPinIsIgnored": {
			reason: "A Manual claim's backing XR holds its pin at spec, so a business spec.crossplane.compositionRevisionRef does not pin it: it is kept and re-points.",
			xrs: []*un.Unstructured{
				tu.NewResource("example.org/v1", "Resource", "my-claim").WithNamespace("default").
					WithNestedField("Manual", "spec", "compositionUpdatePolicy").Build(),
			},
			resolve: func(context.Context, *un.Unstructured) (*un.Unstructured, error) {
				return tu.NewResource("example.org/v1", "XResource", "my-claim-x7k2p").
					WithNestedField("Manual", "spec", "compositionUpdatePolicy").
					WithNestedField(map[string]any{"name": "business"}, "spec", "crossplane", "compositionRevisionRef").Build(), nil
			},
			wantKept:       []string{"my-claim"},
			wantRepointing: []string{"my-claim"},
		},
		"LegacyLiveSuppliedXRReadsSpecPolicy": {
			reason:       "A v1 XRD's live supplied XR naming Automatic at spec settles its pin without a cluster read, and a business spec.crossplane.compositionUpdatePolicy does not fail it.",
			legacyXRD:    true,
			liveSupplied: []string{"file-xr"},
			xrs: []*un.Unstructured{
				tu.NewResource("example.org/v1", "XResource", "file-xr").WithNamespace("default").
					WithNestedField("Automatic", "spec", "compositionUpdatePolicy").
					WithNestedField(int64(3), "spec", "crossplane", "compositionUpdatePolicy").Build(),
			},
			resolve: func(context.Context, *un.Unstructured) (*un.Unstructured, error) {
				return nil, errBackingXRGone
			},
			wantKept:       []string{"file-xr"},
			wantRepointing: []string{"file-xr"},
		},
		"ClaimReadsSpecWhateverTheXRDSays": {
			reason: "A claim holds its policy and pin at spec even when the XRD's composites use spec.crossplane, so a business spec.crossplane.compositionUpdatePolicy neither fails it nor unpins it.",
			xrs: []*un.Unstructured{
				tu.NewResource("example.org/v1", "Resource", "my-claim").WithNamespace("default").
					WithNestedField("Manual", "spec", "compositionUpdatePolicy").
					WithNestedField(map[string]any{"name": "test-comp-0ld0001"}, "spec", "compositionRevisionRef").
					WithNestedField(int64(3), "spec", "crossplane", "compositionUpdatePolicy").Build(),
			},
			wantDropped: []droppedWant{{name: "my-claim", reason: dt.FilterReasonManualPolicy}},
		},
		"LiveSuppliedXRResolveFailureIsKeptAsError": {
			reason:       "Whether a live supplied XR naming no policy is pinned is unknown when its effective composite cannot be resolved, so it is kept as its own error, not re-pointing.",
			liveSupplied: []string{"file-xr"},
			xrs: []*un.Unstructured{
				tu.NewResource("example.org/v1", "XResource", "file-xr").WithNamespace("default").Build(),
			},
			resolve: func(context.Context, *un.Unstructured) (*un.Unstructured, error) {
				return nil, errBackingXRGone
			},
			wantKept:            []string{"file-xr"},
			wantUnresolved:      map[string]error{"file-xr": errBackingXRGone},
			wantUnresolvedClaim: map[string]bool{"file-xr": false},
		},
		"LiveSuppliedAutomaticXRIsNotResolved": {
			reason:       "A live supplied XR naming Automatic wins over the cluster for policy and ref, so it re-points without a cluster read that could only fail it.",
			liveSupplied: []string{"file-xr"},
			xrs: []*un.Unstructured{
				tu.NewResource("example.org/v1", "XResource", "file-xr").WithNamespace("default").
					WithNestedField("Automatic", "spec", "crossplane", "compositionUpdatePolicy").Build(),
			},
			resolve: func(context.Context, *un.Unstructured) (*un.Unstructured, error) {
				return nil, errBackingXRGone
			},
			wantKept:       []string{"file-xr"},
			wantRepointing: []string{"file-xr"},
		},
		"LiveSuppliedManualXROverLiveAutomaticPinnedIsDropped": {
			reason:       "A live supplied XR switching to Manual with no ref inherits the live ref, so it is pinned to the current revision and dropped.",
			liveSupplied: []string{"file-xr"},
			xrs: []*un.Unstructured{
				tu.NewResource("example.org/v1", "XResource", "file-xr").WithNamespace("default").
					WithNestedField("Manual", "spec", "crossplane", "compositionUpdatePolicy").Build(),
			},
			resolve: func(_ context.Context, u *un.Unstructured) (*un.Unstructured, error) {
				e := u.DeepCopy()
				_ = un.SetNestedField(e.Object, "test-comp-0ld0001", "spec", "crossplane", "compositionRevisionRef", "name")
				return e, nil
			},
			wantDropped: []droppedWant{{name: "file-xr", reason: dt.FilterReasonManualPolicy}},
		},
		"LiveSuppliedXROmittingPolicyOverLiveManualUnpinnedRepoints": {
			reason:       "A live supplied XR naming no policy over a live Manual XR naming no ref is Manual with no ref, so it re-points.",
			liveSupplied: []string{"file-xr"},
			xrs: []*un.Unstructured{
				tu.NewResource("example.org/v1", "XResource", "file-xr").WithNamespace("default").Build(),
			},
			resolve: func(_ context.Context, u *un.Unstructured) (*un.Unstructured, error) {
				e := u.DeepCopy()
				_ = un.SetNestedField(e.Object, "Manual", "spec", "crossplane", "compositionUpdatePolicy")
				return e, nil
			},
			wantKept:       []string{"file-xr"},
			wantRepointing: []string{"file-xr"},
		},
		"LiveSuppliedPinnedXRUnderIncludeManualIsKeptPinned": {
			reason:        "--include-pinned keeps a live supplied XR pinned by its effective composite, but it does not re-point.",
			includeManual: true,
			liveSupplied:  []string{"file-xr"},
			xrs: []*un.Unstructured{
				tu.NewResource("example.org/v1", "XResource", "file-xr").WithNamespace("default").Build(),
			},
			resolve: func(_ context.Context, u *un.Unstructured) (*un.Unstructured, error) {
				e := u.DeepCopy()
				_ = un.SetNestedField(e.Object, "Manual", "spec", "crossplane", "compositionUpdatePolicy")
				_ = un.SetNestedField(e.Object, "test-comp-0ld0001", "spec", "crossplane", "compositionRevisionRef", "name")
				return e, nil
			},
			wantKept: []string{"file-xr"},
		},
		// Manual side: --include-pinned keeps Manual XRs...
		"IncludeManualTrue_KeepsManualXRs": {
			includeManual: true,
			compLabels:    map[string]string{"version": "0.0.2"},
			xrs: []*un.Unstructured{
				tu.NewResource("example.org/v1", "XResource", "manual-xr").WithNamespace("default").
					WithNestedField("Manual", "spec", "crossplane", "compositionUpdatePolicy").
					WithNestedField(map[string]any{"name": "test-comp-0ld0001"}, "spec", "crossplane", "compositionRevisionRef").Build(),
				tu.NewResource("example.org/v1", "XResource", "auto-xr").WithNamespace("default").
					WithNestedField("Automatic", "spec", "crossplane", "compositionUpdatePolicy").Build(),
			},
			wantKept:       []string{"manual-xr", "auto-xr"},
			wantRepointing: []string{"auto-xr"},
			wantDropped:    nil,
			// ...but keeping the Manual XR for analysis does not unpin it: only auto-xr re-points.
		},
		// A Manual XR kept only by --include-pinned re-points not at all, so a run whose entire kept set
		// is Manual reports zero repointed composites even though it renders one composite.
		"IncludeManualTrue_OnlyManualXR_NoneRepoint": {
			includeManual: true,
			compLabels:    map[string]string{"version": "0.0.2"},
			xrs: []*un.Unstructured{
				tu.NewResource("example.org/v1", "XResource", "manual-only").WithNamespace("default").
					WithNestedField("Manual", "spec", "crossplane", "compositionUpdatePolicy").
					WithNestedField(map[string]any{"name": "test-comp-0ld0001"}, "spec", "crossplane", "compositionRevisionRef").Build(),
			},
			wantKept:       []string{"manual-only"},
			wantRepointing: nil,
			wantDropped:    nil,
		},
		// Selector side: ...but --include-pinned does NOT re-include selector-mismatched
		// Automatic XRs — they would never adopt the new revision.
		"IncludeManualTrue_StillDropsSelectorMismatchedAutomaticXRs": {
			includeManual: true,
			compLabels:    map[string]string{"version": "0.0.2"},
			xrs: []*un.Unstructured{
				tu.NewResource("example.org/v1", "XResource", "manual-xr").WithNamespace("default").
					WithNestedField("Manual", "spec", "crossplane", "compositionUpdatePolicy").
					WithNestedField(map[string]any{"name": "test-comp-0ld0001"}, "spec", "crossplane", "compositionRevisionRef").Build(),
				tu.NewResource("example.org/v1", "XResource", "auto-mismatch").WithNamespace("default").
					WithNestedField("Automatic", "spec", "crossplane", "compositionUpdatePolicy").
					WithCompositionRevisionSelector(xp.CrossplaneAPIExtGroupV2, map[string]string{"version": "0.0.1"}, nil).Build(),
			},
			wantKept:       []string{"manual-xr"},
			wantRepointing: nil,
			wantDropped:    []droppedWant{{name: "auto-mismatch", reason: dt.FilterReasonRevisionSelectorMismatch}},
			// The only kept XR is the pinned Manual one, so nothing re-points.
		},
		"IncludeManualFalse_FiltersManualXRs": {
			includeManual: false,
			compLabels:    map[string]string{"version": "0.0.2"},
			xrs: []*un.Unstructured{
				tu.NewResource("example.org/v1", "XResource", "manual-xr").WithNamespace("default").
					WithNestedField("Manual", "spec", "crossplane", "compositionUpdatePolicy").
					WithNestedField(map[string]any{"name": "test-comp-0ld0001"}, "spec", "crossplane", "compositionRevisionRef").Build(),
				tu.NewResource("example.org/v1", "XResource", "auto-xr").WithNamespace("default").
					WithNestedField("Automatic", "spec", "crossplane", "compositionUpdatePolicy").Build(),
			},
			wantKept:       []string{"auto-xr"},
			wantRepointing: []string{"auto-xr"},
			wantDropped:    []droppedWant{{name: "manual-xr", reason: dt.FilterReasonManualPolicy}},
		},
		// Automatic XR whose selector does not match the composition labels is dropped.
		"AutomaticSelectorMismatch_Dropped": {
			includeManual: false,
			compLabels:    map[string]string{"version": "0.0.2"},
			xrs: []*un.Unstructured{
				tu.NewResource("example.org/v1", "XResource", "selector-old").WithNamespace("default").
					WithNestedField("Automatic", "spec", "crossplane", "compositionUpdatePolicy").
					WithCompositionRevisionSelector(xp.CrossplaneAPIExtGroupV2, map[string]string{"version": "0.0.1"}, nil).Build(),
			},
			wantKept:       nil,
			wantRepointing: nil,
			wantDropped:    []droppedWant{{name: "selector-old", reason: dt.FilterReasonRevisionSelectorMismatch}},
		},
		// Automatic XR whose selector matches the composition labels is kept.
		"AutomaticSelectorMatch_Kept": {
			includeManual: false,
			compLabels:    map[string]string{"version": "0.0.2"},
			xrs: []*un.Unstructured{
				tu.NewResource("example.org/v1", "XResource", "selector-new").WithNamespace("default").
					WithNestedField("Automatic", "spec", "crossplane", "compositionUpdatePolicy").
					WithCompositionRevisionSelector(xp.CrossplaneAPIExtGroupV2, map[string]string{"version": "0.0.2"}, nil).Build(),
			},
			wantKept:       []string{"selector-new"},
			wantRepointing: []string{"selector-new"},
			wantDropped:    nil,
		},
		// A selector that keys on crossplane.io/composition-name (via Exists) matches because the
		// composition's predicted revision labels include that stamped label (added by
		// predictedRevisionLabels from the composition's name). Guards that augmentation.
		"AutomaticSelectorOnCompositionName_Kept": {
			includeManual: false,
			compName:      "xnopresources.example.org",
			compLabels:    map[string]string{"version": "0.0.2"},
			xrs: []*un.Unstructured{
				tu.NewResource("example.org/v1", "XResource", "name-selector").WithNamespace("default").
					WithNestedField("Automatic", "spec", "crossplane", "compositionUpdatePolicy").
					WithCompositionRevisionSelector(xp.CrossplaneAPIExtGroupV2, nil, []map[string]any{
						{"key": xp.LabelCompositionName, "operator": "Exists"},
					}).Build(),
			},
			wantKept:       []string{"name-selector"},
			wantRepointing: []string{"name-selector"},
			wantDropped:    nil,
		},
		// The hash label is stamped too, and is as predictable as the name — both derive from the
		// exported Composition.Hash(). Before issue #474 it was omitted from the predicted label set on
		// the stated grounds that it wasn't predictable, so an XR selecting on it was dropped as a
		// selector mismatch and told its own labels didn't match. Guards that it is stamped.
		"AutomaticSelectorOnCompositionHash_Kept": {
			includeManual: false,
			compName:      "xnopresources.example.org",
			compLabels:    map[string]string{"version": "0.0.2"},
			xrs: []*un.Unstructured{
				tu.NewResource("example.org/v1", "XResource", "hash-selector").WithNamespace("default").
					WithNestedField("Automatic", "spec", "crossplane", "compositionUpdatePolicy").
					WithCompositionRevisionSelector(xp.CrossplaneAPIExtGroupV2, nil, []map[string]any{
						{"key": xp.LabelCompositionHash, "operator": "Exists"},
					}).Build(),
			},
			wantKept:       []string{"hash-selector"},
			wantRepointing: []string{"hash-selector"},
			wantDropped:    nil,
		},
		// Automatic XR with no selector is kept (unchanged from prior behavior).
		"AutomaticNoSelector_Kept": {
			includeManual: false,
			compLabels:    map[string]string{"version": "0.0.2"},
			xrs: []*un.Unstructured{
				tu.NewResource("example.org/v1", "XResource", "no-selector").WithNamespace("default").
					WithNestedField("Automatic", "spec", "crossplane", "compositionUpdatePolicy").Build(),
				tu.NewResource("example.org/v1", "XResource", "default-policy").WithNamespace("default").Build(),
			},
			wantKept:       []string{"no-selector", "default-policy"},
			wantRepointing: []string{"no-selector", "default-policy"},
			wantDropped:    nil,
		},
		// Manual XR with a matching selector is still dropped by policy (reason manual_policy),
		// not rescued by the selector match.
		"ManualWithMatchingSelector_DroppedByPolicy": {
			includeManual: false,
			compLabels:    map[string]string{"version": "0.0.2"},
			xrs: []*un.Unstructured{
				tu.NewResource("example.org/v1", "XResource", "manual-match").WithNamespace("default").
					WithNestedField("Manual", "spec", "crossplane", "compositionUpdatePolicy").
					WithNestedField(map[string]any{"name": "test-comp-0ld0001"}, "spec", "crossplane", "compositionRevisionRef").
					WithCompositionRevisionSelector(xp.CrossplaneAPIExtGroupV2, map[string]string{"version": "0.0.2"}, nil).Build(),
			},
			wantKept:       nil,
			wantRepointing: nil,
			wantDropped:    []droppedWant{{name: "manual-match", reason: dt.FilterReasonManualPolicy}},
		},
		"EmptyList_ReturnsEmpty": {
			includeManual:  false,
			compLabels:     map[string]string{"version": "0.0.2"},
			xrs:            []*un.Unstructured{},
			wantKept:       nil,
			wantRepointing: nil,
			wantDropped:    nil,
		},
		// A deleting XR is on Crossplane's teardown path and will never adopt the resulting revision,
		// so it is dropped regardless of policy or selector (issue #452).
		"Deleting_Dropped": {
			includeManual: false,
			compLabels:    map[string]string{"version": "0.0.2"},
			xrs: []*un.Unstructured{
				tu.NewResource("example.org/v1", "XResource", "deleting-xr").WithNamespace("default").
					WithNestedField("Automatic", "spec", "crossplane", "compositionUpdatePolicy").
					WithDeletionTimestamp("2026-09-07T11:25:03Z").Build(),
				tu.NewResource("example.org/v1", "XResource", "live-xr").WithNamespace("default").
					WithNestedField("Automatic", "spec", "crossplane", "compositionUpdatePolicy").Build(),
			},
			wantKept:       []string{"live-xr"},
			wantRepointing: []string{"live-xr"},
			wantDropped:    []droppedWant{{name: "deleting-xr", reason: dt.FilterReasonDeleting}},
		},
		// Deletion is evaluated before the policy rules and is not rescued by --include-pinned: a
		// deleting Manual XR is reported as deleting, not as manual_policy.
		"DeletingManualXR_DroppedAsDeletingEvenWithIncludeManual": {
			includeManual: true,
			compLabels:    map[string]string{"version": "0.0.2"},
			xrs: []*un.Unstructured{
				tu.NewResource("example.org/v1", "XResource", "deleting-manual").WithNamespace("default").
					WithNestedField("Manual", "spec", "crossplane", "compositionUpdatePolicy").
					WithDeletionTimestamp("2026-09-07T11:25:03Z").Build(),
			},
			wantKept:       nil,
			wantRepointing: nil,
			wantDropped:    []droppedWant{{name: "deleting-manual", reason: dt.FilterReasonDeleting}},
		},
		// A matching compositionRevisionSelector does not rescue a deleting XR either.
		"DeletingWithMatchingSelector_Dropped": {
			includeManual: false,
			compLabels:    map[string]string{"version": "0.0.2"},
			xrs: []*un.Unstructured{
				tu.NewResource("example.org/v1", "XResource", "deleting-match").WithNamespace("default").
					WithNestedField("Automatic", "spec", "crossplane", "compositionUpdatePolicy").
					WithCompositionRevisionSelector(xp.CrossplaneAPIExtGroupV2, map[string]string{"version": "0.0.2"}, nil).
					WithDeletionTimestamp("2026-09-07T11:25:03Z").Build(),
			},
			wantKept:       nil,
			wantRepointing: nil,
			wantDropped:    []droppedWant{{name: "deleting-match", reason: dt.FilterReasonDeleting}},
		},
		// An explicit null deletionTimestamp is how round-tripped Kubernetes YAML spells "unset";
		// it must not be mistaken for a deleting XR.
		"NullDeletionTimestamp_Kept": {
			includeManual: false,
			compLabels:    map[string]string{"version": "0.0.2"},
			xrs: []*un.Unstructured{
				tu.NewResource("example.org/v1", "XResource", "null-ts-xr").WithNamespace("default").
					WithNestedField("Automatic", "spec", "crossplane", "compositionUpdatePolicy").
					WithDeletionTimestamp(nil).Build(),
			},
			wantKept:       []string{"null-ts-xr"},
			wantRepointing: []string{"null-ts-xr"},
			wantDropped:    nil,
		},
		// Composition with no labels: an Automatic XR with a non-empty selector cannot match, so it
		// is dropped as a selector mismatch.
		"NoCompositionLabels_SelectorMismatch_Dropped": {
			includeManual: false,
			compLabels:    nil,
			xrs: []*un.Unstructured{
				tu.NewResource("example.org/v1", "XResource", "selector-xr").WithNamespace("default").
					WithNestedField("Automatic", "spec", "crossplane", "compositionUpdatePolicy").
					WithCompositionRevisionSelector(xp.CrossplaneAPIExtGroupV2, map[string]string{"version": "0.0.2"}, nil).Build(),
			},
			wantKept:       nil,
			wantRepointing: nil,
			wantDropped:    []droppedWant{{name: "selector-xr", reason: dt.FilterReasonRevisionSelectorMismatch}},
		},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			defs := tu.NewMockDefinitionClient().WithV2XRDForXR()
			switch {
			case tt.xrdErr != nil:
				defs = defs.WithXRDForXRError(tt.xrdErr)
			case tt.legacyXRD:
				defs = defs.WithV1XRDForXR()
			}

			processor := &DefaultCompDiffProcessor{
				definitionClient: defs.Build(),
				config: ProcessorConfig{
					IncludeManual: tt.includeManual,
					XRTimeout:     tt.xrTimeout,
					Logger:        tu.TestLogger(t, false),
				},
				xrProc: &tu.MockDiffProcessor{ResolveCompositeFn: tt.resolve},
			}

			compName := tt.compName
			if compName == "" {
				compName = "test-comp"
			}

			newComp := tu.NewComposition(compName).
				WithCompositeTypeRef("example.org/v1", "XResource").
				WithLabels(tt.compLabels).
				BuildAsUnstructured()

			pred := predictRevision(typedComposition(t, newComp))

			var supplied map[dt.CompositeKey]suppliedState

			for _, xr := range tt.xrs {
				if slices.Contains(tt.liveSupplied, xr.GetName()) {
					if supplied == nil {
						supplied = make(map[dt.CompositeKey]suppliedState)
					}

					supplied[dt.CompositeKeyOf(xr)] = suppliedState{live: true}
				}
			}

			kept, dropped, repointing, unresolved, err := processor.partitionXRsByUpdatePolicy(t.Context(), tt.xrs, newComp, pred, supplied)

			if tt.wantErr {
				if err == nil {
					t.Fatalf("partitionXRsByUpdatePolicy() expected error, got nil")
				}

				if tt.wantErrIs != nil {
					if diff := gcmp.Diff(tt.wantErrIs, err, cmpopts.EquateErrors()); diff != "" {
						t.Errorf("%s\npartitionXRsByUpdatePolicy() error (-want +got):\n%s", tt.reason, diff)
					}
				}

				return
			}

			if err != nil {
				t.Fatalf("partitionXRsByUpdatePolicy() unexpected error: %v", err)
			}

			gotKept := make([]string, len(kept))
			for i, xr := range kept {
				gotKept[i] = xr.GetName()
			}

			if diff := gcmp.Diff(tt.wantKept, gotKept, cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("%s\nkept XR names mismatch (-want +got):\n%s", tt.reason, diff)
			}

			gotDropped := make([]droppedWant, len(dropped))
			for i, d := range dropped {
				gotDropped[i] = droppedWant{name: d.xr.GetName(), reason: d.reason}
			}

			if diff := gcmp.Diff(tt.wantDropped, gotDropped, cmpopts.EquateEmpty(), gcmp.AllowUnexported(droppedWant{})); diff != "" {
				t.Errorf("%s\ndropped XRs mismatch (-want +got):\n%s", tt.reason, diff)
			}

			var gotRepointing []string

			for _, xr := range kept {
				if repointing[objref.FromUnstructured(xr)] {
					gotRepointing = append(gotRepointing, xr.GetName())
				}
			}

			if diff := gcmp.Diff(tt.wantRepointing, gotRepointing, cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("%s\nrepointing XRs mismatch (-want +got):\n%s", tt.reason, diff)
			}

			gotUnresolved := make(map[string]error)

			for _, xr := range kept {
				if u, ok := unresolved[objref.FromUnstructured(xr)]; ok && u.err != nil {
					gotUnresolved[xr.GetName()] = u.err
				}
			}

			if diff := gcmp.Diff(tt.wantUnresolved, gotUnresolved, cmpopts.EquateEmpty(), cmpopts.EquateErrors()); diff != "" {
				t.Errorf("%s\nunresolved XRs mismatch (-want +got):\n%s", tt.reason, diff)
			}

			for name, claim := range tt.wantUnresolvedClaim {
				re, ok := errors.AsType[*resolveError](gotUnresolved[name])
				if !ok || re.claim != claim {
					t.Errorf("%s\nunresolved %q: want *resolveError with claim=%t, got %v", tt.reason, name, claim, gotUnresolved[name])
				}
			}
		})
	}
}

// TestDefaultCompDiffProcessor_collectXRDiffs_RevisionName pins which composites comp's composition
// provider resolves to the predicted revision: only the ones that would re-point at it, and none when the
// name is unpredictable. A Manual composite kept by --include-pinned stays pinned, so rendering it with
// the new name would render it against a revision it never uses. A claim reaches the provider as its
// backing XR, which is what gets the name. The supplied composites are passed through unmodified: the
// name is applied to what render consumes, never to the cluster's objects.
func TestDefaultCompDiffProcessor_buildImpactAnalysis(t *testing.T) {
	xr := tu.NewResource("example.org/v1", "XResource", "my-xr").WithNamespace("default").Build()
	ref := corev1.ObjectReference{APIVersion: "example.org/v1", Kind: "XResource", Name: "my-xr", Namespace: "default"}

	failures := []dt.ResourceValidationFailure{{
		APIVersion: "example.org/v1",
		Kind:       "Bucket",
		Name:       "my-bucket",
		Status:     "invalid",
		Errors:     []dt.FieldValidationError{{Type: "schema", Field: "spec.region", Message: "Required value"}},
	}}
	validationErr := &SchemaValidationError{Message: "validation failed", Failures: failures}

	modified := &dt.ResourceDiff{DiffType: dt.DiffTypeModified}
	equal := &dt.ResourceDiff{DiffType: dt.DiffTypeEqual}
	bucket := objref.RefOf("example.org/v1", "Bucket", "", "my-bucket")

	tests := map[string]struct {
		keep        func(*un.Unstructured) bool
		result      *XRDiffResult
		wantImpact  dt.XRImpact
		wantSummary dt.AffectedResourcesSummary
	}{
		// The impact's error is what both the per-XR entry and the top-level errors[] report, so it
		// must keep the typed validation breakdown rather than flatten it to a message.
		"ValidationErrorKeepsValidationFailures": {
			result: &XRDiffResult{Error: validationErr},
			wantImpact: dt.XRImpact{
				ObjectReference: ref,
				Status:          dt.XRStatusError,
				Error: &dt.OutputError{
					ResourceID:         "XResource/my-xr",
					Message:            validationErr.Error(),
					ValidationFailures: failures,
				},
			},
			wantSummary: dt.AffectedResourcesSummary{Total: 1, WithErrors: 1},
		},
		"PlainErrorCarriesOnlyItsMessage": {
			result: &XRDiffResult{Error: errors.New("render failed")},
			wantImpact: dt.XRImpact{
				ObjectReference: ref,
				Status:          dt.XRStatusError,
				Error:           &dt.OutputError{ResourceID: "XResource/my-xr", Message: "render failed"},
			},
			wantSummary: dt.AffectedResourcesSummary{Total: 1, WithErrors: 1},
		},
		"Changed": {
			result: &XRDiffResult{Diffs: map[objref.Ref]*dt.ResourceDiff{bucket: modified}},
			wantImpact: dt.XRImpact{
				ObjectReference: ref,
				Status:          dt.XRStatusChanged,
				Diffs:           map[objref.Ref]*dt.ResourceDiff{bucket: modified},
			},
			wantSummary: dt.AffectedResourcesSummary{Total: 1, WithChanges: 1},
		},
		"NoResultIsUnchanged": {
			wantImpact:  dt.XRImpact{ObjectReference: ref, Status: dt.XRStatusUnchanged},
			wantSummary: dt.AffectedResourcesSummary{Total: 1, Unchanged: 1},
		},
		"UnchangedCarriesNoDiffsByDefault": {
			result:      &XRDiffResult{Diffs: map[objref.Ref]*dt.ResourceDiff{bucket: equal}},
			wantImpact:  dt.XRImpact{ObjectReference: ref, Status: dt.XRStatusUnchanged},
			wantSummary: dt.AffectedResourcesSummary{Total: 1, Unchanged: 1},
		},
		"UnchangedCarriesKeptEqualDiffs": {
			keep:   func(*un.Unstructured) bool { return true },
			result: &XRDiffResult{Diffs: map[objref.Ref]*dt.ResourceDiff{bucket: equal}},
			wantImpact: dt.XRImpact{
				ObjectReference: ref,
				Status:          dt.XRStatusUnchanged,
				Diffs:           map[objref.Ref]*dt.ResourceDiff{bucket: equal},
			},
			wantSummary: dt.AffectedResourcesSummary{Total: 1, Unchanged: 1},
		},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			results := map[string]*XRDiffResult{}
			if tt.result != nil {
				results[resultKey(xr)] = tt.result
			}

			p := &DefaultCompDiffProcessor{config: ProcessorConfig{KeepEqualDiffs: tt.keep}}
			impacts, summary := p.buildImpactAnalysis([]*un.Unstructured{xr}, results)

			if diff := gcmp.Diff([]dt.XRImpact{tt.wantImpact}, impacts); diff != "" {
				t.Errorf("buildImpactAnalysis() impacts mismatch (-want +got):\n%s", diff)
			}

			if diff := gcmp.Diff(tt.wantSummary, summary); diff != "" {
				t.Errorf("buildImpactAnalysis() summary mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

func TestDefaultCompDiffProcessor_collectXRDiffs_RevisionName(t *testing.T) {
	const predicted = "comp-abc1234"

	auto := tu.NewResource("example.org/v1", "XResource", "auto-xr").WithNamespace("default").Build()
	manual := tu.NewResource("example.org/v1", "XResource", "manual-xr").WithNamespace("default").
		WithNestedField("Manual", "spec", "crossplane", "compositionUpdatePolicy").
		WithNestedField(map[string]any{"name": "comp-0ld0001"}, "spec", "crossplane", "compositionRevisionRef").Build()
	manualWithoutRef := tu.NewResource("example.org/v1", "XResource", "manual-unpinned-xr").WithNamespace("default").
		WithNestedField("Manual", "spec", "crossplane", "compositionUpdatePolicy").Build()
	selective := tu.NewResource("example.org/v1", "XResource", "selective-xr").WithNamespace("default").
		WithCompositionRevisionSelector(xp.CrossplaneAPIExtGroupV2, map[string]string{"channel": "stable"}, nil).Build()
	claim := tu.NewResource("example.org/v1", "Resource", "my-claim").WithNamespace("default").Build()
	backing := tu.NewResource("example.org/v1", "XResource", "my-claim-x7k2p").Build()
	// backingOlderVersion is a backing XR on a served version that is not the referenceable one.
	backingOlderVersion := tu.NewResource("example.org/v1alpha1", "XResource", "my-claim-x7k2p").Build()

	// The labels the predicted revision would carry; the selective composite's selector rejects them.
	revisionLabels := map[string]string{xp.LabelCompositionName: "comp"}

	tests := map[string]struct {
		reason string
		// xr is the composite comp diffs.
		xr *un.Unstructured
		// rendered is what the processor hands the provider: xr's effective composite, which for a claim is
		// its backing XR. xr when nil.
		rendered     *un.Unstructured
		revisionName string
		// wantRevision is the revision the provider resolves rendered to; empty for none.
		wantRevision string
	}{
		"RepointingCompositeGetsThePredictedName": {
			reason:       "A composite that would re-point at the new revision is rendered with its name.",
			xr:           auto,
			revisionName: predicted,
			wantRevision: predicted,
		},
		"ClaimsBackingXRGetsThePredictedName": {
			reason:       "A claim is rendered as its backing XR, which is matched by type and gets the name.",
			xr:           claim,
			rendered:     backing,
			revisionName: predicted,
			wantRevision: predicted,
		},
		"ClaimsBackingXROnOlderServedVersionGetsThePredictedName": {
			reason:       "A backing XR on a served version other than the compositeTypeRef's is matched by group and kind, so it renders with the diffed composition and gets the name, as the report says.",
			xr:           claim,
			rendered:     backingOlderVersion,
			revisionName: predicted,
			wantRevision: predicted,
		},
		"ManualCompositeKeepsItsRef": {
			reason:       "A Manual composite that names a revision stays pinned, so no revision is resolved and it keeps the ref it has.",
			xr:           manual,
			revisionName: predicted,
		},
		"ManualCompositeWithoutRefGetsThePredictedName": {
			reason:       "A Manual composite naming no revision gets the latest one, so it is rendered with the new revision's name.",
			xr:           manualWithoutRef,
			revisionName: predicted,
			wantRevision: predicted,
		},
		"SelectorRejectingTheRevisionKeepsItsRef": {
			reason:       "An Automatic composite whose compositionRevisionSelector rejects the new revision does not adopt it.",
			xr:           selective,
			revisionName: predicted,
		},
		"UnpredictableNameIsNeverUsed": {
			reason: "When the revision name cannot be predicted, the composite renders with the ref it has.",
			xr:     auto,
		},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			rendered := tt.rendered
			if rendered == nil {
				rendered = tt.xr
			}

			before := tt.xr.DeepCopy()

			var got types.ResolvedComposition

			processor := &DefaultCompDiffProcessor{
				definitionClient: tu.NewMockDefinitionClient().WithV2XRDForXR().Build(),
				xrProc: &tu.MockDiffProcessor{
					DiffSingleResourceFn: func(ctx context.Context, _ *un.Unstructured, provider types.CompositionProvider) (map[objref.Ref]*dt.ResourceDiff, types.RenderedResources, error) {
						var err error

						got, err = provider(ctx, rendered)

						return map[objref.Ref]*dt.ResourceDiff{}, types.RenderedResources{}, err
					},
				},
				config: ProcessorConfig{Logger: tu.TestLogger(t, false), IncludeManual: true},
			}

			comp := tu.NewComposition("comp").WithCompositeTypeRef("example.org/v1", "XResource").WithPipelineMode().Build()
			results := processor.collectXRDiffs(t.Context(), []*un.Unstructured{tt.xr}, comp, tt.revisionName, revisionLabels, nil, nil, nil)

			if err := results[resultKey(tt.xr)].Error; err != nil {
				t.Fatalf("%s\ncollectXRDiffs(): unexpected error: %v", tt.reason, err)
			}

			if diff := gcmp.Diff("comp", got.Composition.GetName()); diff != "" {
				t.Errorf("%s\ncollectXRDiffs() provider composition (-want +got):\n%s", tt.reason, diff)
			}

			if diff := gcmp.Diff(tt.wantRevision, got.RevisionName); diff != "" {
				t.Errorf("%s\ncollectXRDiffs() provider revision (-want +got):\n%s", tt.reason, diff)
			}

			if diff := gcmp.Diff(before, tt.xr); diff != "" {
				t.Errorf("%s\ncollectXRDiffs() modified the supplied composite (-before +after):\n%s", tt.reason, diff)
			}
		})
	}
}

// TestDefaultCompDiffProcessor_collectXRDiffs_PerXR covers XRTimeout and AfterXRDiff in comp: each
// affected composite gets its own deadline and fails alone, with no diffs, and the hook sees each
// successful composite's diffs.
func TestDefaultCompDiffProcessor_collectXRDiffs_PerXR(t *testing.T) {
	slow := tu.NewResource("example.org/v1", "XResource", "slow").Build()
	fast := tu.NewResource("example.org/v1", "XResource", "fast").Build()
	failing := tu.NewResource("example.org/v1", "XResource", "failing").Build()
	diff := &dt.ResourceDiff{Name: "cm", DiffType: dt.DiffTypeAdded}

	var hooked []string
	processor := &DefaultCompDiffProcessor{
		definitionClient: tu.NewMockDefinitionClient().WithV2XRDForXR().Build(),
		xrProc: &tu.MockDiffProcessor{
			DiffSingleResourceFn: func(ctx context.Context, xr *un.Unstructured, _ types.CompositionProvider) (map[objref.Ref]*dt.ResourceDiff, types.RenderedResources, error) {
				if xr.GetName() == "slow" {
					<-ctx.Done()
					return nil, types.RenderedResources{}, ctx.Err()
				}
				return map[objref.Ref]*dt.ResourceDiff{objref.FromUnstructured(xr): diff}, types.RenderedResources{}, nil
			},
		},
		config: ProcessorConfig{
			Logger:    tu.TestLogger(t, false),
			XRTimeout: 50 * time.Millisecond,
			AfterXRDiff: func(_ context.Context, diffs map[objref.Ref]*dt.ResourceDiff) error {
				for key := range diffs {
					hooked = append(hooked, key.Name)
					if key.Name == "failing" {
						return errors.New("plan failed")
					}
				}
				return nil
			},
		},
	}

	comp := tu.NewComposition("comp").WithCompositeTypeRef("example.org/v1", "XResource").WithPipelineMode().Build()
	results := processor.collectXRDiffs(t.Context(), []*un.Unstructured{slow, fast, failing}, comp, "", nil, nil, nil, nil)

	got := map[string]string{}
	for _, xr := range []*un.Unstructured{slow, fast, failing} {
		r := results[resultKey(xr)]
		if r.Error != nil {
			if len(r.Diffs) != 0 {
				t.Errorf("collectXRDiffs(): failed composite %s carries diffs", xr.GetName())
			}
			got[xr.GetName()] = r.Error.Error()
			continue
		}
		got[xr.GetName()] = fmt.Sprintf("%d diffs", len(r.Diffs))
	}

	want := map[string]string{
		"slow":    "unable to process resource example.org/v1/XResource//slow: timed out after 50ms: context canceled",
		"fast":    "1 diffs",
		"failing": "unable to process resource example.org/v1/XResource//failing: plan failed",
	}
	if diff := gcmp.Diff(want, got); diff != "" {
		t.Errorf("collectXRDiffs(): -want, +got:\n%s", diff)
	}
	if diff := gcmp.Diff([]string{"fast", "failing"}, hooked); diff != "" {
		t.Errorf("collectXRDiffs(): AfterXRDiff calls -want, +got:\n%s", diff)
	}
}

// TestPredictedRevisionLabels verifies the label set used to evaluate an XR's
// compositionRevisionSelector mirrors what a real CompositionRevision would carry: the composition's
// own labels plus crossplane.io/composition-name and crossplane.io/composition-hash. The source
// composition must not be mutated.
//
// The hash is supplied rather than computed, so this pins what this function is responsible for —
// stamping both labels from its inputs — and leaves the derivation to TestRevisionIdentity. Asserting
// against a locally recomputed Hash() would only restate the implementation.
func TestPredictedRevisionLabels(t *testing.T) {
	newComp := tu.NewComposition("xnopresources.example.org").
		WithCompositeTypeRef("example.org/v1", "XR").
		WithLabels(map[string]string{"version": "0.0.2"}).
		BuildAsUnstructured()

	got := predictedRevisionLabels(newComp, predictedRevision{
		name: "xnopresources.example.org-deadbee",
		hash: "deadbeef",
	})

	want := map[string]string{
		"version":               "0.0.2",
		xp.LabelCompositionName: "xnopresources.example.org",
		xp.LabelCompositionHash: "deadbeef",
	}

	if diff := gcmp.Diff(want, got); diff != "" {
		t.Errorf("predictedRevisionLabels() mismatch (-want +got):\n%s", diff)
	}

	// The source composition's own labels must be untouched (no stamped labels injected).
	for _, stamped := range []string{xp.LabelCompositionName, xp.LabelCompositionHash} {
		if _, injected := newComp.GetLabels()[stamped]; injected {
			t.Errorf("predictedRevisionLabels mutated the source composition's labels (injected %s)", stamped)
		}
	}
}

// TestRevisionIdentity pins the one derivation this tool mirrors from upstream rather than calling:
// NewCompositionRevision's "<composition>-<hash[:7]>" name and its hash[:63] label value. The two
// bounds differ, and upstream's guards are >= rather than >, so the short-hash cases matter — in
// particular "unknown", which is what Composition.Hash() returns on a marshal error and which must
// therefore round-trip identically here and in the cluster.
func TestRevisionIdentity(t *testing.T) {
	// A full sha256 hex digest: 64 characters, one more than the label-value limit.
	full := strings.Repeat("a", 63) + "b"

	tests := map[string]struct {
		compName string
		hash     string
		want     predictedRevision
	}{
		"FullDigestTruncatedToBothBounds": {
			compName: "xbuckets.example.org",
			hash:     full,
			want: predictedRevision{
				name: "xbuckets.example.org-aaaaaaa",
				hash: strings.Repeat("a", 63),
			},
		},
		"ExactlyLabelLimitIsUnchanged": {
			compName: "xbuckets.example.org",
			hash:     strings.Repeat("c", 63),
			want: predictedRevision{
				name: "xbuckets.example.org-ccccccc",
				hash: strings.Repeat("c", 63),
			},
		},
		"ExactlyNameSuffixLengthIsUnchanged": {
			compName: "xbuckets.example.org",
			hash:     "abcdef0",
			want:     predictedRevision{name: "xbuckets.example.org-abcdef0", hash: "abcdef0"},
		},
		"ShorterThanNameSuffixIsUsedWhole": {
			compName: "xbuckets.example.org",
			hash:     "abc",
			want:     predictedRevision{name: "xbuckets.example.org-abc", hash: "abc"},
		},
		"MarshalErrorSentinel": {
			// Composition.Hash() returns "unknown" if it cannot marshal. Seven characters, so the >=
			// guard truncates to the whole string and the name suffix is the sentinel itself.
			compName: "xbuckets.example.org",
			hash:     "unknown",
			want:     predictedRevision{name: "xbuckets.example.org-unknown", hash: "unknown"},
		},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			if diff := gcmp.Diff(tt.want, revisionIdentity(tt.compName, tt.hash), gcmp.AllowUnexported(predictedRevision{})); diff != "" {
				t.Errorf("revisionIdentity() mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

// TestPredictRevision checks that prediction is wired to Crossplane's own Composition.Hash() over
// labels, annotations and spec — so any of the three changing changes the predicted revision, and a
// composition that differs in none of them predicts the same revision it already has. The hash values
// themselves are deliberately not asserted; that would just restate upstream's algorithm.
func TestPredictRevision(t *testing.T) {
	base := func() *tu.CompositionBuilder {
		return tu.NewComposition("xbuckets.example.org").
			WithCompositeTypeRef("example.org/v1", "XBucket")
	}

	baseline := predictRevision(base().Build())

	if want := "xbuckets.example.org-"; !strings.HasPrefix(baseline.name, want) {
		t.Errorf("predictRevision() name = %q, want prefix %q", baseline.name, want)
	}

	same := predictRevision(base().Build())

	if same != baseline {
		t.Errorf("predictRevision() is not deterministic: %+v vs %+v", baseline, same)
	}

	// Labels and annotations are hashed as well as spec, which is the whole reason a metadata-only
	// composition edit still mints a revision.
	for name, differing := range map[string]*apiextensionsv1.Composition{
		"Labels":      base().WithLabels(map[string]string{"channel": "preview"}).Build(),
		"Annotations": base().WithAnnotations(map[string]string{"example.org/note": "hi"}).Build(),
		"Spec":        base().WithPipelineMode().Build(),
	} {
		t.Run(name, func(t *testing.T) {
			got := predictRevision(differing)
			if got == baseline {
				t.Errorf("predictRevision() unchanged by a difference in %s: %+v", name, got)
			}
		})
	}
}

// TestXRUpdatePolicy exercises the shared xp.XRUpdatePolicy reader (v2/v1 path precedence and the
// Automatic default) through the diffprocessor package that depends on it.
func TestXRUpdatePolicy(t *testing.T) {
	tests := map[string]struct {
		xr   *un.Unstructured
		want string
	}{
		"V2Path_Manual": {
			xr: tu.NewResource("example.org/v1", "XResource", "test-xr").
				WithNestedField("Manual", "spec", "crossplane", "compositionUpdatePolicy").
				Build(),
			want: "Manual",
		},
		"V2Path_Automatic": {
			xr: tu.NewResource("example.org/v1", "XResource", "test-xr").
				WithNestedField("Automatic", "spec", "crossplane", "compositionUpdatePolicy").
				Build(),
			want: "Automatic",
		},
		"V1Path_Manual": {
			xr: tu.NewResource("example.org/v1", "XResource", "test-xr").
				WithNestedField("Manual", "spec", "compositionUpdatePolicy").
				Build(),
			want: "Manual",
		},
		"V1Path_Automatic": {
			xr: tu.NewResource("example.org/v1", "XResource", "test-xr").
				WithNestedField("Automatic", "spec", "compositionUpdatePolicy").
				Build(),
			want: "Automatic",
		},
		"NoPolicy_DefaultsToAutomatic": {
			xr:   tu.NewResource("example.org/v1", "XResource", "test-xr").Build(),
			want: "Automatic",
		},
		"EmptyPolicy_DefaultsToAutomatic": {
			xr: tu.NewResource("example.org/v1", "XResource", "test-xr").
				WithNestedField("", "spec", "compositionUpdatePolicy").
				Build(),
			want: "Automatic",
		},
		"V2PathTakesPrecedenceOverV1Path": {
			xr: tu.NewResource("example.org/v1", "XResource", "test-xr").
				WithNestedField("Automatic", "spec", "compositionUpdatePolicy").
				WithNestedField("Manual", "spec", "crossplane", "compositionUpdatePolicy").
				Build(),
			want: "Manual", // v2 path value should be used
		},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			got, err := xp.XRUpdatePolicy(tt.xr.Object, tt.xr.GetAPIVersion())
			if err != nil {
				t.Fatalf("XRUpdatePolicy() unexpected error: %v", err)
			}

			if got != tt.want {
				t.Errorf("XRUpdatePolicy() = %v, want %v", got, tt.want)
			}
		})
	}
}

// TestDefaultCompDiffProcessor_collectXRDiffs_NestedXRCompositionLookup verifies that
// when processing nested XRs, the composition provider correctly distinguishes between:
// - Root XR type (matching the CLI composition's compositeTypeRef): returns CLI composition
// - Nested XR types (different GVK): should look up from cluster, not return CLI composition
//
// This test documents a bug where the composition provider always returns the CLI composition
// regardless of the resource type, causing nested XRs to be rendered with the wrong composition.
func TestDefaultCompDiffProcessor_collectXRDiffs_NestedXRCompositionLookup(t *testing.T) {
	ctx := t.Context()

	// Create the CLI composition targeting XParentResource
	parentComposition := tu.NewComposition("parent-composition").
		WithCompositeTypeRef("parent.example.org/v1", "XParentResource").
		WithPipelineMode().
		Build()

	// Create a composition for the nested XR (different type)
	childComposition := tu.NewComposition("child-composition").
		WithCompositeTypeRef("child.example.org/v1", "XChildResource").
		WithPipelineMode().
		Build()

	// Create the root XR (matches CLI composition type)
	// Root XR is identified by GVK+name+namespace, which matches what's in the xrs slice
	rootXR := tu.NewResource("parent.example.org/v1", "XParentResource", "test-parent").
		Build()

	// Create a nested XR (different type - does NOT match CLI composition)
	// Nested XR has different GVK, so it should look up its composition from cluster
	nestedXR := tu.NewResource("child.example.org/v1", "XChildResource", "test-child").
		Build()

	tests := map[string]struct {
		description        string
		setupMocks         func() (xp.CompositionClient, *tu.MockDiffProcessor, *[]string)
		xrs                []*un.Unstructured
		cliComposition     *apiextensionsv1.Composition
		wantRootCompName   string // Expected composition name for root XR
		wantNestedCompName string // Expected composition name for nested XR (if any)
	}{
		"RootXR_ReceivesCLIComposition_NestedXR_ReceivesClusterComposition": {
			description: "Verifies correct behavior: root XR gets CLI composition, nested XR gets its own composition from cluster",
			setupMocks: func() (xp.CompositionClient, *tu.MockDiffProcessor, *[]string) {
				// Track which compositions are returned for which resources
				compositionRequests := make([]string, 0)

				mockXRProc := &tu.MockDiffProcessor{
					DiffSingleResourceFn: func(ctx context.Context, res *un.Unstructured, compositionProvider types.CompositionProvider) (map[objref.Ref]*dt.ResourceDiff, types.RenderedResources, error) {
						// For the root XR, test what composition is returned
						comp, err := compositionProvider(ctx, res)
						if err != nil {
							return nil, types.RenderedResources{}, err
						}

						compositionRequests = append(compositionRequests, fmt.Sprintf("%s/%s->%s", res.GetKind(), res.GetName(), comp.Composition.GetName()))

						// Simulate processing a nested XR by calling the provider with a different resource type
						// This is what ProcessNestedXRs does when it encounters nested XRs
						nestedComp, err := compositionProvider(ctx, nestedXR)
						if err != nil {
							return nil, types.RenderedResources{}, err
						}

						compositionRequests = append(compositionRequests, fmt.Sprintf("%s/%s->%s", nestedXR.GetKind(), nestedXR.GetName(), nestedComp.Composition.GetName()))

						return make(map[objref.Ref]*dt.ResourceDiff), types.RenderedResources{}, nil
					},
				}

				mockCompClient := tu.NewMockCompositionClient().
					WithSuccessfulCompositionFetch(parentComposition).
					WithResourcesForComposition("parent-composition", "", []*un.Unstructured{rootXR}).
					// This will be called when looking up composition for nested XR
					WithSuccessfulCompositionMatch(childComposition).
					Build()

				return mockCompClient, mockXRProc, &compositionRequests
			},
			xrs:            []*un.Unstructured{rootXR},
			cliComposition: parentComposition,
			// Correct behavior: root XR gets CLI composition, nested XR gets its own from cluster
			wantRootCompName:   "parent-composition",
			wantNestedCompName: "child-composition",
		},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			mockCompClient, mockXRProc, compositionRequests := tt.setupMocks()

			processor := &DefaultCompDiffProcessor{
				compositionClient: mockCompClient,
				definitionClient:  tu.NewMockDefinitionClient().WithV1XRDForXR().Build(),
				xrProc:            mockXRProc,
				config: ProcessorConfig{
					Logger: tu.TestLogger(t, false),
				},
			}

			_ = processor.collectXRDiffs(ctx, tt.xrs, tt.cliComposition, "", nil, nil, nil, nil)

			// Verify the composition requests
			if len(*compositionRequests) < 2 {
				t.Fatalf("Expected at least 2 composition requests, got %d: %v", len(*compositionRequests), *compositionRequests)
			}

			// Check root XR composition
			rootRequest := (*compositionRequests)[0]

			expectedRoot := fmt.Sprintf("XParentResource/test-parent->%s", tt.wantRootCompName)
			if rootRequest != expectedRoot {
				t.Errorf("Root XR composition request mismatch: got %q, want %q", rootRequest, expectedRoot)
			}

			// Check nested XR composition - nested XR should get its own composition from cluster
			nestedRequest := (*compositionRequests)[1]
			expectedNested := fmt.Sprintf("XChildResource/test-child->%s", tt.wantNestedCompName)

			if nestedRequest != expectedNested {
				t.Errorf("Nested XR composition request mismatch: got %q, want %q", nestedRequest, expectedNested)
			}
		})
	}
}

// TestDefaultCompDiffProcessor_collectXRDiffs_NestedXRRunComposition covers a nested XR of another type
// than the diffed composition's: it renders with its own Composition from the run when the run has it
// and it would adopt that Composition's new revision, and with the cluster's otherwise (#515).
func TestDefaultCompDiffProcessor_collectXRDiffs_NestedXRRunComposition(t *testing.T) {
	parentComp := tu.NewComposition("parent").WithCompositeTypeRef("parent.example.org/v1", "XParent").WithPipelineMode().Build()
	// The run's child composition; the cluster's has no labels, so the run changes it.
	runChild := tu.NewComposition("child").WithCompositeTypeRef("child.example.org/v1", "XChild").WithPipelineMode().
		WithLabels(map[string]string{"version": "2"})
	clusterChild := tu.NewComposition("child").WithCompositeTypeRef("child.example.org/v1", "XChild").WithPipelineMode().Build()
	otherChild := tu.NewComposition("other-child").WithCompositeTypeRef("child.example.org/v1", "XChild").WithPipelineMode().Build()

	root := tu.NewResource("parent.example.org/v1", "XParent", "root").Build()
	nested := func(ref string) *tu.ResourceBuilder {
		b := tu.NewResource("child.example.org/v1", "XChild", "nested")
		if ref != "" {
			b = b.WithNestedField(map[string]any{"name": ref}, "spec", "crossplane", "compositionRef")
		}

		return b
	}

	childRevision := predictRevision(runChild.Build()).name

	type args struct {
		// nested is the nested XR the root's render hands the provider.
		nested *un.Unstructured
		// cluster is the composition the cluster resolves nested to.
		cluster types.ResolvedComposition
		// runComps are the run's Compositions; runChild when unset.
		runComps []*un.Unstructured
		// run, when set, replaces the run built from runComps.
		run map[string]runComposition
		// enforced is the nested XR's XRD's enforcedCompositionRef.
		enforced string
		// defalt is the nested XR's XRD's defaultCompositionRef.
		defalt string
		// clusterErr, when set, is the error the cluster's resolution of the nested XR returns.
		clusterErr error
		// xrdAPIVersion is the nested XR's XRD's apiVersion; v2 when unset.
		xrdAPIVersion string
		// xrdErr, when set, is the error getting the nested XR's XRD returns.
		xrdErr error
	}

	// errBoom is the error a run Composition that could not be read carries.
	errBoom := errors.New("boom")

	// want is the composition the nested XR renders with: its name, labels (the run's copy carries
	// version 2) and revision, or the message of the error resolving it.
	type want struct {
		Composition string
		Labels      map[string]string
		Revision    string
		Err         string
	}

	cases := map[string]struct {
		reason string
		args   args
		want   want
		// wantErrIs, when set, is an error the returned one must wrap.
		wantErrIs error
	}{
		"RefToRunCompositionGetsIt": {
			reason: "A nested XR naming a Composition in the run renders with the run's copy and its predicted revision.",
			args:   args{nested: nested("child").Build(), cluster: types.ResolvedComposition{Composition: otherChild, RevisionName: "other-child-0ld0001"}},
			want:   want{Composition: "child", Labels: runChild.Build().GetLabels(), Revision: childRevision},
		},
		"EnforcedRunCompositionOverridesRef": {
			reason: "A nested XR whose XRD enforces a Composition in the run renders with the run's copy, whatever its compositionRef names.",
			args:   args{nested: nested("other-child").Build(), enforced: "child", cluster: types.ResolvedComposition{Composition: otherChild, RevisionName: "other-child-0ld0001"}},
			want:   want{Composition: "child", Labels: runChild.Build().GetLabels(), Revision: childRevision},
		},
		"LegacyNestedXRReadsSpecCompositionRef": {
			reason: "A nested XR of a v1 XRD with both compositionRefs set reads spec.compositionRef, not spec.crossplane.compositionRef, as the cluster path reads it.",
			args: args{
				nested:        nested("other-child").WithNestedField(map[string]any{"name": "child"}, "spec", "compositionRef").Build(),
				xrdAPIVersion: xp.CrossplaneAPIExtGroupV1,
				cluster:       types.ResolvedComposition{Composition: otherChild, RevisionName: "other-child-0ld0001"},
			},
			want: want{Composition: "child", Labels: runChild.Build().GetLabels(), Revision: childRevision},
		},
		"LegacyNestedXRReadsSpecUpdatePolicy": {
			reason: "A nested XR of a v1 XRD reads its policy at spec, so a business spec.crossplane.compositionUpdatePolicy neither fails it nor keeps it off the run's revision.",
			args: args{
				nested: nested("").WithNestedField(map[string]any{"name": "child"}, "spec", "compositionRef").
					WithNestedField("Automatic", "spec", "compositionUpdatePolicy").
					WithNestedField(int64(3), "spec", "crossplane", "compositionUpdatePolicy").Build(),
				xrdAPIVersion: xp.CrossplaneAPIExtGroupV1,
				cluster:       types.ResolvedComposition{Composition: otherChild, RevisionName: "other-child-0ld0001"},
			},
			want: want{Composition: "child", Labels: runChild.Build().GetLabels(), Revision: childRevision},
		},
		"DefaultRunCompositionGetsIt": {
			reason: "A nested XR naming and selecting no Composition renders with the run's copy of its XRD's default, without the cluster resolving a revision of it, which can fail when no published revision suits the XR.",
			args: args{
				nested:     nested("").Build(),
				defalt:     "child",
				clusterErr: errors.New("no revision matches the selector"),
			},
			want: want{Composition: "child", Labels: runChild.Build().GetLabels(), Revision: childRevision},
		},
		"DefaultRunCompositionAtReferenceableVersionGetsIt": {
			reason: "A nested XR at another served version of its type than the run's default Composition's compositeTypeRef renders with it, since Crossplane reads the XR at its XRD's referenceable version.",
			args: args{
				nested:     tu.NewResource("child.example.org/v1alpha1", "XChild", "nested").Build(),
				defalt:     "child",
				clusterErr: errors.New("no revision matches the selector"),
			},
			want: want{Composition: "child", Labels: runChild.Build().GetLabels(), Revision: childRevision},
		},
		"SelectorSkipsDefault": {
			reason: "A nested XR with a compositionSelector is not given its XRD's default, as in Crossplane, so the cluster selects for it.",
			args: args{
				nested:  nested("").WithNestedField(map[string]any{"matchLabels": map[string]any{"tier": "x"}}, "spec", "crossplane", "compositionSelector").Build(),
				defalt:  "child",
				cluster: types.ResolvedComposition{Composition: otherChild, RevisionName: "other-child-0ld0001"},
			},
			want: want{Composition: "other-child", Revision: "other-child-0ld0001"},
		},
		"ClusterSelectedRunCompositionGetsIt": {
			reason: "A nested XR naming no Composition renders with the run's copy of the one the cluster selects for it.",
			args:   args{nested: nested("").Build(), cluster: types.ResolvedComposition{Composition: clusterChild}},
			want:   want{Composition: "child", Labels: runChild.Build().GetLabels(), Revision: childRevision},
		},
		"CompositionNotInRunGetsClusters": {
			reason: "A nested XR whose Composition is not in the run renders with the cluster's.",
			args:   args{nested: nested("other-child").Build(), cluster: types.ResolvedComposition{Composition: otherChild, RevisionName: "other-child-0ld0001"}},
			want:   want{Composition: "other-child", Revision: "other-child-0ld0001"},
		},
		"ManualNestedXRStaysPinned": {
			reason: "A Manual nested XR does not adopt the run's revision, so it renders with the cluster's pinned one.",
			args: args{
				nested: nested("child").WithNestedField("Manual", "spec", "crossplane", "compositionUpdatePolicy").
					WithNestedField(map[string]any{"name": "child-0ld0001"}, "spec", "crossplane", "compositionRevisionRef").Build(),
				cluster: types.ResolvedComposition{Composition: clusterChild, RevisionName: "child-0ld0001"},
			},
			want: want{Composition: "child", Revision: "child-0ld0001"},
		},
		"PinnedNestedXRIgnoresUnreadableRunComposition": {
			reason: "A Manual nested XR pinned to a revision does not use the run's Composition, so one that could not be read does not fail it.",
			args: args{
				nested: nested("child").WithNestedField("Manual", "spec", "crossplane", "compositionUpdatePolicy").
					WithNestedField(map[string]any{"name": "child-0ld0001"}, "spec", "crossplane", "compositionRevisionRef").Build(),
				cluster: types.ResolvedComposition{Composition: clusterChild, RevisionName: "child-0ld0001"},
				run:     map[string]runComposition{"child": {err: errBoom}},
			},
			want: want{Composition: "child", Revision: "child-0ld0001"},
		},
		"PinnedNestedXRIgnoresIncompatibleRunComposition": {
			reason: "A Manual nested XR pinned to a revision keeps the cluster's pinned one even when the run's Composition of that name composes another type.",
			args: args{
				nested: nested("child").WithNestedField("Manual", "spec", "crossplane", "compositionUpdatePolicy").
					WithNestedField(map[string]any{"name": "child-0ld0001"}, "spec", "crossplane", "compositionRevisionRef").Build(),
				cluster:  types.ResolvedComposition{Composition: clusterChild, RevisionName: "child-0ld0001"},
				runComps: []*un.Unstructured{tu.NewComposition("child").WithCompositeTypeRef("child.example.org/v1", "XOther").WithPipelineMode().BuildAsUnstructured()},
			},
			want: want{Composition: "child", Revision: "child-0ld0001"},
		},
		"SelectorRejectingRunRevisionGetsClusters": {
			reason: "An Automatic nested XR whose compositionRevisionSelector rejects the run's revision labels does not adopt it, so it renders with the cluster's.",
			args: args{
				nested:  nested("child").WithCompositionRevisionSelector(xp.CrossplaneAPIExtGroupV2, map[string]string{"version": "3"}, nil).Build(),
				cluster: types.ResolvedComposition{Composition: clusterChild, RevisionName: "child-0ld0001"},
			},
			want: want{Composition: "child", Revision: "child-0ld0001"},
		},
		"RunCompositionErrorIsReturned": {
			reason: "A nested XR naming a run Composition that could not be read fails, rather than silently rendering with the cluster's.",
			args: args{
				nested:  nested("child").Build(),
				cluster: types.ResolvedComposition{Composition: otherChild, RevisionName: "other-child-0ld0001"},
				run:     map[string]runComposition{"child": {err: errBoom}},
			},
			want:      want{Err: `cannot use composition "child" from the run: boom`},
			wantErrIs: errBoom,
		},
		"XRDLookupErrorIsAnError": {
			reason:    "A nested XR whose XRD cannot be read fails, rather than ignoring an enforced Composition the XRD may define.",
			args:      args{nested: nested("child").Build(), xrdErr: errBoom},
			want:      want{Err: "cannot get the XRD of XChild/nested: boom"},
			wantErrIs: errBoom,
		},
		"IncompatibleRunCompositionIsAnError": {
			reason: "A nested XR naming a run Composition of another composite type fails.",
			args: args{
				nested:   nested("child").Build(),
				cluster:  types.ResolvedComposition{Composition: otherChild, RevisionName: "other-child-0ld0001"},
				runComps: []*un.Unstructured{tu.NewComposition("child").WithCompositeTypeRef("child.example.org/v1", "XOther").WithPipelineMode().BuildAsUnstructured()},
			},
			want: want{Err: `composition "child" in the run composes child.example.org/v1 XOther, but nested XR "nested" is a child.example.org/v1 XChild`},
		},
		"RunCompositionOfAnotherGroupIsAnError": {
			reason: "A nested XR naming a run Composition of the same kind in another API group fails.",
			args: args{
				nested:   nested("child").Build(),
				cluster:  types.ResolvedComposition{Composition: otherChild, RevisionName: "other-child-0ld0001"},
				runComps: []*un.Unstructured{tu.NewComposition("child").WithCompositeTypeRef("other.example.org/v1", "XChild").WithPipelineMode().BuildAsUnstructured()},
			},
			want: want{Err: `composition "child" in the run composes other.example.org/v1 XChild, but nested XR "nested" is a child.example.org/v1 XChild`},
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			var (
				got    types.ResolvedComposition
				gotErr error
			)

			processor := &DefaultCompDiffProcessor{
				compositionClient: tu.NewMockCompositionClient().
					WithSuccessfulCompositionFetches([]*apiextensionsv1.Composition{parentComp, clusterChild}).
					WithFindMatchingComposition(func(context.Context, *un.Unstructured) (types.ResolvedComposition, error) {
						return tc.args.cluster, tc.args.clusterErr
					}).
					Build(),
				definitionClient: tu.NewMockDefinitionClient().
					WithGetXRDForXR(func(context.Context, schema.GroupVersionKind) (*un.Unstructured, error) {
						if tc.args.xrdErr != nil {
							return nil, tc.args.xrdErr
						}

						xrdAPIVersion := xp.CrossplaneAPIExtGroupV2
						if tc.args.xrdAPIVersion != "" {
							xrdAPIVersion = tc.args.xrdAPIVersion
						}

						// The XRD serves v1alpha1 too, but composites of it are of its referenceable v1.
						b := tu.NewXRD("xchildren.child.example.org", "child.example.org", "XChild").WithAPIVersion(xrdAPIVersion).
							WithVersion("v1alpha1", true, false).WithVersion("v1", true, true)
						if xrdAPIVersion == xp.CrossplaneAPIExtGroupV2 {
							b = b.WithScope(apiextensionsv1.CompositeResourceScopeNamespaced)
						}
						if tc.args.enforced != "" {
							b = b.WithEnforcedCompositionRef(tc.args.enforced)
						}
						if tc.args.defalt != "" {
							b = b.WithDefaultCompositionRef(tc.args.defalt)
						}

						return b.BuildAsUnstructured(), nil
					}).
					Build(),
				xrProc: &tu.MockDiffProcessor{
					DiffSingleResourceFn: func(ctx context.Context, _ *un.Unstructured, provider types.CompositionProvider) (map[objref.Ref]*dt.ResourceDiff, types.RenderedResources, error) {
						got, gotErr = provider(ctx, tc.args.nested)

						return map[objref.Ref]*dt.ResourceDiff{}, types.RenderedResources{}, gotErr
					},
				},
				config: ProcessorConfig{Logger: tu.TestLogger(t, false)},
			}

			runComps := tc.args.runComps
			if runComps == nil {
				runComps = []*un.Unstructured{runChild.BuildAsUnstructured()}
			}

			run := tc.args.run
			if run == nil {
				run = processor.runCompositions(t.Context(), runComps)
			}

			_ = processor.collectXRDiffs(t.Context(), []*un.Unstructured{root}, parentComp, "", nil, nil, nil, run)

			gotWant := want{}
			if gotErr != nil {
				gotWant.Err = gotErr.Error()
			} else {
				gotWant = want{Composition: got.Composition.GetName(), Labels: got.Composition.GetLabels(), Revision: got.RevisionName}
			}
			if diff := gcmp.Diff(tc.want, gotWant); diff != "" {
				t.Errorf("%s\ncollectXRDiffs() nested XR's composition (-want +got):\n%s", tc.reason, diff)
			}

			if tc.wantErrIs != nil {
				if diff := gcmp.Diff(tc.wantErrIs, gotErr, cmpopts.EquateErrors()); diff != "" {
					t.Errorf("%s\ncollectXRDiffs() nested XR's error (-want +got):\n%s", tc.reason, diff)
				}
			}
		})
	}
}

// TestDefaultCompDiffProcessor_DiffComposition_ReportErrorOutput verifies that when XR processing
// fails, the report carries the detailed error, attributed to the failed XR, for structured output,
// and the returned error names the failing XR and carries the detail: the command prints it once.
func TestDefaultCompDiffProcessor_DiffComposition_ReportErrorOutput(t *testing.T) {
	ctx := t.Context()

	// Create test composition
	testComp := tu.NewComposition("test-composition").
		WithCompositeTypeRef("example.org/v1", "XResource").
		WithPipelineMode().
		Build()

	// Create test XRs - one will succeed, one will fail
	successXR := tu.NewResource("example.org/v1", "XResource", "success-xr").
		WithNamespace("default").
		Build()
	failXR := tu.NewResource("example.org/v1", "XResource", "fail-xr").
		WithNamespace("default").
		Build()

	// Setup mocks
	xpClients := xp.Clients{
		Composition: tu.NewMockCompositionClient().
			WithSuccessfulCompositionFetch(testComp).
			WithResourcesForComposition("test-composition", "default", []*un.Unstructured{successXR, failXR}).
			Build(),
		Definition:   tu.NewMockDefinitionClient().WithV2XRDForXR().Build(),
		Function:     tu.NewMockFunctionClient().Build(),
		ResourceTree: tu.NewMockResourceTreeClient().Build(),
	}

	// Create mock XR processor that fails for one XR
	mockXRProc := &tu.MockDiffProcessor{
		DiffSingleResourceFn: func(_ context.Context, res *un.Unstructured, _ types.CompositionProvider) (map[objref.Ref]*dt.ResourceDiff, types.RenderedResources, error) {
			if res.GetName() == "fail-xr" {
				return nil, types.RenderedResources{}, fmt.Errorf("render pipeline failed: function timeout")
			}

			return make(map[objref.Ref]*dt.ResourceDiff), types.RenderedResources{}, nil
		},
	}

	logger := tu.TestLogger(t, false)
	processor := NewCompDiffProcessor(
		mockXRProc,
		xpClients.Composition,
		xpClients.Definition,
		WithLogger(logger),
	)

	// Run the diff - should succeed but report XR errors.
	//
	// The input composition must differ from the cluster's (hence the label): impact analysis is
	// skipped for an unchanged composition, which would make the XR failure under test unreachable.
	output, err := processor.DiffComposition(ctx, []*un.Unstructured{
		tu.NewComposition("test-composition").
			WithCompositeTypeRef("example.org/v1", "XResource").
			WithPipelineMode().
			WithLabels(map[string]string{"version": "0.0.2"}).
			BuildAsUnstructured(),
	}, "default", nil)

	// Should return error because one XR failed
	if err == nil {
		t.Fatal("Expected error due to XR processing failure, got nil")
	}

	for _, want := range []string{"impact analysis failed for 1 XR(s)", "unable to process resource XResource/fail-xr", "render pipeline failed"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("Expected the returned error to contain %q, got: %v", want, err)
		}
	}

	if output == nil || len(output.Errors) != 1 {
		t.Fatalf("Expected one error in the report, got: %+v", output)
	}

	if got := output.Errors[0]; got.ResourceID != "XResource/fail-xr" || !strings.Contains(got.Message, "render pipeline failed") {
		t.Errorf("Expected the report's error to name XResource/fail-xr and 'render pipeline failed', got: %+v", got)
	}
}

// TestDefaultCompDiffProcessor_DiffComposition_LateWarningsReachStructuredOutput is the comp-side twin
// of TestDefaultDiffProcessor_PerformDiff_LateWarningsReachStructuredOutput: an advisory that can only
// be discovered while releasing resources must still be in the report's warnings (warnings[]), not
// just on stderr. comp reaches
// teardown via xrProc.Cleanup, so it needs its own guard — the xr-side test cannot fail for it.
func TestDefaultCompDiffProcessor_DiffComposition_LateWarningsReachStructuredOutput(t *testing.T) {
	ctx := t.Context()

	const advisory = "Some containers could not be cleaned up"

	testComp := tu.NewComposition("test-composition").
		WithCompositeTypeRef("example.org/v1", "XResource").
		WithPipelineMode().
		Build()

	testXR := tu.NewResource("example.org/v1", "XResource", "test-xr").
		WithNamespace("default").
		Build()

	compClient := tu.NewMockCompositionClient().
		WithSuccessfulCompositionFetch(testComp).
		WithResourcesForComposition("test-composition", "default", []*un.Unstructured{testXR}).
		Build()

	var stderr bytes.Buffer

	advisories := NewAdvisoryCollector(&stderr)

	mockXRProc := &tu.MockDiffProcessor{
		DiffSingleResourceFn: func(context.Context, *un.Unstructured, types.CompositionProvider) (map[objref.Ref]*dt.ResourceDiff, types.RenderedResources, error) {
			return map[objref.Ref]*dt.ResourceDiff{}, types.RenderedResources{}, nil
		},
		// Stands in for the leftover-container advisory raised from the function provider's teardown,
		// which reaches comp through DefaultCompDiffProcessor.Cleanup -> xrProc.Cleanup.
		CleanupFn: func(context.Context) error {
			advisories.Raise(dt.OutputWarning{Message: advisory, Context: map[string]string{"errors": "1"}})
			return nil
		},
	}

	processor := NewCompDiffProcessor(mockXRProc, compClient, tu.NewMockDefinitionClient().WithV2XRDForXR().Build(),
		WithLogger(tu.TestLogger(t, false)),
		WithAdvisories(advisories),
	)

	// The input composition carries a label the cluster copy lacks, so impact analysis actually runs.
	changed := tu.NewComposition("test-composition").
		WithCompositeTypeRef("example.org/v1", "XResource").
		WithPipelineMode().
		WithLabels(map[string]string{"version": "0.0.2"}).
		BuildAsUnstructured()

	output, err := processor.DiffComposition(ctx, []*un.Unstructured{changed}, "default", nil)
	if err != nil {
		t.Fatalf("DiffComposition(): unexpected error: %v", err)
	}

	if !strings.Contains(stderr.String(), advisory) {
		t.Errorf("teardown advisory should reach stderr, got:\n%s", stderr.String())
	}

	// The report's warnings are what the structured renderer serializes as warnings[].
	want := []dt.OutputWarning{{Message: advisory, Context: map[string]string{"errors": "1"}}}
	if diff := gcmp.Diff(want, output.Warnings); diff != "" {
		t.Errorf("report warnings mismatch (-want +got):\n%s", diff)
	}
}

// newCompProcessorForTest builds a DefaultCompDiffProcessor wrapping the given composition client
// for use by the --resource preflight tests below.
func newCompProcessorForTest(t *testing.T, compClient xp.CompositionClient, includeManual bool) *DefaultCompDiffProcessor {
	t.Helper()

	logger := tu.TestLogger(t, false)

	config := ProcessorConfig{
		IncludeManual: includeManual,
		Logger:        logger,
		Advisories:    NewAdvisoryCollector(nil),
		RenderFunc: func(_ context.Context, _ logging.Logger, in RenderInputs) (render.CompositionOutputs, error) {
			return render.CompositionOutputs{CompositeResource: in.CompositeResource}, nil
		},
	}
	config.SetDefaultFactories()

	mockXR := &tu.MockDiffProcessor{
		DiffSingleResourceFn: func(context.Context, *un.Unstructured, types.CompositionProvider) (map[objref.Ref]*dt.ResourceDiff, types.RenderedResources, error) {
			return map[objref.Ref]*dt.ResourceDiff{}, types.RenderedResources{}, nil
		},
	}

	return &DefaultCompDiffProcessor{
		definitionClient:  tu.NewMockDefinitionClient().WithV2XRDForXR().Build(),
		compositionClient: compClient,
		config:            config,
		xrProc:            mockXR,
	}
}

// TestDefaultCompDiffProcessor_DiffComposition_ResourceMode covers the --resource code path:
// preflight, fail-fast on globally-unmatched refs, and surfacing of policy-filtered composites —
// including that a skipped impact analysis still reports them, since establishing them needs no
// render.
func TestDefaultCompDiffProcessor_DiffComposition_ResourceMode(t *testing.T) {
	comp := tu.NewComposition("test-comp").
		WithCompositeTypeRef("example.org/v1", "XR").
		WithPipelineMode().
		BuildAsUnstructured()

	xr1 := tu.NewResource("example.org/v1", "XR", "xr-1").
		InNamespace("ns").
		WithSpecField("compositionRef", map[string]any{"name": "test-comp"}).
		Build()

	xr2 := tu.NewResource("example.org/v1", "XR", "xr-2").
		InNamespace("ns").
		WithSpecField("compositionRef", map[string]any{"name": "test-comp"}).
		Build()

	// Manual-policy XR (v2 path), pinned: Crossplane pins only a Manual XR that names a revision.
	manualXR := tu.NewResource("example.org/v1", "XR", "manual-xr").
		InNamespace("ns").
		WithSpecField("compositionRef", map[string]any{"name": "test-comp"}).
		WithSpecField("crossplane", map[string]any{
			"compositionUpdatePolicy": "Manual",
			"compositionRevisionRef":  map[string]any{"name": "test-comp-0ld0001"},
		}).
		Build()

	// DispatchesToCorrectFindMode: DiffComposition routes to ref-lookup vs default-discovery
	// based on whether `resources` is non-empty. Verification is implicit via mode-specific
	// helpers — WithResourcesForComposition errors on refs-mode, WithCompositesByRef errors on
	// default-discovery, so wrong-mode dispatch surfaces as a non-nil DiffComposition error.
	t.Run("DispatchesToCorrectFindMode", func(t *testing.T) {
		dispatchTests := map[string]struct {
			resources         []k8stypes.NamespacedName
			namespace         string
			compositionClient xp.CompositionClient
		}{
			"EmptyResources_DefaultDiscovery": {
				resources: nil,
				namespace: "ns",
				compositionClient: tu.NewMockCompositionClient().
					WithSuccessfulCompositionFetch(&apiextensionsv1.Composition{}).
					WithResourcesForComposition("test-comp", "ns", []*un.Unstructured{xr1}).
					Build(),
			},
			"WithResources_RefLookup": {
				resources: []k8stypes.NamespacedName{{Namespace: "ns", Name: "xr-1"}, {Namespace: "ns", Name: "xr-2"}},
				namespace: "",
				compositionClient: tu.NewMockCompositionClient().
					WithSuccessfulCompositionFetch(&apiextensionsv1.Composition{}).
					WithCompositesByRef(xr1, xr2).
					Build(),
			},
		}

		for name, tt := range dispatchTests {
			t.Run(name, func(t *testing.T) {
				proc := newCompProcessorForTest(t, tt.compositionClient, false)
				if _, err := proc.DiffComposition(t.Context(), []*un.Unstructured{comp}, tt.namespace, tt.resources); err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
			})
		}
	})

	t.Run("ResourceMode_GloballyUnmatched_FailsFastNoRender", func(t *testing.T) {
		client := tu.NewMockCompositionClient().
			WithSuccessfulCompositionFetch(&apiextensionsv1.Composition{}).
			WithNoMatchingComposites().
			Build()

		proc := newCompProcessorForTest(t, client, false)

		output, err := proc.DiffComposition(t.Context(), []*un.Unstructured{comp}, "",
			[]k8stypes.NamespacedName{{Namespace: "ns", Name: "ghost"}})
		if err == nil {
			t.Fatal("expected error from globally-unmatched preflight, got nil")
		}

		if !strings.Contains(err.Error(), "ns/ghost") {
			t.Errorf("error message should name the unmatched ref, got: %v", err)
		}

		if output != nil {
			t.Errorf("expected no report to render before fail-fast, got: %+v", output)
		}
	})

	// RecordsFilteredInBothModes: Manual-policy XRs are recorded as XRStatusFiltered impacts (reason
	// manual_policy) whether the set came from --resource or from discovery; Scoped records which, so
	// the renderer can decide whether to name them. Each carries the revision it is pinned to as
	// FilterDetail.
	t.Run("RecordsFilteredInBothModes", func(t *testing.T) {
		pinnedManualXR := tu.NewResource("example.org/v1", "XR", "pinned-manual-xr").
			InNamespace("ns").
			WithSpecField("compositionRef", map[string]any{"name": "test-comp"}).
			WithSpecField("crossplane", map[string]any{
				"compositionUpdatePolicy": "Manual",
				"compositionRevisionRef":  map[string]any{"name": "test-comp-abc1234"},
			}).
			Build()

		filtered := func(name, detail string) dt.XRImpact {
			return dt.XRImpact{
				APIVersion: "example.org/v1", Kind: "XR", Name: name, Namespace: "ns",
				Status:       dt.XRStatusFiltered,
				FilterReason: dt.FilterReasonManualPolicy,
				FilterDetail: detail,
			}
		}

		type want struct {
			Scoped         bool
			Summary        dt.AffectedResourcesSummary
			ImpactAnalysis []dt.XRImpact
		}

		wantImpacts := []dt.XRImpact{
			filtered("manual-xr", "compositionRevisionRef: test-comp-0ld0001"),
			filtered("pinned-manual-xr", "compositionRevisionRef: test-comp-abc1234"),
		}

		cases := map[string]struct {
			scoped bool
			want   want
		}{
			"ResourceMode": {
				scoped: true,
				want:   want{Scoped: true, Summary: dt.AffectedResourcesSummary{Total: 2, FilteredByPolicy: 2}, ImpactAnalysis: wantImpacts},
			},
			"DefaultDiscovery": {
				want: want{Summary: dt.AffectedResourcesSummary{Total: 2, FilteredByPolicy: 2}, ImpactAnalysis: wantImpacts},
			},
		}

		for name, tt := range cases {
			t.Run(name, func(t *testing.T) {
				client := tu.NewMockCompositionClient().
					WithSuccessfulCompositionFetch(&apiextensionsv1.Composition{}).
					Build()

				proc := newCompProcessorForTest(t, client, false /* IncludeManual */)

				got, _, err := proc.processSingleComposition(t.Context(), comp, []*un.Unstructured{manualXR, pinnedManualXR}, nil, tt.scoped, proc.runCompositions(t.Context(), []*un.Unstructured{comp}))
				if err != nil {
					t.Fatalf("processSingleComposition: %v", err)
				}

				gotWant := want{Scoped: got.Scoped, Summary: got.AffectedResources, ImpactAnalysis: got.ImpactAnalysis}
				if diff := gcmp.Diff(tt.want, gotWant); diff != "" {
					t.Errorf("processSingleComposition() mismatch (-want +got):\n%s", diff)
				}
			})
		}
	})

	// SkipReportsFilterConsequences: a skipped impact analysis suppresses only the per-XR renders. What
	// the local filter pass already determined — how many composites were discovered, which of them
	// would not adopt the resulting revision, and how many would re-point — is reported either way, so
	// a run can never report zero affected composites beside a non-zero repointedComposites (issue
	// #478). The same table pins that a Manual composite kept by --include-pinned does not count as
	// re-pointing, whether or not the analysis runs (issue #479).
	t.Run("SkipReportsFilterConsequences", func(t *testing.T) {
		// A metadata-only edit: the same spec as the cluster copy plus one label. That is the only scope
		// --analyze-on=spec-change skips while still creating a CompositionRevision, which is what makes
		// the dropped-consequence bug observable.
		metaOnlyComp := tu.NewComposition("test-comp").
			WithCompositeTypeRef("example.org/v1", "XR").
			WithPipelineMode().
			WithLabels(map[string]string{"version": "0.0.2"}).
			BuildAsUnstructured()

		clusterComp := tu.NewComposition("test-comp").
			WithCompositeTypeRef("example.org/v1", "XR").
			WithPipelineMode().
			Build()

		type want struct {
			Skipped        bool
			Summary        dt.AffectedResourcesSummary
			RevisionImpact dt.RevisionImpact
			// Impacts is every ImpactAnalysis entry as "<status> <name>", in order, with " pinned" appended
			// for a Pinned one — deliberately not narrowed to the filtered ones. Under a skip the kept
			// composites were never evaluated, so ImpactAnalysis must hold only the filtered entries; a
			// changed/unchanged/error entry here would be a verdict the tool never earned, and narrowing
			// this view would hide exactly that.
			Impacts []string
		}

		// A Manual claim naming no revision itself, whose pin is read from its backing XR.
		claimWithoutRef := tu.NewResource("example.org/v1", "Claim", "unresolved-claim").
			InNamespace("ns").
			WithSpecField("compositionUpdatePolicy", "Manual").
			Build()

		cases := map[string]struct {
			reason        string
			analyzeOn     AnalyzeOn
			includeManual bool
			scoped        bool
			// unresolvedClaim adds claimWithoutRef, whose backing XR cannot be resolved.
			unresolvedClaim bool
			want            want
		}{
			"SkippedUnresolvedClaimKeepsItsError": {
				reason:          "Whether the claim is pinned is unknown, and that error is a verdict the run did earn, so a skip must not drop it: it stays in the report, the error counts and the exit status. It is not counted as re-pointing, and not marked Pinned.",
				analyzeOn:       AnalyzeOnSpecChange,
				unresolvedClaim: true,
				want: want{
					Skipped:        true,
					Summary:        dt.AffectedResourcesSummary{Total: 3, WithErrors: 1, FilteredByPolicy: 1},
					RevisionImpact: dt.RevisionImpact{ChangeScope: "metadata", CreatesRevision: true, RepointedComposites: 1},
					Impacts:        []string{"filtered manual-xr", "error unresolved-claim"},
				},
			},
			"AnalysedUnresolvedClaimKeepsItsError": {
				reason:          "The same unresolved claim is reported as an error when the analysis does run, next to the verdicts of the composites that were evaluated.",
				analyzeOn:       AnalyzeOnAnyChange,
				unresolvedClaim: true,
				want: want{
					Summary:        dt.AffectedResourcesSummary{Total: 3, Unchanged: 1, WithErrors: 1, FilteredByPolicy: 1},
					RevisionImpact: dt.RevisionImpact{ChangeScope: "metadata", CreatesRevision: true, RepointedComposites: 1},
					Impacts:        []string{"filtered manual-xr", "unchanged xr-1", "error unresolved-claim"},
				},
			},
			// Discovery records the filtered composite too; only the renderer leaves it unnamed.
			"Skipped_DefaultDiscovery_RecordsFilteredComposites": {
				analyzeOn: AnalyzeOnSpecChange,
				want: want{
					Skipped:        true,
					Summary:        dt.AffectedResourcesSummary{Total: 2, FilteredByPolicy: 1},
					RevisionImpact: dt.RevisionImpact{ChangeScope: "metadata", CreatesRevision: true, RepointedComposites: 1},
					Impacts:        []string{"filtered manual-xr"},
				},
			},
			"Skipped_ResourceMode_NamesFilteredComposites": {
				analyzeOn: AnalyzeOnSpecChange,
				scoped:    true,
				want: want{
					Skipped:        true,
					Summary:        dt.AffectedResourcesSummary{Total: 2, FilteredByPolicy: 1},
					RevisionImpact: dt.RevisionImpact{ChangeScope: "metadata", CreatesRevision: true, RepointedComposites: 1},
					Impacts:        []string{"filtered manual-xr"},
				},
			},
			// --include-pinned keeps the Manual composite, so nothing is filtered — but it stays pinned by
			// compositionRevisionRef, so only the Automatic composite re-points.
			"Skipped_IncludeManual_ManualCompositeDoesNotRepoint": {
				analyzeOn:     AnalyzeOnSpecChange,
				includeManual: true,
				scoped:        true,
				want: want{
					Skipped:        true,
					Summary:        dt.AffectedResourcesSummary{Total: 2},
					RevisionImpact: dt.RevisionImpact{ChangeScope: "metadata", CreatesRevision: true, RepointedComposites: 1},
				},
			},
			// The same tally when the analysis does run: both composites are evaluated, one re-points.
			// Evaluated, so unlike every skipped case they carry a verdict, and the one that does not
			// re-point is marked Pinned.
			"Analysed_IncludeManual_ManualCompositeDoesNotRepoint": {
				analyzeOn:     AnalyzeOnAnyChange,
				includeManual: true,
				scoped:        true,
				want: want{
					Summary:        dt.AffectedResourcesSummary{Total: 2, Unchanged: 2},
					RevisionImpact: dt.RevisionImpact{ChangeScope: "metadata", CreatesRevision: true, RepointedComposites: 1},
					Impacts:        []string{"unchanged xr-1", "unchanged manual-xr pinned"},
				},
			},
		}

		for name, tt := range cases {
			t.Run(name, func(t *testing.T) {
				client := tu.NewMockCompositionClient().
					WithSuccessfulCompositionFetch(clusterComp).
					Build()

				proc := newCompProcessorForTest(t, client, tt.includeManual)
				proc.config.AnalyzeOn = tt.analyzeOn

				xrs := []*un.Unstructured{xr1, manualXR}
				if tt.unresolvedClaim {
					xrs = append(xrs, claimWithoutRef)
					proc.xrProc.(*tu.MockDiffProcessor).ResolveCompositeFn = func(_ context.Context, res *un.Unstructured) (*un.Unstructured, error) {
						if res.GetKind() == "Claim" {
							return nil, errors.New("backing XR gone")
						}

						return res, nil
					}
				}

				got, _, err := proc.processSingleComposition(t.Context(), metaOnlyComp, xrs, nil, tt.scoped, proc.runCompositions(t.Context(), []*un.Unstructured{metaOnlyComp}))
				if err != nil {
					t.Fatalf("processSingleComposition: %v", err)
				}

				impacts := make([]string, 0, len(got.ImpactAnalysis))

				for _, impact := range got.ImpactAnalysis {
					entry := fmt.Sprintf("%s %s", impact.Status, impact.Name)
					if impact.Pinned {
						entry += " pinned"
					}

					impacts = append(impacts, entry)
				}

				// The predicted name's derivation is pinned by TestRevisionIdentity; this matrix only
				// needs it present, since the composition's name is predictable in every case.
				pred := predictRevision(typedComposition(t, metaOnlyComp))

				tt.want.RevisionImpact.PredictedRevisionName = pred.name

				gotWant := want{
					Skipped:        got.ImpactAnalysisSkipped,
					Summary:        got.AffectedResources,
					RevisionImpact: got.RevisionImpact,
					Impacts:        impacts,
				}

				if diff := gcmp.Diff(tt.want, gotWant, cmpopts.EquateEmpty()); diff != "" {
					t.Errorf("%s\nprocessSingleComposition() mismatch (-want +got):\n%s", tt.reason, diff)
				}
			})
		}
	})

	// RevisionSelectorMismatchSurfacedWithReasonAndCounts: an Automatic XR whose
	// compositionRevisionSelector does not match the diffed composition's labels is surfaced as
	// filtered with reason revision_selector_mismatch (and a detail hint), and counted in
	// FilteredBySelector rather than FilteredByPolicy.
	t.Run("RevisionSelectorMismatchSurfacedWithReasonAndCounts", func(t *testing.T) {
		labeledComp := tu.NewComposition("test-comp").
			WithCompositeTypeRef("example.org/v1", "XR").
			WithPipelineMode().
			WithLabels(map[string]string{"version": "0.0.2"}).
			BuildAsUnstructured()

		selectorMismatchXR := tu.NewResource("example.org/v1", "XR", "selector-xr").
			InNamespace("ns").
			WithSpecField("compositionRef", map[string]any{"name": "test-comp"}).
			WithSpecField("crossplane", map[string]any{"compositionUpdatePolicy": "Automatic"}).
			WithCompositionRevisionSelector(xp.CrossplaneAPIExtGroupV2, map[string]string{"version": "0.0.1"}, nil).
			Build()

		client := tu.NewMockCompositionClient().
			WithSuccessfulCompositionFetch(&apiextensionsv1.Composition{}).
			Build()

		proc := newCompProcessorForTest(t, client, false /* IncludeManual */)

		got, _, err := proc.processSingleComposition(t.Context(), labeledComp, []*un.Unstructured{selectorMismatchXR}, nil, true /* scoped */, proc.runCompositions(t.Context(), []*un.Unstructured{labeledComp}))
		if err != nil {
			t.Fatalf("processSingleComposition: %v", err)
		}

		if len(got.ImpactAnalysis) != 1 {
			t.Fatalf("ImpactAnalysis: got %d entries, want 1 (%+v)", len(got.ImpactAnalysis), got.ImpactAnalysis)
		}

		impact := got.ImpactAnalysis[0]
		if impact.Status != dt.XRStatusFiltered {
			t.Errorf("Status: got %q, want %q", impact.Status, dt.XRStatusFiltered)
		}

		if impact.FilterReason != dt.FilterReasonRevisionSelectorMismatch {
			t.Errorf("FilterReason: got %q, want %q", impact.FilterReason, dt.FilterReasonRevisionSelectorMismatch)
		}

		if !strings.Contains(impact.FilterDetail, "does not match composition labels") {
			t.Errorf("FilterDetail: got %q, want it to explain the mismatch", impact.FilterDetail)
		}

		if got.AffectedResources.FilteredBySelector != 1 {
			t.Errorf("FilteredBySelector: got %d, want 1", got.AffectedResources.FilteredBySelector)
		}

		if got.AffectedResources.FilteredByPolicy != 0 {
			t.Errorf("FilteredByPolicy: got %d, want 0", got.AffectedResources.FilteredByPolicy)
		}

		if got.AffectedResources.Total != 1 {
			t.Errorf("Total: got %d, want 1", got.AffectedResources.Total)
		}
	})
}

// renderCompReport renders a DiffComposition report as the human-readable diff and returns what it
// wrote to stdout.
func renderCompReport(t *testing.T, output *dt.CompDiffOutput) string {
	t.Helper()

	if output == nil {
		return ""
	}

	var stdout bytes.Buffer

	opts := renderer.DefaultDiffOptions()
	opts.UseColors = false
	opts.Stdout = &stdout
	opts.Stderr = &bytes.Buffer{}

	logger := tu.TestLogger(t, false)

	compRenderer := renderer.NewDefaultCompDiffRenderer(logger, renderer.NewDiffRenderer(logger, opts), opts)

	if err := compRenderer.RenderCompDiff(output); err != nil {
		t.Fatalf("RenderCompDiff(): %v", err)
	}

	return stdout.String()
}

// A composition identical to the cluster's still renders differently when its pipeline calls a
// changed function, so it is analysed at any-change but still skipped at spec-change.
func TestDefaultCompDiffProcessor_processSingleComposition_ChangedFunctions(t *testing.T) {
	builder := func() *tu.CompositionBuilder {
		return tu.NewComposition("test-comp").
			WithCompositeTypeRef("example.org/v1", "XR").
			WithPipelineMode().
			WithPipelineStep("step-a", "function-a", nil)
	}

	xr := tu.NewResource("example.org/v1", "XR", "xr-1").
		InNamespace("ns").
		WithSpecField("compositionRef", map[string]any{"name": "test-comp"}).
		Build()

	type want struct {
		Skipped     bool
		ChangeScope string
	}

	cases := map[string]struct {
		changed   []string
		analyzeOn AnalyzeOn
		want      want
	}{
		"NoChangedFunctionsSkips": {
			want: want{Skipped: true, ChangeScope: "none"},
		},
		"FunctionOnlyChangeTriggersAnalysis": {
			changed: []string{"function-a"},
			want:    want{ChangeScope: "none"},
		},
		"FunctionOnlyChangeUnreferencedFunctionStillSkips": {
			changed: []string{"function-b"},
			want:    want{Skipped: true, ChangeScope: "none"},
		},
		"FunctionOnlyChangeSpecChangeStillSkips": {
			changed:   []string{"function-a"},
			analyzeOn: AnalyzeOnSpecChange,
			want:      want{Skipped: true, ChangeScope: "none"},
		},
	}

	for name, tt := range cases {
		t.Run(name, func(t *testing.T) {
			client := tu.NewMockCompositionClient().
				WithSuccessfulCompositionFetch(builder().Build()).
				Build()

			proc := newCompProcessorForTest(t, client, false)
			proc.config.AnalyzeOn = tt.analyzeOn
			WithChangedFunctions(tt.changed...)(&proc.config)

			comp := builder().BuildAsUnstructured()
			got, _, err := proc.processSingleComposition(t.Context(), comp, []*un.Unstructured{xr}, nil, false, proc.runCompositions(t.Context(), []*un.Unstructured{comp}))
			if err != nil {
				t.Fatalf("processSingleComposition: %v", err)
			}

			gotWant := want{Skipped: got.ImpactAnalysisSkipped, ChangeScope: got.RevisionImpact.ChangeScope}
			if diff := gcmp.Diff(tt.want, gotWant); diff != "" {
				t.Errorf("processSingleComposition() mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

// A Manual XR pinned to a revision whose pipeline calls a changed function is rendered against that
// revision rather than deferred, unless --include-pinned keeps it for the revision-advance preview, and
// a revision calling no changed function stays deferred.
func TestDefaultCompDiffProcessor_processSingleComposition_PinnedXRWithChangedFunction(t *testing.T) {
	cliBuilder := func() *tu.CompositionBuilder {
		return tu.NewComposition("test-comp").
			WithCompositeTypeRef("example.org/v1", "XR").
			WithPipelineMode().
			WithPipelineStep("step-a", "function-a", nil)
	}

	pinnedXR := func(name string) *un.Unstructured {
		return tu.NewResource("example.org/v1", "XR", name).
			InNamespace("ns").
			WithSpecField("compositionRef", map[string]any{"name": "test-comp"}).
			WithSpecField("crossplane", map[string]any{
				"compositionUpdatePolicy": "Manual",
				"compositionRevisionRef":  map[string]any{"name": "test-comp-rev1"},
			}).
			Build()
	}

	// pinnedBackingXR is pinnedXR as a claim's backing XR, which holds its policy and pin at spec: only a
	// LegacyCluster XRD offers claims.
	pinnedBackingXR := tu.NewResource("example.org/v1", "XR", "pinned-xyz").
		InNamespace("ns").
		WithSpecField("compositionRef", map[string]any{"name": "test-comp"}).
		WithSpecField("compositionUpdatePolicy", "Manual").
		WithSpecField("compositionRevisionRef", map[string]any{"name": "test-comp-rev1"}).
		Build()

	// A Manual claim, whose render resolves the composition for its backing XR (see
	// CompositeDiffer.ResolveComposite): the revision's compositeTypeRef names the XR's kind, not the claim's.
	claim := tu.NewResource("example.org/v1", "Claim", "pinned").InNamespace("ns").
		WithSpecField("compositionUpdatePolicy", "Manual").
		WithSpecField("compositionRevisionRef", map[string]any{"name": "test-comp-rev1"}).
		Build()
	// A Manual claim naming no revision itself, as Crossplane leaves one: the pin is on its backing XR.
	claimWithoutRef := tu.NewResource("example.org/v1", "Claim", "pinned").InNamespace("ns").
		WithSpecField("compositionUpdatePolicy", "Manual").
		Build()
	// The backing XR of a claim not bound to a revision yet, which Crossplane gives the latest one.
	unpinnedXR := tu.NewResource("example.org/v1", "XR", "pinned-xyz").
		InNamespace("ns").
		WithSpecField("compositionRef", map[string]any{"name": "test-comp"}).
		WithSpecField("compositionUpdatePolicy", "Manual").
		Build()

	// The pinned revision's pipeline has a step the CLI composition lacks, so a render that saw the
	// CLI composition instead is detectable.
	revisionWith := func(fn string) *apiextensionsv1.Composition {
		return tu.NewComposition("test-comp").
			WithCompositeTypeRef("example.org/v1", "XR").
			WithPipelineMode().
			WithPipelineStep("step-old", fn, nil).
			Build()
	}

	type want struct {
		Status           dt.XRStatus
		FilterReason     dt.FilterReason
		Pinned           bool
		RenderedRevision string
		// Pipeline is the function names of the composition the render was given; nil when no render.
		Pipeline []string
		Error    bool
	}

	cases := map[string]struct {
		reason        string
		revision      *apiextensionsv1.Composition
		lookupErr     error
		includeManual bool
		unrelated     bool
		// claim is the composite diffed instead of a pinned XR, and backing its effective composite
		// (pinnedBackingXR when nil).
		claim   *un.Unstructured
		backing *un.Unstructured
		// resolveErr fails resolving the claim's effective composite.
		resolveErr error
		want       want
	}{
		"PinnedXRWithChangedFunctionRendersPinnedRevision": {
			revision: revisionWith("function-a"),
			want:     want{Status: dt.XRStatusUnchanged, Pinned: true, RenderedRevision: "test-comp-rev1", Pipeline: []string{"function-a"}},
		},
		"PinnedXRWithUnrelatedFunctionChangeStaysDeferred": {
			revision: revisionWith("function-other"),
			want:     want{Status: dt.XRStatusFiltered, FilterReason: dt.FilterReasonManualPolicy},
		},
		// Issue #516: the revision is checked against the backing XR's type, and the render, handed the
		// backing XR, finds the pin under its key.
		"PinnedClaimWithChangedFunctionRendersPinnedRevision": {
			revision: revisionWith("function-a"),
			claim:    claim,
			want:     want{Status: dt.XRStatusUnchanged, Pinned: true, RenderedRevision: "test-comp-rev1", Pipeline: []string{"function-a"}},
		},
		"PinnedClaimWithUnrelatedFunctionChangeStaysDeferred": {
			revision: revisionWith("function-other"),
			claim:    claim,
			want:     want{Status: dt.XRStatusFiltered, FilterReason: dt.FilterReasonManualPolicy},
		},
		"ClaimPinnedByBackingXRWithChangedFunctionRendersPinnedRevision": {
			reason:   "A Manual claim naming no revision is pinned by its backing XR's, so it is treated the same.",
			revision: revisionWith("function-a"),
			claim:    claimWithoutRef,
			want:     want{Status: dt.XRStatusUnchanged, Pinned: true, RenderedRevision: "test-comp-rev1", Pipeline: []string{"function-a"}},
		},
		"ClaimWithoutRevisionRenderedAgainstDiffedComposition": {
			reason:   "With no revision on the backing XR either, the claim is not pinned: Crossplane gives it the latest revision, so it renders against the diffed composition and re-points, like an Automatic one, whatever the revision it is not pinned to calls.",
			revision: revisionWith("function-other"),
			claim:    claimWithoutRef,
			backing:  unpinnedXR,
			want:     want{Status: dt.XRStatusUnchanged, Pipeline: []string{"function-a"}},
		},
		"ClaimWithoutRevisionUnresolvableBackingXRIsPerClaimError": {
			reason:     "Whether that claim is pinned is unknown when its backing XR cannot be resolved: the claim's own error, with no render, and not counted as re-pointing.",
			revision:   revisionWith("function-a"),
			claim:      claimWithoutRef,
			resolveErr: errors.New("backing XR gone"),
			want:       want{Status: dt.XRStatusError, Error: true},
		},
		"PinnedXRWithChangedFunctionRendersWhenCompositionCallsNone": {
			revision:  revisionWith("function-a"),
			unrelated: true,
			want:      want{Status: dt.XRStatusUnchanged, Pinned: true, RenderedRevision: "test-comp-rev1", Pipeline: []string{"function-a"}},
		},
		"IncludePinnedWithChangedFunctionPreviewsAdvance": {
			revision:      revisionWith("function-a"),
			includeManual: true,
			want:          want{Status: dt.XRStatusUnchanged, Pinned: true, Pipeline: []string{"function-a"}},
		},
		"PinnedRevisionLookupErrorIsPerXRError": {
			lookupErr: errors.New("revision gone"),
			want:      want{Status: dt.XRStatusError, Pinned: true, Error: true},
		},
		// The lookup failure says nothing about the revision, so it must not raise the analysis scope
		// of a composition that matches the cluster and calls no changed function.
		"PinnedRevisionLookupErrorDoesNotRaiseScope": {
			lookupErr: errors.New("revision gone"),
			unrelated: true,
			want:      want{Status: dt.XRStatusFiltered, FilterReason: dt.FilterReasonManualPolicy},
		},
	}

	for name, tt := range cases {
		t.Run(name, func(t *testing.T) {
			// unrelated: the diffed composition matches the cluster and calls no changed function.
			cliComp := cliBuilder()
			if tt.unrelated {
				cliComp = tu.NewComposition("test-comp").
					WithCompositeTypeRef("example.org/v1", "XR").
					WithPipelineMode().
					WithPipelineStep("step-a", "function-other", nil)
			}

			client := tu.NewMockCompositionClient().
				WithSuccessfulCompositionFetch(cliComp.Build()).
				WithFindMatchingComposition(func(context.Context, *un.Unstructured) (types.ResolvedComposition, error) {
					if tt.lookupErr != nil {
						return types.ResolvedComposition{}, tt.lookupErr
					}

					return types.ResolvedComposition{Composition: tt.revision, RevisionName: "test-comp-rev1"}, nil
				}).
				Build()

			proc := newCompProcessorForTest(t, client, tt.includeManual)
			WithChangedFunctions("function-a")(&proc.config)

			var (
				gotPipeline []string
				gotRevision string
			)

			backing := tt.backing
			if backing == nil {
				backing = pinnedBackingXR
			}

			resolveComposite := func(_ context.Context, res *un.Unstructured) (*un.Unstructured, error) {
				if res.GetKind() == "Claim" {
					return backing, tt.resolveErr
				}

				return res, nil
			}

			proc.xrProc = &tu.MockDiffProcessor{
				ResolveCompositeFn: resolveComposite,
				// Like the real one, the provider is handed the effective composite.
				DiffSingleResourceFn: func(ctx context.Context, xr *un.Unstructured, provider types.CompositionProvider) (map[objref.Ref]*dt.ResourceDiff, types.RenderedResources, error) {
					composite, err := resolveComposite(ctx, xr)
					if err != nil {
						return nil, types.RenderedResources{}, err
					}

					resolved, err := provider(ctx, composite)
					if err != nil {
						return nil, types.RenderedResources{}, err
					}

					gotRevision = resolved.RevisionName
					for _, step := range resolved.Composition.Spec.Pipeline {
						gotPipeline = append(gotPipeline, step.FunctionRef.Name)
					}

					return map[objref.Ref]*dt.ResourceDiff{}, types.RenderedResources{}, nil
				},
			}

			input := pinnedXR("pinned")
			if tt.claim != nil {
				input = tt.claim
			}

			comp := cliComp.BuildAsUnstructured()
			got, _, err := proc.processSingleComposition(t.Context(), comp, []*un.Unstructured{input}, nil, false, proc.runCompositions(t.Context(), []*un.Unstructured{comp}))
			if err != nil {
				t.Fatalf("processSingleComposition: %v", err)
			}

			if len(got.ImpactAnalysis) != 1 {
				t.Fatalf("ImpactAnalysis: got %d entries, want 1 (%+v)", len(got.ImpactAnalysis), got.ImpactAnalysis)
			}

			impact := got.ImpactAnalysis[0]
			gotWant := want{
				Status:           impact.Status,
				FilterReason:     impact.FilterReason,
				Pinned:           impact.Pinned,
				RenderedRevision: impact.RenderedRevision,
				Pipeline:         gotPipeline,
				Error:            impact.Error != nil,
			}

			// A lookup failure is reported on the XR, and no render is attempted for it.
			if diff := gcmp.Diff(tt.want, gotWant); diff != "" {
				t.Errorf("%s\nprocessSingleComposition() mismatch (-want +got):\n%s", tt.reason, diff)
			}

			if tt.want.RenderedRevision != "" && gotRevision != tt.want.RenderedRevision {
				t.Errorf("render revision: got %q, want %q", gotRevision, tt.want.RenderedRevision)
			}
		})
	}
}

// TestDefaultCompDiffProcessor_processSingleComposition_PinnedBackingXROfFilteredClaim pins that the
// backing-XR drop runs after the pinned step: a Manual claim naming a revision that calls no changed
// function stays filtered, so its backing XR, still pinned in the cluster to a revision calling a changed
// function, is the only entry that reports that change and must still be rendered against that revision.
func TestDefaultCompDiffProcessor_processSingleComposition_PinnedBackingXROfFilteredClaim(t *testing.T) {
	cliComp := tu.NewComposition("test-comp").
		WithCompositeTypeRef("example.org/v1", "XR").
		WithPipelineMode().
		WithPipelineStep("step-a", "function-a", nil)

	// A claim and its backing XR hold these at spec: only a LegacyCluster XRD offers claims.
	claim := tu.NewResource("example.org/v1", "Claim", "my-claim").InNamespace("ns").
		WithSpecField("compositionUpdatePolicy", "Manual").
		WithSpecField("compositionRevisionRef", map[string]any{"name": "test-comp-rev0"}).Build()
	backing := tu.NewResource("example.org/v1", "XR", "my-claim-xyz").
		WithSpecField("compositionRef", map[string]any{"name": "test-comp"}).
		WithSpecField("compositionUpdatePolicy", "Manual").
		WithSpecField("compositionRevisionRef", map[string]any{"name": "test-comp-rev1"}).
		WithSpecField("claimRef", map[string]any{"apiVersion": "example.org/v1", "kind": "Claim", "name": "my-claim", "namespace": "ns"}).
		Build()

	// Revision 1 calls the changed function; revision 0, which the claim names, does not.
	revisions := map[string]*apiextensionsv1.Composition{
		"test-comp-rev0": tu.NewComposition("test-comp").WithCompositeTypeRef("example.org/v1", "XR").WithPipelineMode().
			WithPipelineStep("step-old", "function-other", nil).Build(),
		"test-comp-rev1": tu.NewComposition("test-comp").WithCompositeTypeRef("example.org/v1", "XR").WithPipelineMode().
			WithPipelineStep("step-old", "function-a", nil).Build(),
	}

	client := tu.NewMockCompositionClient().
		WithSuccessfulCompositionFetch(cliComp.Build()).
		WithFindMatchingComposition(func(_ context.Context, res *un.Unstructured) (types.ResolvedComposition, error) {
			name, _, _ := un.NestedString(res.Object, "spec", "compositionRevisionRef", "name")
			return types.ResolvedComposition{Composition: revisions[name], RevisionName: name}, nil
		}).
		Build()

	proc := newCompProcessorForTest(t, client, false)
	WithChangedFunctions("function-a")(&proc.config)

	rendered := map[string]string{}
	proc.xrProc = &tu.MockDiffProcessor{
		// The claim's effective composite is its backing XR with the claim's revision synced in.
		ResolveCompositeFn: func(_ context.Context, res *un.Unstructured) (*un.Unstructured, error) {
			if res.GetKind() != "Claim" {
				return res, nil
			}

			synced := backing.DeepCopy()
			_ = un.SetNestedField(synced.Object, "test-comp-rev0", "spec", "compositionRevisionRef", "name")

			return synced, nil
		},
		DiffSingleResourceFn: func(ctx context.Context, xr *un.Unstructured, provider types.CompositionProvider) (map[objref.Ref]*dt.ResourceDiff, types.RenderedResources, error) {
			resolved, err := provider(ctx, xr)
			if err != nil {
				return nil, types.RenderedResources{}, err
			}

			rendered[xr.GetName()] = resolved.RevisionName

			return map[objref.Ref]*dt.ResourceDiff{}, types.RenderedResources{}, nil
		},
	}

	comp := cliComp.BuildAsUnstructured()
	got, _, err := proc.processSingleComposition(t.Context(), comp, []*un.Unstructured{claim, backing}, nil, false, proc.runCompositions(t.Context(), []*un.Unstructured{comp}))
	if err != nil {
		t.Fatalf("processSingleComposition: %v", err)
	}

	type entry struct {
		Name             string
		Status           dt.XRStatus
		FilterReason     dt.FilterReason
		RenderedRevision string
	}

	gotImpacts := make([]entry, 0, len(got.ImpactAnalysis))
	for _, i := range got.ImpactAnalysis {
		gotImpacts = append(gotImpacts, entry{Name: i.Name, Status: i.Status, FilterReason: i.FilterReason, RenderedRevision: i.RenderedRevision})
	}

	wantImpacts := []entry{
		{Name: "my-claim", Status: dt.XRStatusFiltered, FilterReason: dt.FilterReasonManualPolicy},
		{Name: "my-claim-xyz", Status: dt.XRStatusUnchanged, RenderedRevision: "test-comp-rev1"},
	}

	if diff := gcmp.Diff(wantImpacts, gotImpacts); diff != "" {
		t.Errorf("ImpactAnalysis: -want, +got:\n%s", diff)
	}

	if diff := gcmp.Diff(map[string]string{"my-claim-xyz": "test-comp-rev1"}, rendered); diff != "" {
		t.Errorf("rendered (name -> revision): -want, +got:\n%s", diff)
	}

	if got.AffectedResources.Total != 2 || got.AffectedResources.FilteredByPolicy != 1 {
		t.Errorf("AffectedResources: want Total 2 and FilteredByPolicy 1, got %+v", got.AffectedResources)
	}
}

func TestCallsChangedFunction(t *testing.T) {
	steps := []apiextensionsv1.PipelineStep{
		{Step: "a", FunctionRef: &apiextensionsv1.FunctionReference{Name: "fn-a"}},
		{Step: "b", FunctionRef: &apiextensionsv1.FunctionReference{Name: "fn-b"}},
	}

	tests := map[string]struct {
		steps   []apiextensionsv1.PipelineStep
		changed sets.Set[string]
		want    bool
	}{
		"Match":         {steps: steps, changed: sets.New("fn-b"), want: true},
		"NoMatch":       {steps: steps, changed: sets.New("fn-c"), want: false},
		"EmptyPipeline": {steps: nil, changed: sets.New("fn-a"), want: false},
		"NilSet":        {steps: steps, changed: nil, want: false},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			if got := callsChangedFunction(tt.steps, tt.changed); got != tt.want {
				t.Errorf("callsChangedFunction() = %v, want %v", got, tt.want)
			}
		})
	}
}

// typedComposition converts u to a typed Composition, failing the test if it cannot.
func typedComposition(t *testing.T, u *un.Unstructured) *apiextensionsv1.Composition {
	t.Helper()

	comp := &apiextensionsv1.Composition{}
	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(u.Object, comp); err != nil {
		t.Fatalf("cannot convert composition to typed: %v", err)
	}

	return comp
}

// TestDefaultCompDiffProcessor_DiffComposition_RenderOverlaps covers the render-overlap check in
// Composition mode: composites that render one resource differently fail the run, as inputs do in xr
// mode, while one an in-scope composite composes, or a claim's backing XR, is left out of it.
func TestDefaultCompDiffProcessor_DiffComposition_RenderOverlaps(t *testing.T) {
	shared := func(v string) *dt.ResourceDiff {
		obj := tu.NewResource("example.org/v1", "Bucket", "shared").WithSpecField("v", v).Build()
		return &dt.ResourceDiff{
			GroupVersionKind: obj.GroupVersionKind(), Name: "shared", DiffType: dt.DiffTypeAdded,
			Desired: dt.ResourceViews{Raw: obj, Clean: obj},
		}
	}
	xr := func(name string) *un.Unstructured {
		return tu.NewResource("example.org/v1", "XResource", name).WithNamespace("default").Build()
	}
	self := func(res *un.Unstructured) *dt.ResourceDiff {
		return &dt.ResourceDiff{
			GroupVersionKind: res.GroupVersionKind(), Namespace: res.GetNamespace(), Name: res.GetName(), DiffType: dt.DiffTypeEqual,
			Current: dt.ResourceViews{Raw: res, Clean: res}, Desired: dt.ResourceViews{Raw: res, Clean: res},
		}
	}
	// owned is the shared resource as composite owner renders it: controlled by owner, with diff type typ.
	owned := func(owner string, typ dt.DiffType) *dt.ResourceDiff {
		obj := tu.NewResource("example.org/v1", "Bucket", "shared").WithSpecField("v", "1").
			WithControllerReference("XResource", owner, "example.org/v1", "uid-"+owner).Build()
		clean := obj.DeepCopy()
		clean.SetOwnerReferences(nil)

		return &dt.ResourceDiff{
			GroupVersionKind: obj.GroupVersionKind(), Name: "shared", DiffType: typ,
			Current: dt.ResourceViews{Raw: obj, Clean: clean}, Desired: dt.ResourceViews{Raw: obj, Clean: clean},
		}
	}
	contended := `resource "example.org/v1/Bucket//shared" would be controlled by more than one XR (XResource/a, XResource/b)`
	child := tu.NewResource("example.org/v1", "XResource", "child").WithNamespace("default").ControlledBy(xr("parent")).Build()
	claim := tu.NewResource("example.org/v1", "Resource", "claim").WithNamespace("default").Build()
	backing := tu.NewResource("example.org/v1", "XResource", "claim-xyz").WithNamespace("default").
		WithSpecField("claimRef", map[string]any{"apiVersion": "example.org/v1", "kind": "Resource", "name": "claim", "namespace": "default"}).Build()
	// nestedUnderClaim is composed by backing, so it carries the claim labels Crossplane copies down.
	nestedUnderClaim := tu.NewResource("example.org/v1", "XResource", "nested").WithNamespace("default").ControlledBy(backing).
		WithLabels(map[string]string{LabelClaimName: "claim", LabelClaimNamespace: "default"}).Build()

	cases := map[string]struct {
		reason string
		xrs    []*un.Unstructured
		// renders maps each composite's name to what its render produces besides its own self-diff.
		renders map[string][]*dt.ResourceDiff
		// unchanged maps each composite's name to the unchanged renderings its diffs leave out.
		unchanged    map[string][]*dt.ResourceDiff
		wantErr      string
		wantRendered []string
	}{
		"DifferingRenderingsFail": {
			reason:       "Two composites rendering one resource differently fail the run with the engine's overlap error.",
			xrs:          []*un.Unstructured{xr("a"), xr("b")},
			renders:      map[string][]*dt.ResourceDiff{"a": {shared("1")}, "b": {shared("2")}},
			wantErr:      `inputs XResource/a, XResource/b both produce resource "example.org/v1/Bucket//shared", but differently`,
			wantRendered: []string{"a", "b"},
		},
		"IdenticalRenderingsPass": {
			reason:       "One change two composites reach identically is merged, not reported.",
			xrs:          []*un.Unstructured{xr("a"), xr("b")},
			renders:      map[string][]*dt.ResourceDiff{"a": {shared("1")}, "b": {shared("1")}},
			wantRendered: []string{"a", "b"},
		},
		"UnchangedRenderingContendsWithPlans": {
			reason:       "Two composites controlling one resource contend even when one leaves it unchanged; with plans its equal diff is kept.",
			xrs:          []*un.Unstructured{xr("a"), xr("b")},
			renders:      map[string][]*dt.ResourceDiff{"a": {owned("a", dt.DiffTypeEqual)}, "b": {owned("b", dt.DiffTypeModified)}},
			wantErr:      contended,
			wantRendered: []string{"a", "b"},
		},
		"UnchangedRenderingContendsWithSkipPlan": {
			reason:       "Without plans the unchanged rendering is left out of the diffs, but still reaches the check.",
			xrs:          []*un.Unstructured{xr("a"), xr("b")},
			renders:      map[string][]*dt.ResourceDiff{"b": {owned("b", dt.DiffTypeModified)}},
			unchanged:    map[string][]*dt.ResourceDiff{"a": {owned("a", dt.DiffTypeEqual)}},
			wantErr:      contended,
			wantRendered: []string{"a", "b"},
		},
		"NestedCompositeExcluded": {
			reason:       "A composite another in-scope composite controls is still rendered but left out of the check: the parent's rendering wins.",
			xrs:          []*un.Unstructured{xr("parent"), child},
			renders:      map[string][]*dt.ResourceDiff{"parent": {shared("1")}, "child": {shared("2")}},
			wantRendered: []string{"parent", "child"},
		},
		"ReachingAnotherCompositeIsNotControllingIt": {
			reason:       "Only a controller reference makes a composite nested; another composite's diffs reaching it do not.",
			xrs:          []*un.Unstructured{xr("parent"), xr("child")},
			renders:      map[string][]*dt.ResourceDiff{"parent": {self(xr("child")), shared("1")}, "child": {shared("2")}},
			wantErr:      `inputs XResource/parent, XResource/child both produce resource "example.org/v1/Bucket//shared", but differently`,
			wantRendered: []string{"parent", "child"},
		},
		"ClaimedXRNotRendered": {
			reason:       "A claim's backing XR found with it is dropped before rendering, so its stale rendering raises nothing.",
			xrs:          []*un.Unstructured{claim, backing},
			renders:      map[string][]*dt.ResourceDiff{"claim": {shared("1")}, "claim-xyz": {shared("2")}},
			wantRendered: []string{"claim"},
		},
		"NestedXRUnderKeptClaimExcluded": {
			reason:       "A nested XR under a kept claim carries the claim labels, so it is dropped with the backing XR and raises nothing.",
			xrs:          []*un.Unstructured{claim, backing, nestedUnderClaim},
			renders:      map[string][]*dt.ResourceDiff{"claim": {shared("1")}, "nested": {shared("2")}},
			wantRendered: []string{"claim"},
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			comp := tu.NewComposition("test-composition").WithCompositeTypeRef("example.org/v1", "XResource").WithPipelineMode().Build()

			var rendered []string

			proc := NewCompDiffProcessor(&tu.MockDiffProcessor{
				DiffSingleResourceFn: func(_ context.Context, res *un.Unstructured, _ types.CompositionProvider) (map[objref.Ref]*dt.ResourceDiff, types.RenderedResources, error) {
					rendered = append(rendered, res.GetName())
					out := map[objref.Ref]*dt.ResourceDiff{}
					for _, d := range append([]*dt.ResourceDiff{self(res)}, tc.renders[res.GetName()]...) {
						out[d.Ref] = d
					}
					var unchanged types.RenderedResources
					for _, d := range tc.unchanged[res.GetName()] {
						unchanged.AddUnchanged(d.Ref, d)
					}
					return out, unchanged, nil
				},
			}, tu.NewMockCompositionClient().
				WithSuccessfulCompositionFetch(comp).
				WithResourcesForComposition("test-composition", "default", tc.xrs).
				Build(), tu.NewMockDefinitionClient().WithV2XRDForXR().Build(), WithLogger(tu.TestLogger(t, false)))

			// The input differs from the cluster's composition (the label), so impact analysis runs.
			out, err := proc.DiffComposition(t.Context(), []*un.Unstructured{
				tu.NewComposition("test-composition").WithCompositeTypeRef("example.org/v1", "XResource").WithPipelineMode().
					WithLabels(map[string]string{"version": "2"}).BuildAsUnstructured(),
			}, "default", nil)

			if diff := gcmp.Diff(tc.wantRendered, rendered); diff != "" {
				t.Errorf("%s\nrendered composites: -want, +got:\n%s", tc.reason, diff)
			}

			if tc.wantErr == "" {
				if err != nil {
					t.Errorf("%s\nDiffComposition(...): want no error, got %v", tc.reason, err)
				}

				return
			}

			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("%s\nDiffComposition(...): want error containing %q, got %v", tc.reason, tc.wantErr, err)
			}

			if out == nil || len(out.Errors) != 1 || out.Errors[0].ResourceID != "" || !strings.Contains(out.Errors[0].Message, tc.wantErr) {
				t.Errorf("%s\nDiffComposition(...): want one run-level report error containing %q, got %+v", tc.reason, tc.wantErr, out)
			}

			if code := DetermineExitCode(err, true, false); code != ExitCodeToolError {
				t.Errorf("%s\nDetermineExitCode(...) = %d, want %d", tc.reason, code, ExitCodeToolError)
			}
		})
	}
}

func TestDefaultCompDiffProcessor_DiffComposition_Health(t *testing.T) {
	xr := func(name string) *un.Unstructured {
		return tu.NewResource("example.org/v1", "XResource", name).WithNamespace("default").Build()
	}
	bucket := tu.NewResource("example.org/v1", "Bucket", "bucket").WithCondition("Synced", "False", "ApplyFailed").Build()
	failing := &health.Health{State: health.Failing, Synced: &health.Condition{Status: corev1.ConditionFalse, Reason: "ApplyFailed"}}
	live := dt.CompositeHealth{
		XR:       &health.Health{State: health.Healthy},
		Composed: []dt.ResourceHealth{{APIVersion: "example.org/v1", Kind: "Bucket", Name: "bucket", Health: failing}},
	}

	type want struct {
		status dt.XRStatus
		health dt.CompositeHealth
	}
	type args struct {
		// changed makes the render produce a change; renderErr makes it fail.
		changed   bool
		renderErr error
	}
	cases := map[string]struct {
		reason string
		args   args
		want   want
	}{
		"Changed": {
			reason: "A changed composite carries the health its render read.",
			args:   args{changed: true},
			want:   want{status: dt.XRStatusChanged, health: live},
		},
		"Unchanged": {
			reason: "An unchanged composite carries its health too: being unchanged does not make it healthy.",
			want:   want{status: dt.XRStatusUnchanged, health: live},
		},
		"Errored": {
			reason: "A composite whose render failed carries no health.",
			args:   args{renderErr: errors.New("render failed")},
			want:   want{status: dt.XRStatusError},
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			comp := tu.NewComposition("test-composition").WithCompositeTypeRef("example.org/v1", "XResource").WithPipelineMode().Build()

			proc := NewCompDiffProcessor(&tu.MockDiffProcessor{
				DiffSingleResourceFn: func(_ context.Context, res *un.Unstructured, _ types.CompositionProvider) (map[objref.Ref]*dt.ResourceDiff, types.RenderedResources, error) {
					if tc.args.renderErr != nil {
						return nil, types.RenderedResources{}, tc.args.renderErr
					}
					var rendered types.RenderedResources
					rendered.SetComposite(res)
					rendered.AddObserved(bucket)
					diffs := map[objref.Ref]*dt.ResourceDiff{}
					if tc.args.changed {
						d := &dt.ResourceDiff{GroupVersionKind: bucket.GroupVersionKind(), Name: "bucket", DiffType: dt.DiffTypeModified, Current: dt.ResourceViews{Raw: bucket}, Desired: dt.ResourceViews{Raw: bucket}}
						diffs[d.Ref] = d
					}
					return diffs, rendered, nil
				},
			}, tu.NewMockCompositionClient().
				WithSuccessfulCompositionFetch(comp).
				WithResourcesForComposition("test-composition", "default", []*un.Unstructured{xr("a")}).
				Build(), tu.NewMockDefinitionClient().WithV2XRDForXR().Build(), WithLogger(tu.TestLogger(t, false)))

			// The input differs from the cluster's composition (the label), so impact analysis runs.
			out, _ := proc.DiffComposition(t.Context(), []*un.Unstructured{
				tu.NewComposition("test-composition").WithCompositeTypeRef("example.org/v1", "XResource").WithPipelineMode().
					WithLabels(map[string]string{"version": "2"}).BuildAsUnstructured(),
			}, "default", nil)
			if out == nil || len(out.Compositions) != 1 || len(out.Compositions[0].ImpactAnalysis) != 1 {
				t.Fatalf("%s\nDiffComposition(...): want one composition with one impact, got %+v", tc.reason, out)
			}

			impact := out.Compositions[0].ImpactAnalysis[0]
			if diff := gcmp.Diff(tc.want, want{status: impact.Status, health: impact.Health}, gcmp.AllowUnexported(want{})); diff != "" {
				t.Errorf("%s\nImpactAnalysis[0]: -want, +got:\n%s", tc.reason, diff)
			}
		})
	}
}

// TestDefaultCompDiffProcessor_collectXRDiffs_ReportsProgress pins the
// (done, total, detail) sequence collectXRDiffs reports while walking the
// composites of one composition: zero-based position before each diff, the
// full count, and the composite's diff key prefixed with the composition
// being processed.
func TestDefaultCompDiffProcessor_collectXRDiffs_ReportsProgress(t *testing.T) {
	a := tu.NewResource("example.org/v1", "XResource", "a").Build()
	b := tu.NewResource("example.org/v1", "XResource", "b").Build()

	type report struct {
		done, total int
		detail      string
	}
	var got []report
	progress := NewProgress()
	progress.SetReporter(func(done, total int, detail string) {
		got = append(got, report{done: done, total: total, detail: detail})
	})

	processor := &DefaultCompDiffProcessor{
		definitionClient: tu.NewMockDefinitionClient().WithV2XRDForXR().Build(),
		xrProc: &tu.MockDiffProcessor{
			DiffSingleResourceFn: func(_ context.Context, xr *un.Unstructured, _ types.CompositionProvider) (map[objref.Ref]*dt.ResourceDiff, types.RenderedResources, error) {
				return map[objref.Ref]*dt.ResourceDiff{objref.FromUnstructured(xr): {Name: xr.GetName(), DiffType: dt.DiffTypeAdded}}, types.RenderedResources{}, nil
			},
		},
		config: ProcessorConfig{
			Logger:   tu.TestLogger(t, false),
			Progress: progress,
		},
	}

	comp := tu.NewComposition("my-comp").WithCompositeTypeRef("example.org/v1", "XResource").WithPipelineMode().Build()
	processor.collectXRDiffs(t.Context(), []*un.Unstructured{a, b}, comp, "", nil, nil, nil, nil)

	want := []report{
		{done: 0, total: 2, detail: "my-comp: example.org/v1/XResource//a"},
		{done: 1, total: 2, detail: "my-comp: example.org/v1/XResource//b"},
	}
	if diff := gcmp.Diff(want, got, gcmp.AllowUnexported(report{})); diff != "" {
		t.Errorf("collectXRDiffs(): progress reports -want, +got:\n%s", diff)
	}
}

// TestDefaultCompDiffProcessor_DiffComposition_SuppliedComposites covers WithSuppliedComposites:
// supplied composites render alongside the discovered or scoped set, once per identity, with the
// supplied object winning.
var errListForbidden = errors.New("cannot list composites: forbidden")

func TestDefaultCompDiffProcessor_DiffComposition_SuppliedComposites(t *testing.T) {
	newComp := func(name string) *tu.CompositionBuilder {
		return tu.NewComposition(name).WithCompositeTypeRef("example.org/v1", "XR").WithPipelineMode()
	}
	comp := newComp("test-comp").BuildAsUnstructured()
	other := newComp("other-comp").BuildAsUnstructured()
	// third is a Composition of another composite type, XC.
	third := tu.NewComposition("third-comp").WithCompositeTypeRef("example.org/v1", "XC").WithPipelineMode().BuildAsUnstructured()
	// claimLabelled is an XC carrying the claim-name labels of the claim, as Crossplane stamps them on
	// every resource composed under it.
	claimLabelled := func(name string) *un.Unstructured {
		return tu.NewResource("example.org/v1", "XC", name).InNamespace("ns").
			WithLabels(map[string]string{LabelClaimName: "claim", LabelClaimNamespace: "ns"}).
			WithSpecField("marker", "cluster").Build()
	}

	xrB := func(name, marker string) *tu.ResourceBuilder {
		return tu.NewResource("example.org/v1", "XR", name).
			InNamespace("ns").
			WithSpecField("compositionRef", map[string]any{"name": "test-comp"}).
			WithSpecField("marker", marker)
	}
	xr := func(name, marker string) *un.Unstructured { return xrB(name, marker).Build() }
	claim := func() *un.Unstructured {
		return tu.NewResource("example.org/v1", "Claim", "claim").InNamespace("ns").WithSpecField("marker", "file").Build()
	}
	// found discovers copies of the given composites under every Composition, fresh on each call.
	found := func(xrs ...*un.Unstructured) func(context.Context, *un.Unstructured, types.FindCompositesOptions) ([]*un.Unstructured, error) {
		return func(context.Context, *un.Unstructured, types.FindCompositesOptions) ([]*un.Unstructured, error) {
			if len(xrs) == 0 {
				return nil, nil
			}
			out := make([]*un.Unstructured, len(xrs))
			for i, u := range xrs {
				out[i] = u.DeepCopy()
			}
			return out, nil
		}
	}
	// self returns the composite itself, as the cluster's copy or the effective composite.
	self := func(_ context.Context, u *un.Unstructured) (*un.Unstructured, error) { return u, nil }

	manual := func(u *un.Unstructured) *un.Unstructured {
		_ = un.SetNestedField(u.Object, "Manual", "spec", "crossplane", "compositionUpdatePolicy")
		return u
	}

	pinned := func(u *un.Unstructured) *un.Unstructured {
		_ = un.SetNestedField(u.Object, "test-comp-abc1234", "spec", "crossplane", "compositionRevisionRef", "name")
		return u
	}

	// legacyManual sets Manual at spec, where a claim and its backing XR hold it: the XRD CRD allows
	// claimNames only on a LegacyCluster XRD, whose composites use the legacy paths.
	legacyManual := func(u *un.Unstructured) *un.Unstructured {
		_ = un.SetNestedField(u.Object, "Manual", "spec", "compositionUpdatePolicy")
		return u
	}

	// legacyPinned is legacyManual pinned to a revision at spec.
	legacyPinned := func(u *un.Unstructured) *un.Unstructured {
		_ = un.SetNestedField(legacyManual(u).Object, "test-comp-abc1234", "spec", "compositionRevisionRef", "name")
		return u
	}

	notFound := func(context.Context, *un.Unstructured, types.FindCompositesOptions) ([]*un.Unstructured, error) {
		return nil, apierrors.NewNotFound(schema.GroupResource{Group: "apiextensions.crossplane.io", Resource: "compositions"}, "test-comp")
	}

	const predicted = "<predicted>"

	// failFirstResolve fails the first resolve, the classify one, transiently; later ones succeed.
	failFirstResolve := func() func(context.Context, *un.Unstructured) (*un.Unstructured, error) {
		calls := 0
		return func(_ context.Context, u *un.Unstructured) (*un.Unstructured, error) {
			calls++
			if calls == 1 {
				return nil, errors.New("timeout")
			}
			return u, nil
		}
	}

	type args struct {
		find      func(context.Context, *un.Unstructured, types.FindCompositesOptions) ([]*un.Unstructured, error)
		resources []k8stypes.NamespacedName
		supplied  map[string][]*un.Unstructured
		// comps are the run's Compositions; test-comp alone when empty.
		comps []*un.Unstructured
		// cluster are the cluster's Compositions; a run Composition the cluster lacks is net-new.
		cluster []*apiextensionsv1.Composition
		// clusterComposite is the cluster's copy of a composite; it has none when nil.
		clusterComposite func(context.Context, *un.Unstructured) (*un.Unstructured, error)
		// resolve is a composite's effective composite; the composite itself when nil.
		resolve func(context.Context, *un.Unstructured) (*un.Unstructured, error)
		// xrTimeout is the per-composite budget; none when zero.
		xrTimeout time.Duration
	}

	type want struct {
		rendered []string // name/marker of every rendered composite, in order
		// repointed is each Composition's RevisionImpact.RepointedComposites; unchecked when nil.
		repointed map[string]int
		// supplied names each composite whose impact is marked Supplied, by Composition; unchecked when nil.
		supplied map[string][]string
		// skipped is each Composition's ImpactAnalysisSkipped; unchecked when nil.
		skipped map[string]bool
		// revisions is the revision name each rendered composite was given, by name, where predicted
		// stands for the Composition's PredictedRevisionName; unchecked when nil.
		revisions map[string]string
		// errored names each composite whose impact is an error; unchecked when nil.
		errored []string
		// healthy names each composite whose impact carries its live health; unchecked when nil.
		healthy []string
		// err is the error DiffComposition returns, matched with errors.Is; none when nil.
		err error
	}

	cases := map[string]struct {
		reason string
		args   args
		want   want
	}{
		"NoneSuppliedUnchanged": {
			reason: "Without supplied composites only the discovered ones render.",
			args: args{
				find: found(xr("live", "cluster")),
			},
			want: want{rendered: []string{"live/cluster"}},
		},
		"NetNewCompositionRendersSupplied": {
			reason: "A net-new Composition (NotFound) renders the supplied composite.",
			args: args{
				find:     notFound,
				supplied: map[string][]*un.Unstructured{"test-comp": {xr("new", "file")}},
			},
			want: want{rendered: []string{"new/file"}},
		},
		"SuppliedForOtherCompositionIgnored": {
			reason: "Supplied composites render only against the Composition they are keyed by.",
			args: args{
				find:     notFound,
				supplied: map[string][]*un.Unstructured{"other-comp": {xr("new", "file")}},
			},
			want: want{rendered: nil},
		},
		"DedupeAgainstDiscoveredKeepsSupplied": {
			reason: "A supplied composite with a discovered one's identity replaces it and renders once.",
			args: args{
				find:     found(xr("a", "cluster"), xr("b", "cluster")),
				supplied: map[string][]*un.Unstructured{"test-comp": {xr("a", "file"), xr("c", "file")}},
			},
			want: want{rendered: []string{"a/file", "b/cluster", "c/file"}},
		},
		"SuppliedClaimReplacesBoundXR": {
			reason: "A supplied claim renders once, through its backing XR: the discovered XR bound to it by spec.claimRef is not rendered too.",
			args: args{
				find: func(context.Context, *un.Unstructured, types.FindCompositesOptions) ([]*un.Unstructured, error) {
					bound := xr("backing", "cluster")
					_ = un.SetNestedStringMap(bound.Object, map[string]string{"apiVersion": "example.org/v1", "kind": "Claim", "namespace": "ns", "name": "claim"}, "spec", "claimRef")
					return []*un.Unstructured{bound, xr("other", "cluster")}, nil
				},
				supplied: map[string][]*un.Unstructured{"test-comp": {claim()}},
			},
			want: want{rendered: []string{"other/cluster", "claim/file"}},
		},
		"SuppliedClaimMovedDropsBoundXRUnderOldComposition": {
			reason: "A supplied claim assigned to another Composition renders once there: its backing XR, bound by spec.claimRef and discovered under the old Composition, is not rendered too.",
			args: args{
				find: func(_ context.Context, c *un.Unstructured, _ types.FindCompositesOptions) ([]*un.Unstructured, error) {
					if c.GetName() != "test-comp" {
						return nil, nil
					}
					bound := xr("backing", "cluster")
					_ = un.SetNestedStringMap(bound.Object, map[string]string{"apiVersion": "example.org/v1", "kind": "Claim", "namespace": "ns", "name": "claim"}, "spec", "claimRef")
					return []*un.Unstructured{bound, xr("other", "cluster")}, nil
				},
				supplied: map[string][]*un.Unstructured{"other-comp": {claim()}},
				comps:    []*un.Unstructured{comp, other},
			},
			want: want{rendered: []string{"other/cluster", "claim/file"}},
		},
		"SuppliedClaimMovedKeepsLabelledNestedXR": {
			reason: "A supplied claim moved to another Composition drops only its backing XR: a nested XR of another type, carrying the claim's labels under its own Composition, still renders there.",
			args: args{
				find: func(_ context.Context, c *un.Unstructured, _ types.FindCompositesOptions) ([]*un.Unstructured, error) {
					if c.GetName() == "third-comp" {
						return []*un.Unstructured{claimLabelled("nested")}, nil
					}
					return nil, nil
				},
				supplied: map[string][]*un.Unstructured{"other-comp": {claim()}},
				comps:    []*un.Unstructured{comp, other, third},
			},
			want: want{rendered: []string{"claim/file", "nested/cluster"}},
		},
		"SuppliedClaimInOwnCompositionDropsNothingElsewhere": {
			reason: "A claim supplied to the Composition its backing XR is discovered under drops nothing under other Compositions.",
			args: args{
				find: func(_ context.Context, c *un.Unstructured, _ types.FindCompositesOptions) ([]*un.Unstructured, error) {
					if c.GetName() == "third-comp" {
						return []*un.Unstructured{claimLabelled("nested")}, nil
					}
					bound := xr("backing", "cluster")
					_ = un.SetNestedStringMap(bound.Object, map[string]string{"apiVersion": "example.org/v1", "kind": "Claim", "namespace": "ns", "name": "claim"}, "spec", "claimRef")
					return []*un.Unstructured{bound}, nil
				},
				supplied: map[string][]*un.Unstructured{"test-comp": {claim()}},
				comps:    []*un.Unstructured{comp, third},
			},
			want: want{rendered: []string{"claim/file", "nested/cluster"}},
		},
		"SuppliedClaimMovedKeepsXRBoundToOtherClaimKind": {
			reason: "An XR of another type bound to a claim of another kind with the supplied claim's name and namespace is not the supplied claim's backing XR, so it is kept.",
			args: args{
				find: func(_ context.Context, c *un.Unstructured, _ types.FindCompositesOptions) ([]*un.Unstructured, error) {
					if c.GetName() != "third-comp" {
						return nil, nil
					}
					bound := claimLabelled("unrelated")
					_ = un.SetNestedStringMap(bound.Object, map[string]string{"apiVersion": "example.org/v1", "kind": "OtherClaim", "namespace": "ns", "name": "claim"}, "spec", "claimRef")
					return []*un.Unstructured{bound}, nil
				},
				supplied: map[string][]*un.Unstructured{"other-comp": {claim()}},
				comps:    []*un.Unstructured{comp, other, third},
			},
			want: want{rendered: []string{"claim/file", "unrelated/cluster"}},
		},
		"UnionWithScopedRefs": {
			reason: "Supplied composites are added to the --resource scoped set.",
			args: args{
				find:      found(xr("scoped", "cluster")),
				resources: []k8stypes.NamespacedName{{Namespace: "ns", Name: "scoped"}},
				supplied:  map[string][]*un.Unstructured{"test-comp": {xr("new", "file")}},
			},
			want: want{rendered: []string{"scoped/cluster", "new/file"}},
		},
		"NetNewSuppliedDoesNotRepoint": {
			reason: "A supplied composite the cluster lacks is marked Supplied and not counted as re-pointing.",
			args: args{
				find:     notFound,
				supplied: map[string][]*un.Unstructured{"test-comp": {xr("new", "file")}},
			},
			want: want{rendered: []string{"new/file"}, repointed: map[string]int{"test-comp": 0}, supplied: map[string][]string{"test-comp": {"new"}}},
		},
		"ReplacingSuppliedRepoints": {
			reason: "A supplied composite that replaces a live one re-points, and is marked Supplied.",
			args: args{
				find:     found(xr("a", "cluster")),
				supplied: map[string][]*un.Unstructured{"test-comp": {xr("a", "file"), xr("c", "file")}},
			},
			want: want{rendered: []string{"a/file", "c/file"}, repointed: map[string]int{"test-comp": 1}, supplied: map[string][]string{"test-comp": {"a", "c"}}},
		},
		"UnchangedCompositionRendersSupplied": {
			reason: "A Composition identical to the cluster's skips its discovered composites but still renders a supplied one.",
			args: args{
				find:     found(xr("live", "cluster")),
				supplied: map[string][]*un.Unstructured{"test-comp": {xr("new", "file")}},
				cluster:  []*apiextensionsv1.Composition{newComp("test-comp").Build()},
			},
			want: want{rendered: []string{"new/file"}, supplied: map[string][]string{"test-comp": {"new"}}, skipped: map[string]bool{"test-comp": true}},
		},
		"SuppliedUnderOtherCompositionRendersOnce": {
			reason: "A live composite discovered under one Composition but supplied under another renders once, under the one it is supplied to.",
			args: args{
				find: func(_ context.Context, c *un.Unstructured, _ types.FindCompositesOptions) ([]*un.Unstructured, error) {
					if c.GetName() == "test-comp" {
						return []*un.Unstructured{xr("x", "cluster")}, nil
					}
					return nil, nil
				},
				supplied: map[string][]*un.Unstructured{"other-comp": {xr("x", "file")}},
				comps:    []*un.Unstructured{comp, other},
			},
			want: want{rendered: []string{"x/file"}, repointed: map[string]int{"test-comp": 0, "other-comp": 1}, supplied: map[string][]string{"other-comp": {"x"}}},
		},
		"NetNewManualSuppliedRenders": {
			reason: "A supplied Manual composite the cluster lacks takes the latest revision on creation, so it is rendered, not deferred.",
			args: args{
				find:     notFound,
				supplied: map[string][]*un.Unstructured{"test-comp": {manual(xr("new", "file"))}},
			},
			want: want{rendered: []string{"new/file"}, repointed: map[string]int{"test-comp": 0}, supplied: map[string][]string{"test-comp": {"new"}}},
		},
		"ScopedOutLiveManualDeferred": {
			reason: "A live Manual composite pinned to a revision that --resource leaves out is still live, so its supplied counterpart stays pinned and is deferred.",
			args: args{
				find:      found(xr("db", "cluster")),
				resources: []k8stypes.NamespacedName{{Namespace: "ns", Name: "db"}},
				supplied:  map[string][]*un.Unstructured{"test-comp": {manual(xr("a", "file"))}},
				clusterComposite: func(_ context.Context, u *un.Unstructured) (*un.Unstructured, error) {
					return pinned(manual(xr(u.GetName(), "cluster"))), nil
				},
				// The effective composite inherits the cluster's ref, which the file does not name.
				resolve: func(_ context.Context, u *un.Unstructured) (*un.Unstructured, error) {
					if u.GetName() != "a" {
						return u, nil
					}
					return pinned(u.DeepCopy()), nil
				},
			},
			want: want{rendered: []string{"db/cluster"}, repointed: map[string]int{"test-comp": 1}, supplied: map[string][]string{"test-comp": {"a"}}},
		},
		"OtherNamespaceLiveRepoints": {
			reason: "A live composite in a namespace discovery did not list re-points, since the cluster has it.",
			args: args{
				find:             found(),
				supplied:         map[string][]*un.Unstructured{"test-comp": {xrB("b", "file").InNamespace("team-b").Build()}},
				clusterComposite: self,
			},
			want: want{rendered: []string{"b/file"}, repointed: map[string]int{"test-comp": 1}, supplied: map[string][]string{"test-comp": {"b"}}},
		},
		"LivenessLookupErrorReported": {
			reason: "A supplied composite whose cluster lookup fails is reported with that error, not treated as net-new.",
			args: args{
				find:     notFound,
				supplied: map[string][]*un.Unstructured{"test-comp": {manual(xr("a", "file"))}},
				clusterComposite: func(context.Context, *un.Unstructured) (*un.Unstructured, error) {
					return nil, errors.New("forbidden")
				},
			},
			want: want{rendered: nil, repointed: map[string]int{"test-comp": 0}, supplied: map[string][]string{"test-comp": {"a"}}, errored: []string{"a"}},
		},
		"GenerateNameOnlySuppliedRenderEach": {
			reason: "Supplied composites with only a generateName are distinct and net-new, so each renders and none is looked up.",
			args: args{
				find: notFound,
				supplied: map[string][]*un.Unstructured{"test-comp": {
					xrB("", "one").WithGenerateName("x-").Build(),
					xrB("", "two").WithGenerateName("x-").Build(),
				}},
				clusterComposite: func(context.Context, *un.Unstructured) (*un.Unstructured, error) {
					return nil, errors.New("unexpected lookup")
				},
			},
			want: want{rendered: []string{"/one", "/two"}, repointed: map[string]int{"test-comp": 0}},
		},
		"GenerateNameOnlySuppliedKeepOwnResults": {
			reason: "Supplied composites with only a generateName each keep their own result: one failing does not fail the other.",
			args: args{
				find: notFound,
				supplied: map[string][]*un.Unstructured{"test-comp": {
					xrB("", "one").WithGenerateName("x-").Build(),
					xrB("", "two").WithGenerateName("x-").Build(),
				}},
				resolve: func(_ context.Context, u *un.Unstructured) (*un.Unstructured, error) {
					if marker, _, _ := un.NestedString(u.Object, "spec", "marker"); marker == "two" {
						return nil, errors.New("boom")
					}
					return u, nil
				},
			},
			want: want{rendered: []string{"/one", "/two"}, errored: []string{""}},
		},
		"NetNewGenerateNameManualPinnedGetsRevision": {
			reason: "A net-new Manual composite with only a generateName and a revision ref adopts the predicted revision, though the render names it first.",
			args: args{
				find:     notFound,
				supplied: map[string][]*un.Unstructured{"test-comp": {pinned(manual(xrB("", "file").WithGenerateName("x-").Build()))}},
				// Like the real renderer, the composite is named before the provider is asked.
				resolve: func(_ context.Context, u *un.Unstructured) (*un.Unstructured, error) {
					if u.GetName() != "" {
						return u, nil
					}
					named := u.DeepCopy()
					named.SetName(dt.SynthesizeGeneratedName(u.GetGenerateName()))
					return named, nil
				},
			},
			want: want{rendered: []string{"/file"}, revisions: map[string]string{"": predicted}},
		},
		"DiscoveryFailureWithSuppliedFailsRun": {
			reason: "A Composition whose discovery fails holding a supplied composite fails the run, though another Composition succeeds, so the preview is not silently omitted.",
			args: args{
				find: func(_ context.Context, c *un.Unstructured, _ types.FindCompositesOptions) ([]*un.Unstructured, error) {
					if c.GetName() == "other-comp" {
						return nil, errListForbidden
					}
					return nil, nil
				},
				supplied: map[string][]*un.Unstructured{"other-comp": {xr("a", "file")}},
				comps:    []*un.Unstructured{comp, other},
			},
			want: want{rendered: nil, err: errListForbidden},
		},
		"DiscoveryFailureWithoutSuppliedKeepsRun": {
			reason: "A Composition whose discovery fails holding no supplied composite is reported under it, and the run still succeeds as before.",
			args: args{
				find: func(_ context.Context, c *un.Unstructured, _ types.FindCompositesOptions) ([]*un.Unstructured, error) {
					if c.GetName() == "other-comp" {
						return nil, errListForbidden
					}
					return nil, nil
				},
				supplied: map[string][]*un.Unstructured{"test-comp": {xr("a", "file")}},
				comps:    []*un.Unstructured{comp, other},
			},
			want: want{rendered: []string{"a/file"}},
		},
		"NetNewManualClaimGetsRevision": {
			reason: "A supplied net-new Manual claim renders through its backing XR with the predicted revision, as it adopts it.",
			args: args{
				find:     notFound,
				supplied: map[string][]*un.Unstructured{"test-comp": {legacyManual(claim())}},
				resolve: func(_ context.Context, u *un.Unstructured) (*un.Unstructured, error) {
					if u.GetKind() != "Claim" {
						return u, nil
					}
					return legacyManual(xr("claim-xyz", "file")), nil
				},
			},
			want: want{rendered: []string{"claim/file"}, revisions: map[string]string{"claim": predicted}},
		},
		"ReplacingSuppliedKeepsLiveHealth": {
			reason: "A supplied composite that replaces a live one carries the live health its render read.",
			args: args{
				find:     found(xr("a", "cluster")),
				supplied: map[string][]*un.Unstructured{"test-comp": {xr("a", "file")}},
			},
			want: want{rendered: []string{"a/file"}, healthy: []string{"a"}},
		},
		"SkippedUnresolvedSuppliedClaimErrors": {
			reason: "Under a skipped analysis, a supplied live Manual claim whose pin cannot be read reports that error, as a discovered one does, rather than rendering when a later resolve succeeds.",
			args: args{
				find:             found(),
				supplied:         map[string][]*un.Unstructured{"test-comp": {legacyManual(claim())}},
				cluster:          []*apiextensionsv1.Composition{newComp("test-comp").Build()},
				clusterComposite: self,
				// The first resolve, the pin lookup, fails transiently; later ones succeed.
				resolve: failFirstResolve(),
			},
			want: want{rendered: nil, skipped: map[string]bool{"test-comp": true}, errored: []string{"claim"}},
		},
		"ReplacingSuppliedOmittingPolicyOverLiveManualDeferred": {
			reason: "A supplied composite naming no update policy over a live Manual pinned one inherits Manual and the pin, as render does, so it is deferred.",
			args: args{
				find:     found(pinned(manual(xr("a", "cluster")))),
				supplied: map[string][]*un.Unstructured{"test-comp": {xr("a", "file")}},
				// The effective composite inherits the cluster's policy and ref, which the file does not name.
				resolve: func(_ context.Context, u *un.Unstructured) (*un.Unstructured, error) {
					return pinned(manual(u.DeepCopy())), nil
				},
			},
			want: want{rendered: nil, repointed: map[string]int{"test-comp": 0}, supplied: map[string][]string{"test-comp": {"a"}}},
		},
		"ReplacingAutomaticSuppliedOverLiveManualRepoints": {
			reason: "A supplied composite setting Automatic over a live Manual pinned one keeps its own policy, as render does, so it re-points.",
			args: args{
				find:     found(pinned(manual(xr("a", "cluster")))),
				supplied: map[string][]*un.Unstructured{"test-comp": {xrB("a", "file").WithNestedField("Automatic", "spec", "crossplane", "compositionUpdatePolicy").Build()}},
				// The file's policy wins; only the ref, which it does not name, is inherited.
				resolve: func(_ context.Context, u *un.Unstructured) (*un.Unstructured, error) {
					return pinned(u.DeepCopy()), nil
				},
			},
			want: want{rendered: []string{"a/file"}, repointed: map[string]int{"test-comp": 1}, supplied: map[string][]string{"test-comp": {"a"}}},
		},
		"ReplacingSuppliedSelectorOverLiveManualUnpinnedRepoints": {
			reason: "A supplied composite naming no policy, with a selector rejecting the new revision, over a live Manual one naming no ref is Manual, so the selector is ignored, as render does, and it re-points.",
			args: args{
				find:     found(manual(xr("a", "cluster"))),
				supplied: map[string][]*un.Unstructured{"test-comp": {xrB("a", "file").WithCompositionRevisionSelector(xp.CrossplaneAPIExtGroupV2, map[string]string{"version": "never"}, nil).Build()}},
				resolve: func(_ context.Context, u *un.Unstructured) (*un.Unstructured, error) {
					return manual(u.DeepCopy()), nil
				},
			},
			want: want{rendered: []string{"a/file"}, repointed: map[string]int{"test-comp": 1}, supplied: map[string][]string{"test-comp": {"a"}}},
		},
		"ReplacingSuppliedClaimOmittingPolicyOverManualPinnedBackingXRDeferred": {
			reason: "A supplied claim naming no policy whose backing XR is Manual and pinned inherits both, as render does, so it is deferred.",
			args: args{
				find:             found(),
				supplied:         map[string][]*un.Unstructured{"test-comp": {claim()}},
				clusterComposite: self,
				resolve: func(_ context.Context, u *un.Unstructured) (*un.Unstructured, error) {
					if u.GetKind() != "Claim" {
						return u, nil
					}
					return legacyPinned(xr("claim-xyz", "file")), nil
				},
			},
			want: want{rendered: nil, repointed: map[string]int{"test-comp": 0}, supplied: map[string][]string{"test-comp": {"claim"}}},
		},
		"ReplacingSuppliedPinnedClaimOverAutomaticBackingXRRepoints": {
			reason: "A supplied Manual claim naming a revision whose backing XR is Automatic has the ref stripped by the claim syncer, so the effective XR is unpinned and re-points.",
			args: args{
				find:             found(),
				supplied:         map[string][]*un.Unstructured{"test-comp": {legacyPinned(claim())}},
				clusterComposite: self,
				// The syncer propagates Manual but not the ref onto an Automatic backing XR.
				resolve: func(_ context.Context, u *un.Unstructured) (*un.Unstructured, error) {
					if u.GetKind() != "Claim" {
						return u, nil
					}
					return legacyManual(xr("claim-xyz", "file")), nil
				},
			},
			want: want{rendered: []string{"claim/file"}, repointed: map[string]int{"test-comp": 1}},
		},
		"ReplacingSuppliedPinnedClaimOverManualBackingXRDeferred": {
			reason: "A supplied Manual claim naming a revision whose backing XR is Manual has the ref propagated, so it stays pinned and is deferred.",
			args: args{
				find:             found(),
				supplied:         map[string][]*un.Unstructured{"test-comp": {legacyPinned(claim())}},
				clusterComposite: self,
				resolve: func(_ context.Context, u *un.Unstructured) (*un.Unstructured, error) {
					if u.GetKind() != "Claim" {
						return u, nil
					}
					return legacyPinned(xr("claim-xyz", "file")), nil
				},
			},
			want: want{rendered: nil, repointed: map[string]int{"test-comp": 0}},
		},
		"UnresolvedSuppliedXRErrors": {
			reason: "A live supplied XR naming no policy whose effective composite cannot be resolved reports that error, is not rendered, and is not counted as re-pointing.",
			args: args{
				find:     found(xr("a", "cluster")),
				supplied: map[string][]*un.Unstructured{"test-comp": {xr("a", "file")}},
				resolve:  failFirstResolve(),
			},
			want: want{rendered: nil, repointed: map[string]int{"test-comp": 0}, errored: []string{"a"}},
		},
		"SkippedUnresolvedSuppliedXRErrors": {
			reason: "Under a skipped analysis, a live supplied XR whose effective composite cannot be resolved reports that error rather than rendering when a later resolve succeeds.",
			args: args{
				find:             found(),
				supplied:         map[string][]*un.Unstructured{"test-comp": {xr("a", "file")}},
				cluster:          []*apiextensionsv1.Composition{newComp("test-comp").Build()},
				clusterComposite: self,
				resolve:          failFirstResolve(),
			},
			want: want{rendered: nil, skipped: map[string]bool{"test-comp": true}, errored: []string{"a"}},
		},
		"LivenessLookupTimesOut": {
			reason: "A supplied composite's cluster lookup runs under its own XRTimeout, so a slow one fails that composite alone.",
			args: args{
				find:      notFound,
				supplied:  map[string][]*un.Unstructured{"test-comp": {xr("a", "file"), xrB("", "new").WithGenerateName("n-").Build()}},
				xrTimeout: 50 * time.Millisecond,
				clusterComposite: func(ctx context.Context, _ *un.Unstructured) (*un.Unstructured, error) {
					select {
					case <-ctx.Done():
						return nil, ctx.Err()
					case <-time.After(5 * time.Second):
						return nil, nil
					}
				},
			},
			want: want{rendered: []string{"/new"}, errored: []string{"a"}},
		},
		"ReplacingSuppliedOverDeletingLiveDropped": {
			reason: "A supplied composite replacing a live one being deleted is on the deletion path, so it is dropped, not rendered.",
			args: args{
				find: func(context.Context, *un.Unstructured, types.FindCompositesOptions) ([]*un.Unstructured, error) {
					live := xr("a", "cluster")
					live.SetDeletionTimestamp(&metav1.Time{Time: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)})
					return []*un.Unstructured{live}, nil
				},
				supplied: map[string][]*un.Unstructured{"test-comp": {xr("a", "file")}},
			},
			want: want{rendered: nil, repointed: map[string]int{"test-comp": 0}, supplied: map[string][]string{"test-comp": {"a"}}},
		},
		"ScopedOutDeletingLiveDropped": {
			reason: "A supplied composite whose live copy, outside discovery, is being deleted is dropped too.",
			args: args{
				find:     found(),
				supplied: map[string][]*un.Unstructured{"test-comp": {xr("a", "file")}},
				clusterComposite: func(_ context.Context, u *un.Unstructured) (*un.Unstructured, error) {
					live := xr(u.GetName(), "cluster")
					live.SetDeletionTimestamp(&metav1.Time{Time: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)})
					return live, nil
				},
			},
			want: want{rendered: nil, repointed: map[string]int{"test-comp": 0}, supplied: map[string][]string{"test-comp": {"a"}}},
		},
		"ReplacingManualSuppliedDeferred": {
			reason: "A supplied Manual composite pinned to a revision that replaces a live one stays pinned, so it is deferred as today.",
			args: args{
				find:     found(pinned(manual(xr("a", "cluster")))),
				supplied: map[string][]*un.Unstructured{"test-comp": {manual(xr("a", "file"))}},
				// The effective composite inherits the cluster's ref, which the file does not name.
				resolve: func(_ context.Context, u *un.Unstructured) (*un.Unstructured, error) {
					return pinned(u.DeepCopy()), nil
				},
			},
			want: want{rendered: nil, repointed: map[string]int{"test-comp": 0}, supplied: map[string][]string{"test-comp": {"a"}}},
		},
	}

	for name, tt := range cases {
		t.Run(name, func(t *testing.T) {
			client := tu.NewMockCompositionClient().
				WithSuccessfulCompositionFetches(tt.args.cluster).
				WithFindComposites(tt.args.find).
				Build()

			comps := tt.args.comps
			if len(comps) == 0 {
				comps = []*un.Unstructured{comp}
			}

			proc := newCompProcessorForTest(t, client, false)
			WithSuppliedComposites(tt.args.supplied)(&proc.config)
			proc.config.XRTimeout = tt.args.xrTimeout

			var got []string

			revisions := map[string]string{}
			resolve := tt.args.resolve
			if resolve == nil {
				resolve = self
			}

			proc.xrProc = &tu.MockDiffProcessor{
				ResolveCompositeFn: resolve,
				ClusterCompositeFn: tt.args.clusterComposite,
				// Like the real one, the provider is handed the effective composite, and the live health is
				// that of the cluster's copy.
				DiffSingleResourceFn: func(ctx context.Context, res *un.Unstructured, provider types.CompositionProvider) (map[objref.Ref]*dt.ResourceDiff, types.RenderedResources, error) {
					marker, _, _ := un.NestedString(res.Object, "spec", "marker")
					got = append(got, res.GetName()+"/"+marker)

					composite, err := resolve(ctx, res)
					if err != nil {
						return nil, types.RenderedResources{}, err
					}

					resolved, err := provider(ctx, composite)
					if err != nil {
						return nil, types.RenderedResources{}, err
					}

					revisions[res.GetName()] = resolved.RevisionName

					var rendered types.RenderedResources
					if marker == "file" && res.GetName() == "a" {
						rendered.SetComposite(xr("a", "cluster"))
					}

					return map[objref.Ref]*dt.ResourceDiff{}, rendered, nil
				},
			}

			out, err := proc.DiffComposition(t.Context(), comps, "ns", tt.args.resources)
			if tt.want.err != nil {
				if !errors.Is(err, tt.want.err) {
					t.Errorf("\n%s\nDiffComposition(...): want error %v, got %v", tt.reason, tt.want.err, err)
				}
			} else if err != nil && tt.want.errored == nil {
				t.Fatalf("\n%s\nDiffComposition(...): unexpected error: %v", tt.reason, err)
			}

			if diff := gcmp.Diff(tt.want.rendered, got); diff != "" {
				t.Errorf("\n%s\nDiffComposition(...): rendered composites -want +got:\n%s", tt.reason, diff)
			}

			repointed, supplied, skipped := map[string]int{}, map[string][]string{}, map[string]bool{}
			var errored, healthy []string
			for _, c := range out.Compositions {
				repointed[c.Name] = c.RevisionImpact.RepointedComposites
				skipped[c.Name] = c.ImpactAnalysisSkipped
				for _, i := range c.ImpactAnalysis {
					if i.Supplied {
						supplied[c.Name] = append(supplied[c.Name], i.Name)
					}
					if i.Status == dt.XRStatusError {
						errored = append(errored, i.Name)
					}
					if i.Health.XR != nil {
						healthy = append(healthy, i.Name)
					}
				}
			}

			if tt.want.revisions != nil {
				want := maps.Clone(tt.want.revisions)
				for name, rev := range want {
					if rev == predicted && len(out.Compositions) > 0 {
						want[name] = out.Compositions[0].RevisionImpact.PredictedRevisionName
					}
				}
				if diff := gcmp.Diff(want, revisions); diff != "" {
					t.Errorf("\n%s\nDiffComposition(...): revision names -want +got:\n%s", tt.reason, diff)
				}
			}

			if tt.want.errored != nil {
				if diff := gcmp.Diff(tt.want.errored, errored); diff != "" {
					t.Errorf("\n%s\nDiffComposition(...): errored composites -want +got:\n%s", tt.reason, diff)
				}
			}

			if tt.want.healthy != nil {
				if diff := gcmp.Diff(tt.want.healthy, healthy); diff != "" {
					t.Errorf("\n%s\nDiffComposition(...): composites with live health -want +got:\n%s", tt.reason, diff)
				}
			}

			if tt.want.repointed != nil {
				if diff := gcmp.Diff(tt.want.repointed, repointed); diff != "" {
					t.Errorf("\n%s\nDiffComposition(...): RepointedComposites -want +got:\n%s", tt.reason, diff)
				}
			}

			if tt.want.supplied != nil {
				if diff := gcmp.Diff(tt.want.supplied, supplied); diff != "" {
					t.Errorf("\n%s\nDiffComposition(...): Supplied composites -want +got:\n%s", tt.reason, diff)
				}
			}

			for name, want := range tt.want.skipped {
				if skipped[name] != want {
					t.Errorf("\n%s\nDiffComposition(...): %s ImpactAnalysisSkipped: want %t, got %t", tt.reason, name, want, skipped[name])
				}
			}
		})
	}
}

func TestDefaultCompDiffProcessor_SuppliedLiveness_Timeout(t *testing.T) {
	errForbidden := errors.New("forbidden")
	slow := func(ctx context.Context, _ *un.Unstructured) (*un.Unstructured, error) {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(5 * time.Second):
			return nil, nil
		}
	}

	type args struct {
		clusterComposite func(context.Context, *un.Unstructured) (*un.Unstructured, error)
	}

	type want struct {
		err error // matched with errors.Is
	}

	cases := map[string]struct {
		reason string
		args   args
		want   want
	}{
		"BudgetExpiredIsTimeout": {
			reason: "A lookup the XRTimeout budget cancels reports a timeout, not only a cancellation.",
			args:   args{clusterComposite: slow},
			want:   want{err: ErrXRTimedOut},
		},
		"OtherErrorKept": {
			reason: "A lookup that fails before the budget runs out keeps its own error.",
			args: args{clusterComposite: func(context.Context, *un.Unstructured) (*un.Unstructured, error) {
				return nil, errForbidden
			}},
			want: want{err: errForbidden},
		},
	}

	for name, tt := range cases {
		t.Run(name, func(t *testing.T) {
			a := tu.NewResource("example.org/v1", "XR", "a").InNamespace("ns").Build()

			proc := newCompProcessorForTest(t, tu.NewMockCompositionClient().Build(), false)
			WithSuppliedComposites(map[string][]*un.Unstructured{"test-comp": {a}})(&proc.config)
			proc.config.XRTimeout = 50 * time.Millisecond
			proc.xrProc = &tu.MockDiffProcessor{ClusterCompositeFn: tt.args.clusterComposite}

			got := proc.suppliedLiveness(t.Context(), nil)[dt.CompositeKeyOf(a)].err
			if !errors.Is(got, tt.want.err) {
				t.Errorf("\n%s\nsuppliedLiveness(...): want error %v, got %v", tt.reason, tt.want.err, got)
			}
		})
	}
}
