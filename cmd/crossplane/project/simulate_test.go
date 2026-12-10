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
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/alecthomas/kong"
	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/crossplane/crossplane-runtime/v2/pkg/logging"

	"github.com/crossplane/cli/v2/internal/config"
	dp "github.com/crossplane/cli/v2/internal/diff/diffprocessor"
	"github.com/crossplane/cli/v2/internal/simulate"
)

// parseSimulate parses args as `simulate` flags, running kong's validation.
func parseSimulate(t *testing.T, args ...string) (*SimulateCmd, error) {
	t.Helper()

	var cli struct {
		Simulate SimulateCmd `cmd:""`
	}
	parser, err := kong.New(&cli, kong.Vars{"project_file": "crossplane-project.yaml"}, kong.Exit(func(int) {}))
	if err != nil {
		t.Fatalf("kong.New(...): %v", err)
	}
	_, err = parser.Parse(append([]string{"simulate"}, args...))
	return &cli.Simulate, err
}

func TestSimulateFlags(t *testing.T) {
	dir := t.TempDir()
	creds := filepath.Join(dir, "creds.yaml")
	if err := os.WriteFile(creds, []byte("apiVersion: v1\nkind: Secret\nmetadata:\n  name: creds\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	type want struct {
		cmd *SimulateCmd
		err bool
	}

	cases := map[string]struct {
		reason string
		env    map[string]string
		args   []string
		want   want
	}{
		"Defaults": {
			reason: "With no flags the defaults should apply.",
			want: want{cmd: &SimulateCmd{
				MaxConcurrency: 8, ProjectFile: "crossplane-project.yaml",
				MaxIterations:  dp.DefaultMaxRenderIterations,
				Timeout:        2 * time.Minute,
				Output:         "plan",
				MaxNestedDepth: 10,
				DryRunOn:       "all", LocalRegistry: "auto",
			}},
		},
		"AllFlags": {
			reason: "Every flag should land on its field.",
			args: []string{
				"-f", "p.yaml", "-c", "staging", "-n", "team-a", "--name", "db",
				"--include-pinned", "--max-iterations", "3", "--timeout", "2m",
				"--max-concurrency", "2", "-o", "json", "--crossplane-version", "v2.3.4",
				"--as", "jane", "--as-group", "admins",
				"--resource-file", "a.yaml,b", "--resource-file", "-",
			},
			want: want{cmd: &SimulateCmd{
				MaxConcurrency: 2, ProjectFile: "p.yaml", ResourceFile: []string{"a.yaml", "b", "-"},
				Context:           "staging",
				MaxIterations:     3,
				Timeout:           2 * time.Minute,
				Output:            "json",
				CrossplaneVersion: "v2.3.4",
				MaxNestedDepth:    10,
				DryRunOn:          "all", LocalRegistry: "auto", Namespace: "team-a", Name: []string{"db"}, IncludePinned: true,
			}},
		},
		"ParityFlags": {
			reason: "The diff flags should land on their fields.",
			args: []string{
				"--no-color", "--compact", "--max-nested-depth", "3", "--ignore-paths", "a.b", "--ignore-paths", "c.d",
				"--eventual-state", "--max-recv-message-size", "16",
				"--minimize-composition", "--analyze-on", "always", "--dry-run-on", "existing",
			},
			want: want{cmd: &SimulateCmd{
				MaxConcurrency: 8, ProjectFile: "crossplane-project.yaml",
				MaxIterations:      dp.DefaultMaxRenderIterations,
				Timeout:            2 * time.Minute,
				Output:             "plan",
				NoColor:            true,
				Compact:            true,
				MaxNestedDepth:     3,
				IgnorePaths:        []string{"a.b", "c.d"},
				EventualState:      true,
				MaxRecvMessageSize: 16,
				DryRunOn:           "existing", LocalRegistry: "auto", MinimizeComposition: true, AnalyzeOn: "always",
			}},
		},
		"FunctionCredentials": {
			reason: "--function-credentials should land on its field; Run loads the Secrets.",
			args:   []string{"--function-credentials", creds},
			want: want{
				cmd: &SimulateCmd{
					MaxConcurrency: 8, ProjectFile: "crossplane-project.yaml",
					MaxIterations:  dp.DefaultMaxRenderIterations,
					Timeout:        2 * time.Minute,
					Output:         "plan",
					MaxNestedDepth: 10,
					DryRunOn:       "all", LocalRegistry: "auto",
					FunctionCredentials: creds,
				},
			},
		},
		"UnknownDryRunOn": {
			reason: "Unknown --dry-run-on values should be rejected.",
			args:   []string{"--dry-run-on", "none"},
			want:   want{err: true},
		},
		"UnknownAnalyzeOn": {
			reason: "Unknown --analyze-on values should be rejected.",
			args:   []string{"--analyze-on", "never"},
			want:   want{err: true},
		},
		"PlanFlags": {
			reason: "The provider plan flags should land on their fields.",
			args:   []string{"--providers", dir, "--image-configs", creds, "--session-id", "s1"},
			want: want{cmd: &SimulateCmd{
				MaxConcurrency: 8, ProjectFile: "crossplane-project.yaml",
				MaxIterations:  dp.DefaultMaxRenderIterations,
				Timeout:        2 * time.Minute,
				Output:         "plan",
				MaxNestedDepth: 10,
				DryRunOn:       "all", LocalRegistry: "auto",
				Providers:    dir,
				ImageConfigs: creds,
				SessionID:    "s1",
			}},
		},
		"RenderEngineFlags": {
			reason: "The render engine flags should land on the embedded EngineFlags.",
			args:   []string{"--crossplane-binary", creds, "--session-id", "s1"},
			want: want{cmd: &SimulateCmd{
				MaxConcurrency: 8, ProjectFile: "crossplane-project.yaml",
				MaxIterations:  dp.DefaultMaxRenderIterations,
				Timeout:        2 * time.Minute,
				Output:         "plan",
				MaxNestedDepth: 10,
				DryRunOn:       "all", LocalRegistry: "auto",
				CrossplaneBinary: creds, SessionID: "s1",
			}},
		},
		"RenderDockerNetwork": {
			reason: "--crossplane-docker-network should land on the embedded EngineFlags.",
			args:   []string{"--crossplane-docker-network", "ci"},
			want: want{cmd: &SimulateCmd{
				MaxConcurrency: 8, ProjectFile: "crossplane-project.yaml",
				MaxIterations:  dp.DefaultMaxRenderIterations,
				Timeout:        2 * time.Minute,
				Output:         "plan",
				MaxNestedDepth: 10,
				DryRunOn:       "all", LocalRegistry: "auto",
				CrossplaneDockerNetwork: "ci",
			}},
		},
		"RenderDockerNetworkEnv": {
			reason: "CROSSPLANE_DOCKER_NETWORK should land on the embedded EngineFlags.",
			env:    map[string]string{"CROSSPLANE_DOCKER_NETWORK": "env-net"},
			want: want{cmd: &SimulateCmd{
				MaxConcurrency: 8, ProjectFile: "crossplane-project.yaml",
				MaxIterations:  dp.DefaultMaxRenderIterations,
				Timeout:        2 * time.Minute,
				Output:         "plan",
				MaxNestedDepth: 10,
				DryRunOn:       "all", LocalRegistry: "auto",
				CrossplaneDockerNetwork: "env-net",
			}},
		},
		"RenderDockerNetworkFlagOverEnv": {
			reason: "--crossplane-docker-network should win over CROSSPLANE_DOCKER_NETWORK.",
			env:    map[string]string{"CROSSPLANE_DOCKER_NETWORK": "env-net"},
			args:   []string{"--crossplane-docker-network", "ci"},
			want: want{cmd: &SimulateCmd{
				MaxConcurrency: 8, ProjectFile: "crossplane-project.yaml",
				MaxIterations:  dp.DefaultMaxRenderIterations,
				Timeout:        2 * time.Minute,
				Output:         "plan",
				MaxNestedDepth: 10,
				DryRunOn:       "all", LocalRegistry: "auto",
				CrossplaneDockerNetwork: "ci",
			}},
		},
		"RenderBinaryWithNetwork": {
			reason: "A local render binary ignores a Docker network rather than rejecting it.",
			args:   []string{"--crossplane-binary", creds, "--crossplane-docker-network", "ci"},
			want: want{cmd: &SimulateCmd{
				MaxConcurrency: 8, ProjectFile: "crossplane-project.yaml",
				MaxIterations:  dp.DefaultMaxRenderIterations,
				Timeout:        2 * time.Minute,
				Output:         "plan",
				MaxNestedDepth: 10,
				DryRunOn:       "all", LocalRegistry: "auto",
				CrossplaneBinary: creds, CrossplaneDockerNetwork: "ci",
			}},
		},
		"SkipPlan": {
			reason: "--skip-plan alone should be accepted.",
			args:   []string{"--skip-plan"},
			want: want{cmd: &SimulateCmd{
				MaxConcurrency: 8, ProjectFile: "crossplane-project.yaml",
				MaxIterations:  dp.DefaultMaxRenderIterations,
				Timeout:        2 * time.Minute,
				Output:         "plan",
				MaxNestedDepth: 10,
				DryRunOn:       "all", LocalRegistry: "auto",
				SkipPlan: true,
			}},
		},
		"SkipPlanWithProviders": {
			reason: "--providers does nothing with --skip-plan, so Run warns rather than Validate rejecting it.",
			args:   []string{"--skip-plan", "--providers", dir},
			want: want{cmd: &SimulateCmd{
				MaxConcurrency: 8, ProjectFile: "crossplane-project.yaml",
				MaxIterations:  dp.DefaultMaxRenderIterations,
				Timeout:        2 * time.Minute,
				Output:         "plan",
				MaxNestedDepth: 10,
				DryRunOn:       "all", LocalRegistry: "auto",
				SkipPlan:  true,
				Providers: dir,
			}},
		},
		"SkipPlanWithImageConfigs": {
			reason: "--image-configs also rewrites function images, so it applies with --skip-plan.",
			args:   []string{"--skip-plan", "--image-configs", creds},
			want: want{cmd: &SimulateCmd{
				MaxConcurrency: 8, ProjectFile: "crossplane-project.yaml",
				MaxIterations:  dp.DefaultMaxRenderIterations,
				Timeout:        2 * time.Minute,
				Output:         "plan",
				MaxNestedDepth: 10,
				DryRunOn:       "all", LocalRegistry: "auto",
				SkipPlan:     true,
				ImageConfigs: creds,
			}},
		},
		"SkipPlanWithSessionID": {
			reason: "--session-id does nothing with --skip-plan, so Run warns rather than Validate rejecting it.",
			args:   []string{"--skip-plan", "--session-id", "s1"},
			want: want{cmd: &SimulateCmd{
				MaxConcurrency: 8, ProjectFile: "crossplane-project.yaml",
				MaxIterations:  dp.DefaultMaxRenderIterations,
				Timeout:        2 * time.Minute,
				Output:         "plan",
				MaxNestedDepth: 10,
				DryRunOn:       "all", LocalRegistry: "auto",
				SkipPlan:  true,
				SessionID: "s1",
			}},
		},
		"UnknownOutput": {
			reason: "Output formats other than plan, diff, json and yaml should be rejected.",
			args:   []string{"-o", "xml"},
			want:   want{err: true},
		},
		"ZeroConcurrency": {
			reason: "Zero build slots should be accepted; the builder runs one build at a time.",
			args:   []string{"--max-concurrency", "0"},
			want: want{cmd: &SimulateCmd{
				ProjectFile:    "crossplane-project.yaml",
				MaxIterations:  dp.DefaultMaxRenderIterations,
				Timeout:        2 * time.Minute,
				Output:         "plan",
				MaxNestedDepth: 10,
				DryRunOn:       "all", LocalRegistry: "auto",
			}},
		},
		"EmptyName": {
			reason: "An empty --name should fail at parse time.",
			args:   []string{"--name=,"},
			want:   want{err: true},
		},
		"NamespacedNameWithNamespace": {
			reason: "ns/name with -n should fail at parse time.",
			args:   []string{"-n", "a", "--name", "b/c"},
			want:   want{err: true},
		},
		"TooManySlashes": {
			reason: "a/b/c should fail at parse time.",
			args:   []string{"--name", "a/b/c"},
			want:   want{err: true},
		},
		"EmptyNamespaceInName": {
			reason: "/name should fail at parse time.",
			args:   []string{"--name", "/name"},
			want:   want{err: true},
		},
		"ZeroIterations": {
			reason: "A render needs at least one iteration.",
			args:   []string{"--max-iterations", "0"},
			want:   want{err: true},
		},
		"ZeroTimeout": {
			reason: "A timeout of zero or less would fail every composite at once.",
			args:   []string{"--timeout", "0s"},
			want:   want{err: true},
		},
		"RenderVersionBelowFloor": {
			reason: "A pinned render version below the floor should be rejected.",
			args:   []string{"--crossplane-version", "v2.2.0"},
			want:   want{err: true},
		},
		"RenderImageBelowFloor": {
			reason: "A render image tagged below the floor should be rejected.",
			args:   []string{"--crossplane-image", "example.com/crossplane:v2.2.0"},
			want:   want{err: true},
		},
		"RenderImageUncomparable": {
			reason: "A render image with no comparable version should be accepted.",
			args:   []string{"--crossplane-image", "example.com/crossplane:stable"},
			want: want{cmd: &SimulateCmd{
				MaxConcurrency: 8, ProjectFile: "crossplane-project.yaml",
				MaxIterations:  dp.DefaultMaxRenderIterations,
				Timeout:        2 * time.Minute,
				Output:         "plan",
				MaxNestedDepth: 10,
				DryRunOn:       "all", LocalRegistry: "auto",
				CrossplaneImage: "example.com/crossplane:stable",
			}},
		},
		"RenderBackendsExclusive": {
			reason: "--crossplane-version and --crossplane-image should be mutually exclusive.",
			args:   []string{"--crossplane-version", "v2.3.4", "--crossplane-image", "example.com/crossplane:v2.3.4"},
			want:   want{err: true},
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			for k, v := range tc.env {
				t.Setenv(k, v)
			}
			got, err := parseSimulate(t, tc.args...)
			if gotErr := err != nil; gotErr != tc.want.err {
				t.Fatalf("\n%s\nParse(%v): want error %t, got %v", tc.reason, tc.args, tc.want.err, err)
			}
			if tc.want.err {
				return
			}
			if tc.want.cmd.AnalyzeOn == "" {
				tc.want.cmd.AnalyzeOn = "any-change" // kong's default
			}
			if diff := cmp.Diff(tc.want.cmd, got, cmpopts.IgnoreFields(simulate.Flags{}, "Impersonation"), cmpopts.IgnoreUnexported(simulate.Flags{}, simulate.CompositionFlags{})); diff != "" {
				t.Errorf("\n%s\nParse(%v): -want, +got:\n%s", tc.reason, tc.args, diff)
			}
		})
	}
}

