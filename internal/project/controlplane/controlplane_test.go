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

package controlplane

import (
	"testing"

	"github.com/google/go-cmp/cmp"
	"sigs.k8s.io/kind/pkg/apis/config/v1alpha4"

	"github.com/crossplane/cli/v2/internal/project/certs"
)

// TestMountCustomCABundle pins the node trust-store mount: every node gains
// a read-only mount of the bundle at the fixed trust-store path, existing
// mounts survive, and an empty path mounts nothing - including on
// user-supplied kind configs.
func TestMountCustomCABundle(t *testing.T) {
	t.Parallel()

	t.Run("MountsOnEveryNode", func(t *testing.T) {
		t.Parallel()

		cfg := &v1alpha4.Cluster{Nodes: []v1alpha4.Node{
			{Role: v1alpha4.ControlPlaneRole, ExtraMounts: []v1alpha4.Mount{{HostPath: "/data", ContainerPath: "/data"}}},
			{Role: v1alpha4.WorkerRole},
		}}

		mountCustomCABundle(cfg, "/certs/proxy-ca.pem")

		for i, n := range cfg.Nodes {
			m := n.ExtraMounts[len(n.ExtraMounts)-1]
			if m.HostPath != "/certs/proxy-ca.pem" || m.ContainerPath != nodeCustomCACertPath || !m.Readonly {
				t.Errorf("node %d mount = %+v, want the bundle read-only at %s", i, m, nodeCustomCACertPath)
			}
		}
		if len(cfg.Nodes[0].ExtraMounts) != 2 {
			t.Errorf("existing mounts must survive, got %+v", cfg.Nodes[0].ExtraMounts)
		}
	})

	t.Run("EmptyPathMountsNothing", func(t *testing.T) {
		t.Parallel()

		cfg := createKindClusterConfig()
		mountCustomCABundle(cfg, "")
		for _, n := range cfg.Nodes {
			if len(n.ExtraMounts) != 0 {
				t.Errorf("no mounts expected, got %+v", n.ExtraMounts)
			}
		}
	})
}

func TestCrossplaneHelmValues(t *testing.T) {
	// crossplaneHelmValues mutates the distribution's values, so each call and
	// each expectation gets a fresh distribution to keep the cases isolated.
	defaults := func() map[string]any {
		v := currentDistribution().Values
		v["registryCaBundleConfig"] = map[string]string{"name": "ca", "key": certs.SecretKeyCACert}
		v["rbac"] = map[string]any{"clusterAdmin": false}
		return v
	}

	type args struct {
		defaultMRAP bool
		extraValues map[string]any
		extraFlags  []string
	}
	type want struct {
		values func() map[string]any
		err    bool
	}

	tcs := map[string]struct {
		reason string
		args   args
		want   want
	}{
		"Defaults": {
			reason: "With no extra configuration the default values should be returned.",
			args:   args{defaultMRAP: true},
			want:   want{values: defaults},
		},
		"NoDefaultMRAP": {
			reason: "Disabling the default MRAP should null out the default activations.",
			args:   args{defaultMRAP: false},
			want: want{values: func() map[string]any {
				v := defaults()
				v["provider"] = map[string]any{"defaultActivations": nil}
				return v
			}},
		},
		"ExtraFlags": {
			reason: "Extra flags should be appended to the default args.",
			args: args{
				defaultMRAP: true,
				extraFlags:  []string{"--debug", "--enable-realtime-compositions"},
			},
			want: want{values: func() map[string]any {
				v := defaults()
				v["args"] = []any{"--enable-dependency-version-upgrades", "--debug", "--enable-realtime-compositions"}
				return v
			}},
		},
		"ExtraValuesDeepMerge": {
			reason: "Extra values should be deep-merged over the defaults, overriding them where they conflict.",
			args: args{
				defaultMRAP: false,
				extraValues: map[string]any{
					"rbac": map[string]any{
						"clusterAdmin": false,
					},
					"provider": map[string]any{
						"defaultActivations": []any{"*.example.org"},
					},
					"replicas": float64(2),
				},
			},
			want: want{values: func() map[string]any {
				v := defaults()
				v["rbac"] = map[string]any{"clusterAdmin": false}
				v["provider"] = map[string]any{"defaultActivations": []any{"*.example.org"}}
				v["replicas"] = float64(2)
				return v
			}},
		},
		"ExtraValuesReplaceArgs": {
			reason: "Args in extra values should replace the default args, and extra flags should be appended to them.",
			args: args{
				defaultMRAP: true,
				extraValues: map[string]any{
					"args": []any{"--debug"},
				},
				extraFlags: []string{"--poll-interval=1m"},
			},
			want: want{values: func() map[string]any {
				v := defaults()
				v["args"] = []any{"--debug", "--poll-interval=1m"}
				return v
			}},
		},
		"ExtraValuesNullArgs": {
			reason: "Extra flags should still be added when extra values null out the default args.",
			args: args{
				defaultMRAP: true,
				extraValues: map[string]any{
					"args": nil,
				},
				extraFlags: []string{"--debug"},
			},
			want: want{values: func() map[string]any {
				v := defaults()
				v["args"] = []any{"--debug"}
				return v
			}},
		},
		"ExtraValuesInvalidArgs": {
			reason: "Extra flags cannot be added when extra values set args to a non-list.",
			args: args{
				defaultMRAP: true,
				extraValues: map[string]any{
					"args": "--debug",
				},
				extraFlags: []string{"--poll-interval=1m"},
			},
			want: want{err: true},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			got, err := crossplaneHelmValues(currentDistribution(), "ca", config{
				defaultMRAP:     tc.args.defaultMRAP,
				extraHelmValues: tc.args.extraValues,
				extraFlags:      tc.args.extraFlags,
			})
			if tc.want.err {
				if err == nil {
					t.Errorf("\n%s\ncrossplaneHelmValues(...): expected error, got nil", tc.reason)
				}
				return
			}
			if err != nil {
				t.Fatalf("\n%s\ncrossplaneHelmValues(...): unexpected error: %v", tc.reason, err)
			}
			if diff := cmp.Diff(tc.want.values(), got); diff != "" {
				t.Errorf("\n%s\ncrossplaneHelmValues(...): -want, +got:\n%s", tc.reason, diff)
			}
		})
	}
}
