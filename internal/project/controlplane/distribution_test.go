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
)

// TestDistributionOverride pins the host-CLI contract: upstream Crossplane
// is installed by default, and an override replaces chart, repository,
// values and post-install setup wholesale.
func TestDistributionOverride(t *testing.T) {
	t.Cleanup(func() {
		distributionMu.Lock()
		distribution = nil
		distributionMu.Unlock()
	})

	d := currentDistribution()
	if d.Chart != "crossplane" || d.RepoURL != "https://charts.crossplane.io/stable" {
		t.Errorf("default distribution should install upstream Crossplane, got %+v", d)
	}
	if d.PostInstall != nil {
		t.Errorf("default distribution should have no post-install setup, got %+v", d)
	}
	// The distribution owns its default args.
	if args, ok := d.Values["args"].([]any); !ok || len(args) != 1 || args[0] != "--enable-dependency-version-upgrades" {
		t.Errorf("default distribution should carry the default args, got %+v", d.Values)
	}

	OverrideDistribution(Distribution{
		Chart:   "universal-crossplane",
		RepoURL: "https://charts.example.org/stable",
		Values:  map[string]any{"imagePullSecrets": []string{"pull-secret"}},
	})

	d = currentDistribution()
	if d.Chart != "universal-crossplane" {
		t.Errorf("overridden distribution chart = %q, want universal-crossplane", d.Chart)
	}
	if d.RepoURL != "https://charts.example.org/stable" {
		t.Errorf("overridden distribution repo = %q, want the override's", d.RepoURL)
	}
	if d.Values["imagePullSecrets"] == nil {
		t.Error("overridden distribution should keep its values")
	}
}
