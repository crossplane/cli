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
	"fmt"
	"slices"
	"strings"
	"sync"

	"sigs.k8s.io/kind/pkg/apis/config/v1alpha4"

	"github.com/crossplane/crossplane-runtime/v2/pkg/logging"

	"github.com/crossplane/cli/v2/apis/dev/v1alpha1"
)

// A Provider provides dev control planes for projects. The built-in kind
// provider runs them as local kind clusters; host CLIs embedding the project
// commands can register providers that run them elsewhere.
type Provider interface {
	// Ensure creates the project's dev control plane, or reuses a matching
	// one that already exists. How built packages reach the control plane is
	// the provider's concern too, through the returned DevControlPlane's
	// Sideload. po carries provider-specific options; callers construct the
	// type for the provider they use, and a provider returns an error for a
	// type it doesn't know. nil means the provider's defaults.
	Ensure(ctx context.Context, o EnsureOptions, po any) (DevControlPlane, error)
	// Teardown deletes the named dev control plane and any resources it
	// uses, with the same provider-specific options contract as Ensure. It
	// is a no-op when the control plane doesn't exist, so commands can stop
	// without first checking.
	Teardown(ctx context.Context, o EnsureOptions, po any) error
}

// EnsureOptions carry what a Provider needs to create or find a project's
// dev control plane. Providers ignore options that don't apply to them: the
// fields below the kind marker configure the built-in kind provider and
// mirror its command line flags and the project's runtime spec.
type EnsureOptions struct {
	// Name of the dev control plane.
	Name string
	// CrossplaneVersion is the Crossplane version to run, empty for the
	// provider's default.
	CrossplaneVersion string
	// ClusterAdmin grants the project's functions cluster-admin access.
	ClusterAdmin bool
	// DefaultMRAP creates a default ManagedResourceActivationPolicy.
	DefaultMRAP bool
	// Logger for provider progress.
	Logger logging.Logger
	// Project is the project the control plane is for, when the command has
	// one; stop without a project directory leaves it nil. Providers read
	// their own configuration from it, e.g. from its spec.extensions.
	Project *v1alpha1.Project
	// ExtraHelmValues are additional Helm values for the Crossplane
	// installation, which are deep-merged over the default values.
	ExtraHelmValues map[string]any
	// ExtraFlags are additional flags to pass to Crossplane.
	ExtraFlags []string
	// PipelineOCIReferences runs Crossplane with alpha support for
	// referencing functions by OCI reference in pipelines.
	PipelineOCIReferences bool
}

// KindOptions are the kind provider's provider-specific options, mirroring
// its command line flags and the project's runtime spec.
type KindOptions struct {
	// RegistryDir is the directory backing the local package registry.
	RegistryDir string
	// Internal exports internal addresses in the kubeconfig, for running in
	// a container.
	Internal bool
	// KindConfig is the kind cluster configuration from the project's
	// runtime spec.
	KindConfig *v1alpha4.Cluster
	// AttachContainers are containers to attach to the cluster network.
	AttachContainers []string
	// StorageType is the local registry's storage backend.
	StorageType v1alpha1.StorageType
	// CABundlePath is a PEM-encoded CA bundle the control plane trusts in
	// addition to its defaults, e.g. the certificate of a TLS-intercepting
	// proxy.
	CABundlePath string
}

// kindOptions returns the KindOptions in po: the options themselves, the
// provider's defaults for nil, and an error for any other type.
func kindOptions(po any) (KindOptions, error) {
	switch o := po.(type) {
	case nil:
		return KindOptions{}, nil
	case KindOptions:
		return o, nil
	case *KindOptions:
		if o == nil {
			return KindOptions{}, nil
		}
		return *o, nil
	default:
		return KindOptions{}, fmt.Errorf("the kind provider takes options of type KindOptions, got %T", po)
	}
}

// DefaultProvider is the provider used when neither the project's runtime
// spec nor the command line selects one.
const DefaultProvider = "kind"

// Providers are registered once at startup and read per command; a plain
// mutex is plenty.
//
//nolint:gochecknoglobals // The provider registry is process-wide by design.
var (
	providersMu sync.Mutex
	providers   = map[string]Provider{
		DefaultProvider: &KindProvider{},
	}
)

// RegisterProvider registers a dev control plane provider under the given
// name, replacing any provider already registered under it. For host CLIs
// embedding the project commands; call it at startup, before any command
// runs.
func RegisterProvider(name string, p Provider) {
	providersMu.Lock()
	defer providersMu.Unlock()
	providers[name] = p
}

// LookupProvider returns the provider registered under the given name, or
// the default provider for the empty name.
func LookupProvider(name string) (Provider, error) {
	providersMu.Lock()
	defer providersMu.Unlock()

	if name == "" {
		name = DefaultProvider
	}
	p, ok := providers[name]
	if !ok {
		known := make([]string, 0, len(providers))
		for n := range providers {
			known = append(known, n)
		}
		slices.Sort(known)
		return nil, fmt.Errorf("no dev control plane provider named %q; known providers: %s", name, strings.Join(known, ", "))
	}

	return p, nil
}

// KindProvider is the built-in dev control plane provider. It runs dev
// control planes as local kind clusters, with a local package registry the
// cluster trusts for sideloading.
type KindProvider struct{}

// Ensure creates the kind cluster or reuses an existing one.
func (*KindProvider) Ensure(ctx context.Context, o EnsureOptions, po any) (DevControlPlane, error) {
	ko, err := kindOptions(po)
	if err != nil {
		return nil, err
	}

	return EnsureLocalDevControlPlane(ctx,
		WithName(o.Name),
		WithCrossplaneVersion(o.CrossplaneVersion),
		WithRegistryDir(ko.RegistryDir),
		WithClusterAdmin(o.ClusterAdmin),
		WithDefaultMRAP(o.DefaultMRAP),
		WithLogger(o.Logger),
		WithAttachContainers(ko.AttachContainers),
		WithInternal(ko.Internal),
		WithKindConfig(ko.KindConfig),
		WithStorageType(ko.StorageType),
		WithCustomCABundle(ko.CABundlePath),
		WithExtraHelmValues(o.ExtraHelmValues),
		WithExtraFlags(o.ExtraFlags),
		WithPipelineOCIReferences(o.PipelineOCIReferences),
	)
}

// Teardown deletes the kind cluster and the local registry.
func (*KindProvider) Teardown(ctx context.Context, o EnsureOptions, po any) error {
	ko, err := kindOptions(po)
	if err != nil {
		return err
	}

	return TeardownLocalDevControlPlane(ctx, o.Name, ko.RegistryDir)
}
