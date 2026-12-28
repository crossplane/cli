//go:build integration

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

package simulate_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/alecthomas/kong"
	diffv1alpha1 "github.com/crossplane/upjet/v2/proto/diff/v1alpha1"
	"github.com/google/go-cmp/cmp"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/structpb"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/crossplane/crossplane-runtime/v2/pkg/logging"

	"github.com/crossplane/cli/v2/cmd/crossplane/resource"
	tu "github.com/crossplane/cli/v2/internal/diff/testutils"
	"github.com/crossplane/cli/v2/internal/exitcode"
	"github.com/crossplane/cli/v2/internal/plan"
	isimulate "github.com/crossplane/cli/v2/internal/simulate"
	"github.com/crossplane/cli/v2/internal/terminal"
	"github.com/crossplane/cli/v2/internal/testutils/integration"
	clixpkg "github.com/crossplane/cli/v2/internal/xpkg"
)

const crds = "../../../internal/testutils/integration/testdata/diff/crds"

// unrelatedDiffServer answers every Plan with InvalidArgument, which is all
// the readiness probe needs. It serves an API group no test resource is in,
// so every managed resource plans by the approximate fallback.
type unrelatedDiffServer struct {
	diffv1alpha1.UnimplementedPlanServiceServer
}

func (unrelatedDiffServer) Plan(context.Context, *diffv1alpha1.PlanRequest) (*diffv1alpha1.PlanResponse, error) {
	return nil, status.Error(codes.InvalidArgument, "unrelated")
}

