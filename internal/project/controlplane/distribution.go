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
	"context"
	"sync"

	"sigs.k8s.io/controller-runtime/pkg/client"
)

// A Distribution is the Crossplane distribution the kind provider installs
// on new dev control planes. The default installs upstream Crossplane from
// its stable helm repository; a host CLI shipping its own distribution
// replaces it with OverrideDistribution.
type Distribution struct {
	// Chart is the helm chart name, which doubles as the release name.
	Chart string
	// RepoURL is the helm repository holding the chart.
	RepoURL string
	// Values are chart values the distribution needs, including its default
	// args - a distribution owns its own flags. The provider's own values -
	// registry CA trust, RBAC, default activation policy - are merged over
	// them, so the provider's flags keep working regardless of the
	// distribution. The chart must accept the upstream chart's keys for
	// those fields.
	Values map[string]any
	// PostInstall, if set, runs against the control plane after the chart
	// installs, e.g. to create resources the distribution needs. It runs
	// only when the chart was installed, not when an existing install is
	// reused.
	PostInstall func(ctx context.Context, c client.Client) error
	// VersionFilter, if set, limits which chart versions may be installed
	// when the user doesn't pin one: the latest version passing the filter
	// is installed instead of the repository's latest. Useful for
	// distributions whose repositories also carry pre-release builds.
	VersionFilter func(version string) bool
}

// DefaultDistribution is the upstream Crossplane distribution.
func DefaultDistribution() Distribution {
	return Distribution{
		Chart:   "crossplane",
		RepoURL: "https://charts.crossplane.io/stable",
		Values: map[string]any{
			"args": []any{
				"--enable-dependency-version-upgrades",
			},
		},
	}
}

// The distribution is registered once at startup and read per command; a
// plain mutex is plenty.
//
//nolint:gochecknoglobals // The distribution is process-wide by design.
var (
	distributionMu sync.Mutex
	distribution   *Distribution
)

// OverrideDistribution replaces the Crossplane distribution the kind
// provider installs, replacing any previously registered one. For host CLIs
// shipping their own distribution; call it at startup, before any command
// runs.
func OverrideDistribution(d Distribution) {
	distributionMu.Lock()
	defer distributionMu.Unlock()
	distribution = &d
}

// currentDistribution returns the distribution to install.
func currentDistribution() Distribution {
	distributionMu.Lock()
	defer distributionMu.Unlock()

	if distribution != nil {
		return *distribution
	}
	return DefaultDistribution()
}