func TestSimulateLoadResourceFiles(t *testing.T) {
	type args struct {
		yaml  string
		stdin bool
	}
	type want struct {
		names    []string
		rejected *simulate.InputError
	}
	cases := map[string]struct {
		reason string
		args   args
		want   want
	}{
		"Composite": {
			reason: "A candidate composite resource or claim is loaded.",
			args:   args{yaml: "apiVersion: example.org/v1\nkind: Bucket\nmetadata:\n  name: b\n"},
			want:   want{names: []string{"b"}},
		},
		"Stdin": {
			reason: "- reads the inputs from standard input.",
			args:   args{yaml: "apiVersion: example.org/v1\nkind: Bucket\nmetadata:\n  name: s\n", stdin: true},
			want:   want{names: []string{"s"}},
		},
		"Composition": {
			reason: "A Composition is rejected; the project supplies them.",
			args:   args{yaml: "apiVersion: apiextensions.crossplane.io/v1\nkind: Composition\nmetadata:\n  name: c\n"},
			want:   want{rejected: &simulate.InputError{Flag: simulate.FlagResourceFile, GVK: schema.GroupVersionKind{Group: "apiextensions.crossplane.io", Version: "v1", Kind: "Composition"}, Name: "c"}},
		},
		"ProjectFile": {
			reason: "A project file is rejected.",
			args:   args{yaml: "apiVersion: dev.crossplane.io/v1alpha1\nkind: Project\nmetadata:\n  name: p\n"},
			want:   want{rejected: &simulate.InputError{Flag: simulate.FlagResourceFile, GVK: schema.GroupVersionKind{Group: "dev.crossplane.io", Version: "v1alpha1", Kind: "Project"}, Name: "p"}},
		},
		"List": {
			reason: "A List is rejected with the hint to split it.",
			args:   args{yaml: "apiVersion: v1\nkind: List\nmetadata:\n  name: l\nitems: []\n"},
			want:   want{rejected: &simulate.InputError{Flag: simulate.FlagResourceFile, GVK: schema.GroupVersionKind{Group: "", Version: "v1", Kind: "List"}, Name: "l"}},
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "in.yaml")
			if err := os.WriteFile(path, []byte(tc.args.yaml), 0o600); err != nil {
				t.Fatal(err)
			}
			if tc.args.stdin {
				f, err := os.Open(path)
				if err != nil {
					t.Fatal(err)
				}
				defer f.Close()
				old := os.Stdin
				os.Stdin = f
				t.Cleanup(func() { os.Stdin = old })
				path = "-"
			}
			got, err := (&SimulateCmd{ResourceFile: []string{path}}).loadResourceFiles()
			var gotRejected *simulate.InputError
			if err != nil && !errors.As(err, &gotRejected) {
				t.Fatalf("\n%s\nloadResourceFiles(): unexpected error: %v", tc.reason, err)
			}
			if diff := cmp.Diff(tc.want.rejected, gotRejected, cmpopts.IgnoreUnexported(simulate.InputError{})); diff != "" {
				t.Errorf("\n%s\nloadResourceFiles(): -want rejected input, +got rejected input:\n%s", tc.reason, diff)
			}
			names := make([]string, 0, len(got))
			for _, r := range got {
				names = append(names, r.GetName())
			}
			if diff := cmp.Diff(tc.want.names, names, cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("\n%s\nloadResourceFiles(): -want, +got:\n%s", tc.reason, diff)
			}
		})
	}
}