// developmentProviders starts server and returns a Provider manifest file that
// runs it as a Development diff server for the comma-separated API groups, so
// resource simulate needs no Docker.
func developmentProviders(t *testing.T, server diffv1alpha1.PlanServiceServer, groups string) string {
	t.Helper()

	lis, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("cannot listen: %v", err)
	}
	srv := grpc.NewServer()
	diffv1alpha1.RegisterPlanServiceServer(srv, server)
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(srv.Stop)

	path := filepath.Join(t.TempDir(), "providers.yaml")
	manifest := fmt.Sprintf(`apiVersion: pkg.crossplane.io/v1
kind: Provider
metadata:
  name: provider-development
  annotations:
    simulate.crossplane.io/runtime: Development
    simulate.crossplane.io/runtime-development-target: %s
    simulate.crossplane.io/runtime-development-api-groups: %s
spec:
  package: xpkg.example.org/provider-development:v0.1.0
`, lis.Addr(), groups)
	if err := os.WriteFile(path, []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// runResourceSimulate runs `crossplane resource simulate` with argv against
// the cluster kubeconfig names, and returns the code main would exit with.
func runResourceSimulate(t *testing.T, kubeconfig []byte, argv []string, stdout, stderr *bytes.Buffer) int {
	t.Helper()

	path := filepath.Join(t.TempDir(), "kubeconfig")
	if err := os.WriteFile(path, kubeconfig, 0o600); err != nil {
		t.Fatal(err)
	}
	// The command loads the kubeconfig as kubectl does, so the cases run
	// serially.
	t.Setenv("KUBECONFIG", path)

	var cli struct {
		Resource resource.Cmd `cmd:""`
	}
	parser, err := kong.New(&cli,
		kong.Name("crossplane"),
		kong.Vars{"project_file": clixpkg.ProjectFile},
		kong.Writers(stdout, stderr),
		kong.Exit(func(int) { t.Fatal("kong tried to exit the test binary") }),
		kong.BindTo(t.Context(), (*context.Context)(nil)),
		kong.BindTo(tu.TestLogger(t, true), (*logging.Logger)(nil)),
		kong.BindTo(terminal.NewNopSpinnerPrinter(), (*terminal.SpinnerPrinter)(nil)),
	)
	if err != nil {
		t.Fatalf("cannot create kong parser: %v", err)
	}
	kctx, err := parser.Parse(append([]string{"resource", "simulate"}, argv...))
	if err != nil {
		t.Fatalf("cannot parse %v: %v", argv, err)
	}
	err = kctx.Run()
	if code, ok := exitcode.SilentExit(err); ok {
		return code
	}
	if err != nil {
		t.Errorf("resource simulate failed: %v", err)
		return 1
	}
	return 0
}

// TestResourceSimulateApplier pins which live-only fields the approximate
// fallback plans as removed for a user-supplied managed resource, by the
// applier resource simulate resolves from its flags and the live object.
func TestResourceSimulateApplier(t *testing.T) {
	type args struct {
		applies []integration.FieldManagerApply
		flags   []string
	}
	type want struct {
		// removed are the paths planned as removed; kept are live-only paths
		// that must not be.
		removed, kept []string
		// warning are substrings of stderr's undetermined-applier warning;
		// none means stderr must carry no warning.
		warning []string
		// exitCode is the status the command exits with: changes, or none.
		exitCode int
	}
	const (
		removable = "spec.forProvider.removableField"
		roleName  = "spec.forProvider.roleName"
	)
	cases := map[string]struct {
		reason string
		args   args
		want   want
	}{
		"InferredServerSideApplierRemovesItsDroppedField": {
			reason: "With one server-side applier and no flags, a field only it owns and the manifest drops is removed, with no warning.",
			args: args{applies: []integration.FieldManagerApply{
				{File: "testdata/existing-mr-with-removable-field.yaml", FieldManager: "argocd-controller"},
			}},
			want: want{removed: []string{removable}, exitCode: isimulate.ExitCodeChanges},
		},
		"FieldAnotherManagerAlsoOwnsIsKept": {
			reason: "A dropped field another manager also owns survives the apply, so is not removed.",
			args: args{
				applies: []integration.FieldManagerApply{
					{File: "testdata/existing-mr-with-removable-field.yaml", FieldManager: "argocd-controller"},
					{File: "testdata/existing-mr-other-manager-removable-field.yaml", FieldManager: "platform-operator"},
				},
				flags: []string{"--field-manager=argocd-controller"},
			},
			want: want{kept: []string{removable}, exitCode: 0},
		},
		"TwoServerSideAppliersWarn": {
			reason: "With two server-side appliers and no flags, the applier is undetermined: stderr warns naming the resource, its namespace, both candidates and the fix.",
			args: args{applies: []integration.FieldManagerApply{
				{File: "testdata/existing-mr-with-removable-field.yaml", FieldManager: "argocd-controller"},
				{File: "testdata/existing-mr-other-manager-role-name.yaml", FieldManager: "platform-operator"},
			}},
			want: want{
				// An undetermined applier keeps the union model, so each applier's
				// exclusive dropped field still plans removed.
				removed:  []string{removable, roleName},
				warning:  []string{"XDownstreamResource default/test-resource", "candidates: argocd-controller, platform-operator", "--field-manager"},
				exitCode: isimulate.ExitCodeChanges,
			},
		},
		"TwoServerSideAppliersWithFieldManager": {
			reason: "--field-manager names the applier: its exclusive dropped field is removed, the other manager's is kept, and nothing warns.",
			args: args{
				applies: []integration.FieldManagerApply{
					{File: "testdata/existing-mr-with-removable-field.yaml", FieldManager: "argocd-controller"},
					{File: "testdata/existing-mr-other-manager-role-name.yaml", FieldManager: "platform-operator"},
				},
				flags: []string{"--field-manager=argocd-controller"},
			},
			want: want{removed: []string{removable}, kept: []string{roleName}, exitCode: isimulate.ExitCodeChanges},
		},
		"ClientSideAppliedInferred": {
			reason: "A client-side applied object, inferred from its annotation, has the key the annotation records and the manifest drops removed.",
			args: args{applies: []integration.FieldManagerApply{
				{File: "testdata/existing-mr-client-side-applied-with-removable-field.yaml", FieldManager: "kubectl-client-side-apply", Create: true},
			}},
			want: want{removed: []string{removable}, exitCode: isimulate.ExitCodeChanges},
		},
		"ClientSideAppliedExplicit": {
			reason: "--server-side=false applies client-side: the key the annotation records and the manifest drops is removed.",
			args: args{
				applies: []integration.FieldManagerApply{
					{File: "testdata/existing-mr-client-side-applied-with-removable-field.yaml", FieldManager: "kubectl-client-side-apply", Create: true},
				},
				flags: []string{"--server-side=false"},
			},
			want: want{removed: []string{removable}, exitCode: isimulate.ExitCodeChanges},
		},
		"ClientSideWithoutAnnotationRemovesNothing": {
			reason: "Client-side apply of an object with no last-applied-configuration annotation removes nothing.",
			args: args{
				applies: []integration.FieldManagerApply{
					{File: "testdata/existing-mr-with-removable-field.yaml", FieldManager: "kubectl-client-side-apply", Create: true},
				},
				flags: []string{"--server-side=false"},
			},
			want: want{kept: []string{removable}, exitCode: 0},
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			cluster := integration.Start(t, integration.Setup{CRDDirs: []string{crds}, FieldManagerApplies: tc.args.applies})

			argv := append([]string{"-f", "testdata/mr-without-removable-field.yaml", "--providers", developmentProviders(t, unrelatedDiffServer{}, "unrelated.example.org"), "-o", "json"}, tc.args.flags...)
			var stdout, stderr bytes.Buffer
			code := runResourceSimulate(t, cluster.Kubeconfig, argv, &stdout, &stderr)

			var res plan.Result
			if err := json.Unmarshal(stdout.Bytes(), &res); err != nil {
				t.Fatalf("\n%s\nstdout is not a plan.Result: %v\n%s\nstderr:\n%s", tc.reason, err, stdout.String(), stderr.String())
			}
			if len(res.Plans) != 1 || !res.Plans[0].Approximate {
				t.Fatalf("\n%s\nwant one approximate plan, got exit %d: %s", tc.reason, code, stdout.String())
			}
			removed := map[string]bool{}
			if code != tc.want.exitCode {
				t.Errorf("\n%s\nwant exit %d, got %d\nstderr:\n%s", tc.reason, tc.want.exitCode, code, stderr.String())
			}
			for _, c := range res.Plans[0].Changes {
				if c.Planned == nil {
					removed[c.Path] = true
				}
			}
			for _, p := range tc.want.removed {
				if !removed[p] {
					t.Errorf("\n%s\n%s not planned removed: %s", tc.reason, p, stdout.String())
				}
			}
			for _, p := range tc.want.kept {
				if removed[p] {
					t.Errorf("\n%s\n%s planned removed: %s", tc.reason, p, stdout.String())
				}
			}
			if len(tc.want.warning) == 0 && strings.Contains(stderr.String(), "Warning") {
				t.Errorf("\n%s\nstderr warns:\n%s", tc.reason, stderr.String())
			}
			for _, w := range tc.want.warning {
				if !strings.Contains(stderr.String(), w) {
					t.Errorf("\n%s\nstderr lacks %q:\n%s", tc.reason, w, stderr.String())
				}
			}
		})
	}
}

