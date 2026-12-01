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

// Package controlplane exposes the dev control plane provider mechanism to
// host CLIs embedding the project commands. A host registers its own
// Provider at startup, before any command runs; projects select it by name
// through spec.runtime.provider or the --provider flag.
package controlplane

import (
	"github.com/crossplane/cli/v2/internal/project/controlplane"
)

// DevControlPlane is a running dev control plane, however provided.
type DevControlPlane = controlplane.DevControlPlane

// Provider provides dev control planes for projects.
type Provider = controlplane.Provider

// EnsureOptions carry what a Provider needs to create or find a project's
// dev control plane.
type EnsureOptions = controlplane.EnsureOptions

// KindOptions are the kind provider's provider-specific options.
type KindOptions = controlplane.KindOptions

// DefaultProvider is the provider used when neither the project's runtime
// spec nor the command line selects one.
const DefaultProvider = controlplane.DefaultProvider

// RegisterProvider registers a dev control plane provider under the given
// name, replacing any provider already registered under it. Call it at
// startup, before any command runs.
func RegisterProvider(name string, p Provider) {
	controlplane.RegisterProvider(name, p)
}

// Distribution is the Crossplane distribution the kind provider installs on
// new dev control planes: a helm chart plus any post-install setup.
type Distribution = controlplane.Distribution

// DefaultDistribution is the upstream Crossplane distribution.
func DefaultDistribution() Distribution {
	return controlplane.DefaultDistribution()
}

// OverrideDistribution replaces the Crossplane distribution the kind
// provider installs. For host CLIs shipping their own distribution; call it
// at startup, before any command runs.
func OverrideDistribution(d Distribution) {
	controlplane.OverrideDistribution(d)
}

// LookupProvider returns the provider registered under the given name, or
// the default provider for the empty name. For host CLIs that run projects
// outside the embedded commands, e.g. test harnesses provisioning the same
// control planes.
func LookupProvider(name string) (Provider, error) {
	return controlplane.LookupProvider(name)
}