func TestSimulateBuildProjectRejectsComposition(t *testing.T) {
	path := filepath.Join(t.TempDir(), "comp.yaml")
	comp := "apiVersion: apiextensions.crossplane.io/v1\nkind: Composition\nmetadata:\n  name: c\nspec:\n  compositeTypeRef:\n    apiVersion: example.org/v1\n    kind: XThing\n"
	if err := os.WriteFile(path, []byte(comp), 0o600); err != nil {
		t.Fatal(err)
	}

	c := &SimulateCmd{ProjectFile: path}
	_, err := c.buildProject(context.Background(), logging.NewNopLogger(), nil, &config.Config{})
	if err == nil || !strings.Contains(err.Error(), "failed to parse project file") {
		t.Errorf("buildProject(-f %s): want a project file parse error, got %v", path, err)
	}
}

// TestSimulateBuildProjectErrors runs the project fixtures that fail before
// the cluster is used.
func TestSimulateBuildProjectErrors(t *testing.T) {
	cases := map[string]struct {
		reason  string
		project string
		want    string
	}{
		"MalformedProjectFile": {
			reason:  "A project file that does not parse fails the run and the error names the file.",
			project: "malformed",
			want:    "crossplane-project.yaml",
		},
		"NoCompositions": {
			reason:  "A valid project whose APIs path holds no Composition has nothing to simulate.",
			project: "nocomps",
			want:    "no Compositions found",
		},
		"DuplicateCompositionNames": {
			reason:  "Two files under the APIs path defining one Composition name would be diffed against the same live Composition.",
			project: "dupcomps",
			want:    `Composition "dup" is defined more than once`,
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			c := &SimulateCmd{ProjectFile: filepath.Join("testdata", "project", tc.project, "crossplane-project.yaml")}
			_, err := c.buildProject(context.Background(), logging.NewNopLogger(), nil, &config.Config{})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("\n%s\nbuildProject(%s): want error containing %q, got %v", tc.reason, tc.project, tc.want, err)
			}
		})
	}
}