// providerConfigDiffServer plans like a provider that resolves the desired
// resource's providerConfigRef from the request's object store: it errors as
// upjet does when the referenced ProviderConfig is not there. It records the
// names of the ProviderConfigs each Plan's store held.
type providerConfigDiffServer struct {
	diffv1alpha1.UnimplementedPlanServiceServer

	wantName string

	mu     sync.Mutex
	stores [][]string
}

func (s *providerConfigDiffServer) Plan(_ context.Context, req *diffv1alpha1.PlanRequest) (*diffv1alpha1.PlanResponse, error) {
	desired := req.GetDesiredResource().AsMap()
	if len(desired) == 0 {
		// The readiness probe.
		return nil, status.Error(codes.InvalidArgument, "no desired resource")
	}
	var names []string
	for _, o := range req.GetKubernetesObjectStore() {
		u := &unstructured.Unstructured{Object: o.AsMap()}
		names = append(names, u.GetName())
	}
	s.mu.Lock()
	s.stores = append(s.stores, names)
	s.mu.Unlock()

	kind, _, _ := unstructured.NestedString(desired, "spec", "providerConfigRef", "kind")
	name, _, _ := unstructured.NestedString(desired, "spec", "providerConfigRef", "name")
	if kind != "ClusterProviderConfig" || name != s.wantName {
		return nil, status.Errorf(codes.InvalidArgument, "want ClusterProviderConfig %q, got %q %q", s.wantName, kind, name)
	}
	if !slices.Contains(names, name) {
		return nil, status.Errorf(codes.Internal, "cannot get referenced ProviderConfig: ClusterProviderConfig.pc.example.org %q not found", name)
	}
	region := &diffv1alpha1.FieldChange{
		Field:   "spec.forProvider.region",
		Actual:  &diffv1alpha1.FieldValue{Kind: &diffv1alpha1.FieldValue_Value{Value: structpb.NewStringValue("us-east-1")}},
		Planned: &diffv1alpha1.FieldValue{Kind: &diffv1alpha1.FieldValue_Value{Value: structpb.NewStringValue("eu-west-1")}},
	}
	return &diffv1alpha1.PlanResponse{Action: diffv1alpha1.Action_ACTION_UPDATE, Changes: []*diffv1alpha1.FieldChange{region}}, nil
}

