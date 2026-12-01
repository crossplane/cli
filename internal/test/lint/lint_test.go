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

package lint

import (
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/spf13/afero"
	"k8s.io/apimachinery/pkg/runtime"

	testv1alpha1 "github.com/crossplane/cli/v2/apis/test/v1alpha1"
	"github.com/crossplane/cli/v2/internal/test/discovery"
	"github.com/crossplane/cli/v2/internal/test/options"
	"github.com/crossplane/cli/v2/internal/test/results"
	"github.com/crossplane/cli/v2/internal/test/testsuite"
)

const header = `apiVersion: test.crossplane.io/v1alpha1
kind: CompositionTest
metadata:
  name: t
spec:
`

const validTest = header + `  tests:
  - name: basic
    inputs:
      xr: {path: xr.yaml}
      composition: {path: comp.yaml}
      functions: {path: fns.yaml}
`

func newFS(t *testing.T, files map[string]string) afero.Fs {
	t.Helper()

	fs := afero.NewMemMapFs()
	for p, c := range files {
		if err := afero.WriteFile(fs, p, []byte(c), 0o600); err != nil {
			t.Fatalf("WriteFile(%s): %v", p, err)
		}
	}

	return fs
}

func TestCheck(t *testing.T) {
	load := func(content string) discovery.Finding {
		t.Helper()

		got, err := discovery.Discover(newFS(t, map[string]string{"/t/a.yaml": content}), []string{"/t/a.yaml"}, options.Options{})
		if err != nil {
			t.Fatalf("Discover(...): %v", err)
		}

		return got.Findings[0]
	}

	cases := map[string]struct {
		finding    discovery.Finding
		wantStatus results.Status
		wantErrs   int
	}{
		"Valid": {
			finding:    load(validTest),
			wantStatus: results.StatusPass(),
		},
		"MissingInputs": {
			finding:    load(header + "  tests:\n  - name: no inputs\n    inputs:\n      xr: {path: xr.yaml}\n"),
			wantStatus: results.StatusFail(),
			wantErrs:   2,
		},
		"EmptyIsANoticeAndStillValid": {
			finding:    load(header + "  tests: []\n"),
			wantStatus: results.StatusWarn(),
		},
		"WrongGroup": {
			finding:    load("apiVersion: acme.example.org/v1\nkind: CompositionTest\nmetadata: {name: t}\nspec: {tests: []}\n"),
			wantStatus: results.StatusWarn(),
		},
		"Unknown": {
			finding:    load("apiVersion: apps/v1\nkind: Deployment\nmetadata: {name: d}\n"),
			wantStatus: results.StatusUnknown(),
		},
		"CannotBeLoaded": {
			finding:    load(header + "  tests: nope\n"),
			wantStatus: results.StatusFail(),
			wantErrs:   1,
		},
		"UnknownFieldsAreOneErrorEach": {
			finding:    load(header + "  tests:\n  - name: a\n    nope: 1\n    inputs:\n      xr: {path: x.yaml}\n      composition: {path: c.yaml}\n      functions: {path: f.yaml}\n      xrdz: {path: x}\n"),
			wantStatus: results.StatusFail(),
			wantErrs:   2,
		},
		"UnknownFieldAndMissingInputAreReportedTogether": {
			finding:    load(header + "  tests:\n  - name: a\n    inputs:\n      xr: {path: x.yaml}\n      xrdz: {path: x}\n"),
			wantStatus: results.StatusFail(),
			wantErrs:   3,
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			result := Check(tc.finding)

			if result.Status() != tc.wantStatus {
				t.Errorf("Check(): status = %v, want %v (%+v)", result.Status(), tc.wantStatus, result)
			}

			if len(result.Errors) != tc.wantErrs {
				t.Errorf("Check(): errors = %v, want %d", result.Errors, tc.wantErrs)
			}
		})
	}
}

