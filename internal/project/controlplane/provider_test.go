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
	"strings"
	"testing"
)

type fakeProvider struct {
	ensured  *EnsureOptions
	toreDown *EnsureOptions
}

func (f *fakeProvider) Ensure(_ context.Context, o EnsureOptions, _ any) (DevControlPlane, error) {
	f.ensured = &o
	return nil, nil //nolint:nilnil // The fake provides no control plane.
}

func (f *fakeProvider) Teardown(_ context.Context, o EnsureOptions, _ any) error {
	f.toreDown = &o
	return nil
}

// TestProviderRegistry pins the host-CLI contract: the kind provider is the
// default, hosts can register their own under new names, and an unknown name
// fails with the known providers listed.
func TestProviderRegistry(t *testing.T) {
	t.Run("KindIsDefault", func(t *testing.T) {
		p, err := LookupProvider("")
		if err != nil {
			t.Fatalf("LookupProvider(\"\") failed: %v", err)
		}
		if _, ok := p.(*KindProvider); !ok {
			t.Errorf("LookupProvider(\"\") = %T, want *KindProvider", p)
		}

		named, err := LookupProvider(DefaultProvider)
		if err != nil {
			t.Fatalf("LookupProvider(%q) failed: %v", DefaultProvider, err)
		}
		if named != p {
			t.Errorf("LookupProvider(%q) and LookupProvider(\"\") should return the same provider", DefaultProvider)
		}
	})

	t.Run("HostsRegisterProviders", func(t *testing.T) {
		f := &fakeProvider{}
		RegisterProvider("spaces-test", f)
		t.Cleanup(func() {
			providersMu.Lock()
			delete(providers, "spaces-test")
			providersMu.Unlock()
		})

		p, err := LookupProvider("spaces-test")
		if err != nil {
			t.Fatalf("LookupProvider(spaces-test) failed: %v", err)
		}
		if _, err := p.Ensure(t.Context(), EnsureOptions{Name: "cp"}, nil); err != nil {
			t.Fatalf("Ensure() failed: %v", err)
		}
		if f.ensured == nil || f.ensured.Name != "cp" {
			t.Errorf("the registered provider should receive the options, got %+v", f.ensured)
		}
		if err := p.Teardown(t.Context(), EnsureOptions{Name: "cp"}, nil); err != nil {
			t.Fatalf("Teardown() failed: %v", err)
		}
		if f.toreDown == nil || f.toreDown.Name != "cp" {
			t.Errorf("the registered provider should receive the teardown options, got %+v", f.toreDown)
		}
	})

	t.Run("UnknownProviderListsKnown", func(t *testing.T) {
		_, err := LookupProvider("nope")
		if err == nil {
			t.Fatal("LookupProvider(nope) should fail")
		}
		if !strings.Contains(err.Error(), `"nope"`) || !strings.Contains(err.Error(), DefaultProvider) {
			t.Errorf("error should name the unknown provider and list known ones, got: %v", err)
		}
	})
}

// TestKindOptions pins the provider-specific options contract: the kind
// provider takes KindOptions by value or pointer, treats nil as defaults,
// and rejects any other type by name.
func TestKindOptions(t *testing.T) {
	t.Parallel()

	if _, err := kindOptions(nil); err != nil {
		t.Errorf("kindOptions(nil) failed: %v", err)
	}
	ko, err := kindOptions(KindOptions{RegistryDir: "/r"})
	if err != nil || ko.RegistryDir != "/r" {
		t.Errorf("kindOptions(KindOptions) = %+v, %v", ko, err)
	}
	ko, err = kindOptions(&KindOptions{RegistryDir: "/p"})
	if err != nil || ko.RegistryDir != "/p" {
		t.Errorf("kindOptions(*KindOptions) = %+v, %v", ko, err)
	}
	if _, err := kindOptions(42); err == nil || !strings.Contains(err.Error(), "KindOptions") {
		t.Errorf("kindOptions(wrong type) = %v, want an error naming KindOptions", err)
	}
}