func TestSimulateNameFlagParse(t *testing.T) {
	for name, args := range map[string][]string{
		"Repeated":       {"--name=a/db", "--name=b/db"},
		"CommaSeparated": {"--name=a/db,b/db"},
	} {
		t.Run(name, func(t *testing.T) {
			var c SimulateCmd
			k, err := kong.New(&c, kong.Vars{"project_file": "crossplane-project.yaml"})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := k.Parse(args); err != nil {
				t.Fatal(err)
			}
			if diff := cmp.Diff([]string{"a/db", "b/db"}, c.Name); diff != "" {
				t.Errorf("Name: -want, +got:\n%s", diff)
			}
		})
	}
}

// Both embedded flag structs have a Validate; kong must call each, so a bad
// --name fails in CompositionFlags.Validate and a bad --max-iterations in
// Flags.Validate.
func TestSimulateEmbeddedValidate(t *testing.T) {
	for name, tc := range map[string]struct {
		args []string
		want string
	}{
		"CompositionFlags": {args: []string{"-n", "a", "--name", "b/c"}, want: "can't be combined with --namespace"},
		"Flags":            {args: []string{"--max-iterations", "0"}, want: "--max-iterations must be at least 1"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := parseSimulate(t, tc.args...)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("Parse(%v): want error containing %q, got %v", tc.args, tc.want, err)
			}
		})
	}
}