func TestCheckStructure(t *testing.T) {
	xr := testv1alpha1.Resource{Path: "xr.yaml"}
	comp := testv1alpha1.Resource{Path: "comp.yaml"}
	inputs := func(fnsPath string) testv1alpha1.CompositionTestInputs {
		return testv1alpha1.CompositionTestInputs{XR: xr, Composition: comp, Functions: testv1alpha1.Resources{Path: fnsPath}}
	}
	suite := func(tests ...testv1alpha1.CompositionTestCase) *testsuite.TestSuite {
		return testsuite.New("/suites/t.yaml", &testv1alpha1.CompositionTest{Spec: testv1alpha1.CompositionTestSpec{Tests: tests}})
	}

	cases := map[string]struct {
		ts          *testsuite.TestSuite
		wantErrs    []string
		wantNotices []string
	}{
		"Valid": {
			ts: suite(testv1alpha1.CompositionTestCase{Name: "a", Inputs: inputs("fns.yaml")}),
		},
		"NoTestCases": {
			ts:          suite(),
			wantNotices: []string{"spec.tests is empty: no test cases defined"},
		},
		"MissingInputsAndNames": {
			ts: suite(
				testv1alpha1.CompositionTestCase{},
				testv1alpha1.CompositionTestCase{Name: "a", Inputs: inputs("fns.yaml")},
			),
			wantErrs: []string{
				"spec.tests[0].name is required",
				"spec.tests[0].inputs.xr is required: set one of .raw or .path",
				"spec.tests[0].inputs.composition is required: set one of .raw or .path",
				"spec.tests[0].inputs.functions is required: set one of .raw or .path",
			},
		},
		"UnsupportedType": {
			ts:       testsuite.New("t.yaml", &runtime.Unknown{}),
			wantErrs: []string{"unsupported test type *runtime.Unknown"},
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			errs, notices := checkStructure(tc.ts)

			if diff := cmp.Diff(tc.wantErrs, errs); diff != "" {
				t.Errorf("checkStructure() errors: -want, +got:\n%s", diff)
			}

			if diff := cmp.Diff(tc.wantNotices, notices); diff != "" {
				t.Errorf("checkStructure() notices: -want, +got:\n%s", diff)
			}
		})
	}
}

