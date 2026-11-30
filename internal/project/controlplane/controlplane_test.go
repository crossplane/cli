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

	"sigs.k8s.io/kind/pkg/apis/config/v1alpha4"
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