// TestResourceSimulateProviderConfigRef pins that the diff server is sent the
// ProviderConfig the desired resource references, not only the live one's, so
// changing a managed resource's providerConfigRef still plans.
func TestResourceSimulateProviderConfigRef(t *testing.T) {
	type args struct {
		manifest string
	}
	type want struct {
		name string
		// store are the ProviderConfig names the request's object store holds.
		store []string
	}
	cases := map[string]struct {
		reason string
		args   args
		want   want
	}{
		"RefChanged": {
			reason: "A manifest that moves the live resource from old-config to new-config sends both, so the server resolves new-config and plans.",
			args:   args{manifest: "testdata/providerconfig/bucket-new-config.yaml"},
			want:   want{name: "new-config", store: []string{"new-config", "old-config"}},
		},
		"RefOmitted": {
			reason: "When the manifest omits providerConfigRef, the server resolves the CRD's default new-config even though live references old-config.",
			args:   args{manifest: "testdata/providerconfig/bucket-no-config.yaml"},
			want:   want{name: "new-config", store: []string{"new-config", "old-config"}},
		},
		"RefUnchanged": {
			reason: "A manifest that keeps old-config sends it once, and the server plans.",
			args:   args{manifest: "testdata/providerconfig/bucket-old-config.yaml"},
			want:   want{name: "old-config", store: []string{"old-config"}},
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			cluster := integration.Start(t, integration.Setup{
				CRDDirs: []string{"testdata/providerconfig/crds"},
				SetupFiles: []string{
					"testdata/providerconfig/providerconfigs.yaml",
					"testdata/providerconfig/bucket-old-config.yaml",
				},
			})

			srv := &providerConfigDiffServer{wantName: tc.want.name}
			argv := []string{"-f", tc.args.manifest, "--providers", developmentProviders(t, srv, "s3.pc.example.org"), "-o", "json"}
			var stdout, stderr bytes.Buffer
			code := runResourceSimulate(t, cluster.Kubeconfig, argv, &stdout, &stderr)

			var res plan.Result
			if err := json.Unmarshal(stdout.Bytes(), &res); err != nil {
				t.Fatalf("\n%s\nstdout is not a plan.Result: %v\n%s\nstderr:\n%s", tc.reason, err, stdout.String(), stderr.String())
			}
			if len(res.Plans) != 1 {
				t.Fatalf("\n%s\nwant one plan, got exit %d: %s", tc.reason, code, stdout.String())
			}
			if p := res.Plans[0]; p.Error != "" || p.Approximate {
				t.Errorf("\n%s\nwant a provider plan without error, got error %q, approximate %t", tc.reason, p.Error, p.Approximate)
			}

			srv.mu.Lock()
			defer srv.mu.Unlock()
			if len(srv.stores) != 1 {
				t.Fatalf("\n%s\nwant one Plan request, got %d", tc.reason, len(srv.stores))
			}
			got := slices.Sorted(slices.Values(srv.stores[0]))
			if diff := cmp.Diff(tc.want.store, got); diff != "" {
				t.Errorf("\n%s\nobject store ProviderConfigs: -want, +got:\n%s", tc.reason, diff)
			}
		})
	}
}