func TestCheckTestSuite(t *testing.T) {
	cases := map[string]struct {
		obj         runtime.Object
		wantErrMsg  string // empty means expect no errors
		wantWarnMsg string // empty means expect no warnings
	}{
		"CompositionTestAllValid": {
			obj: &testv1alpha1.CompositionTest{
				Spec: testv1alpha1.CompositionTestSpec{
					Tests: []testv1alpha1.CompositionTestCase{{
						Name: "basic",
						Inputs: testv1alpha1.CompositionTestInputs{
							XR:          testv1alpha1.Resource{Path: "xr.yaml"},
							Composition: testv1alpha1.Resource{Path: "composition.yaml"},
							Functions:   testv1alpha1.Resources{Path: "functions.yaml"},
						},
					}},
				},
			},
		},
		"CompositionTestNoTests": {
			obj: &testv1alpha1.CompositionTest{
				Spec: testv1alpha1.CompositionTestSpec{Tests: nil},
			},
			wantWarnMsg: "spec.tests is empty",
		},
		"CompositionTestUnnamedTest": {
			obj: &testv1alpha1.CompositionTest{
				Spec: testv1alpha1.CompositionTestSpec{
					Tests: []testv1alpha1.CompositionTestCase{{
						Name: "",
						Inputs: testv1alpha1.CompositionTestInputs{
							XR:          testv1alpha1.Resource{Path: "xr.yaml"},
							Composition: testv1alpha1.Resource{Path: "composition.yaml"},
							Functions:   testv1alpha1.Resources{Path: "functions.yaml"},
						},
					}},
				},
			},
			wantErrMsg: "spec.tests[0].name is required",
		},
		"CompositionTestDuplicateNamesAreFine": {
			obj: &testv1alpha1.CompositionTest{
				Spec: testv1alpha1.CompositionTestSpec{
					Tests: []testv1alpha1.CompositionTestCase{
						{
							Name: "dup",
							Inputs: testv1alpha1.CompositionTestInputs{
								XR:          testv1alpha1.Resource{Path: "xr.yaml"},
								Composition: testv1alpha1.Resource{Path: "composition.yaml"},
								Functions:   testv1alpha1.Resources{Path: "functions.yaml"},
							},
						},
						{
							Name: "dup",
							Inputs: testv1alpha1.CompositionTestInputs{
								XR:          testv1alpha1.Resource{Path: "xr.yaml"},
								Composition: testv1alpha1.Resource{Path: "composition.yaml"},
								Functions:   testv1alpha1.Resources{Path: "functions.yaml"},
							},
						},
					},
				},
			},
		},
		"CompositionTestMissingXR": {
			obj: &testv1alpha1.CompositionTest{
				Spec: testv1alpha1.CompositionTestSpec{
					Tests: []testv1alpha1.CompositionTestCase{{
						Name: "missing-xr",
						Inputs: testv1alpha1.CompositionTestInputs{
							Composition: testv1alpha1.Resource{Path: "composition.yaml"},
							Functions:   testv1alpha1.Resources{Path: "functions.yaml"},
						},
					}},
				},
			},
			wantErrMsg: "spec.tests[0].inputs.xr is required",
		},
		"CompositionTestRawAndPathMutex": {
			obj: &testv1alpha1.CompositionTest{
				Spec: testv1alpha1.CompositionTestSpec{
					Tests: []testv1alpha1.CompositionTestCase{{
						Name: "both",
						Inputs: testv1alpha1.CompositionTestInputs{
							XR: testv1alpha1.Resource{
								Path: "xr.yaml",
								Raw:  runtime.RawExtension{Raw: []byte(`{"apiVersion":"x","kind":"y"}`)},
							},
							Composition: testv1alpha1.Resource{Path: "composition.yaml"},
							Functions:   testv1alpha1.Resources{Path: "functions.yaml"},
						},
					}},
				},
			},
			wantErrMsg: "spec.tests[0].inputs.xr: .raw and .path are mutually exclusive",
		},
		"CompositionTestOptionalInputsPresent": {
			obj: &testv1alpha1.CompositionTest{
				Spec: testv1alpha1.CompositionTestSpec{
					Tests: []testv1alpha1.CompositionTestCase{{
						Name: "all",
						Inputs: testv1alpha1.CompositionTestInputs{
							XR:                  testv1alpha1.Resource{Path: "xr.yaml"},
							Composition:         testv1alpha1.Resource{Path: "composition.yaml"},
							Functions:           testv1alpha1.Resources{Path: "functions.yaml"},
							XRD:                 testv1alpha1.Resource{Path: "xrd.yaml"},
							ObservedResources:   testv1alpha1.Resources{Path: "observed"},
							RequiredResources:   testv1alpha1.Resources{Path: "required.yaml"},
							FunctionCredentials: testv1alpha1.Resources{Path: "creds.yaml"},
						},
					}},
				},
			},
		},
		"CompositionTestMultipleTestsValid": {
			obj: &testv1alpha1.CompositionTest{
				Spec: testv1alpha1.CompositionTestSpec{
					Tests: []testv1alpha1.CompositionTestCase{
						{
							Name: "case-1",
							Inputs: testv1alpha1.CompositionTestInputs{
								XR:          testv1alpha1.Resource{Path: "xr.yaml"},
								Composition: testv1alpha1.Resource{Path: "composition.yaml"},
								Functions:   testv1alpha1.Resources{Path: "functions.yaml"},
							},
						},
						{
							Name: "case-2",
							Inputs: testv1alpha1.CompositionTestInputs{
								XR:          testv1alpha1.Resource{Path: "xr.yaml"},
								Composition: testv1alpha1.Resource{Path: "composition.yaml"},
								Functions:   testv1alpha1.Resources{Path: "functions.yaml"},
							},
						},
					},
				},
			},
		},
		"OperationTestAllValid": {
			obj: &testv1alpha1.OperationTest{
				Spec: testv1alpha1.OperationTestSpec{
					Tests: []testv1alpha1.OperationTestCase{{
						Name: "basic",
						Inputs: testv1alpha1.OperationTestInputs{
							Operation: testv1alpha1.Resource{Path: "operation.yaml"},
							Functions: testv1alpha1.Resources{Path: "functions.yaml"},
						},
					}},
				},
			},
		},
		"OperationTestNoTests": {
			obj: &testv1alpha1.OperationTest{
				Spec: testv1alpha1.OperationTestSpec{Tests: nil},
			},
			wantWarnMsg: "spec.tests is empty",
		},
		"OperationTestMissingOperation": {
			obj: &testv1alpha1.OperationTest{
				Spec: testv1alpha1.OperationTestSpec{
					Tests: []testv1alpha1.OperationTestCase{{
						Name: "missing-op",
						Inputs: testv1alpha1.OperationTestInputs{
							Functions: testv1alpha1.Resources{Path: "functions.yaml"},
						},
					}},
				},
			},
			wantErrMsg: "spec.tests[0].inputs.operation is required",
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			got := results.NewTestSuiteResult("")
			checkTestSuite(testsuite.New("t.yaml", tc.obj), got)

			if tc.wantErrMsg != "" {
				if len(got.Errors) == 0 {
					t.Fatalf("checkTestSuite(): want error containing %q, got no errors", tc.wantErrMsg)
				}

				found := false
				for _, e := range got.Errors {
					if strings.Contains(e, tc.wantErrMsg) {
						found = true
						break
					}
				}

				if !found {
					t.Errorf("checkTestSuite(): want an error containing %q, got %v", tc.wantErrMsg, got.Errors)
				}

				return
			}

			if len(got.Errors) > 0 {
				t.Fatalf("checkTestSuite(): unexpected errors: %v", got.Errors)
			}

			if tc.wantWarnMsg != "" {
				if len(got.Warnings) == 0 {
					t.Fatalf("checkTestSuite(): want warning containing %q, got no warnings", tc.wantWarnMsg)
				}

				found := false
				for _, w := range got.Warnings {
					if strings.Contains(w, tc.wantWarnMsg) {
						found = true
						break
					}
				}

				if !found {
					t.Errorf("checkTestSuite(): want a warning containing %q, got %v", tc.wantWarnMsg, got.Warnings)
				}

				return
			}

			if len(got.Warnings) > 0 {
				t.Errorf("checkTestSuite(): unexpected warnings: %v", got.Warnings)
			}
		})
	}
}
