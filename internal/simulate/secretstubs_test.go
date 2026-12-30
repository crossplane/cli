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

package simulate

import (
	"context"
	"encoding/base64"
	"testing"
	"time"

	diffv1alpha1 "github.com/crossplane/upjet/v2/proto/diff/v1alpha1"
	"google.golang.org/protobuf/types/known/structpb"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

func TestUnchangedSecretRefStubs(t *testing.T) {
	ctx := context.Background()
	clusterGVK := schema.GroupVersionKind{Group: "rds.aws.upbound.io", Version: "v1beta1", Kind: "Cluster"}
	nsClusterGVK := schema.GroupVersionKind{Group: "rds.aws.m.upbound.io", Version: "v1beta1", Kind: "Cluster"}

	rm := meta.NewDefaultRESTMapper([]schema.GroupVersion{clusterGVK.GroupVersion(), nsClusterGVK.GroupVersion()})
	rm.Add(clusterGVK, meta.RESTScopeRoot)
	rm.Add(nsClusterGVK, meta.RESTScopeNamespace)

	sc := runtime.NewScheme()
	sc.AddKnownTypeWithName(clusterGVK, &unstructured.Unstructured{})
	sc.AddKnownTypeWithName(clusterGVK.GroupVersion().WithKind("ClusterList"), &unstructured.UnstructuredList{})
	sc.AddKnownTypeWithName(nsClusterGVK, &unstructured.Unstructured{})
	sc.AddKnownTypeWithName(nsClusterGVK.GroupVersion().WithKind("ClusterList"), &unstructured.UnstructuredList{})

	secretStubs := func(store []*structpb.Struct) []*structpb.Struct {
		var out []*structpb.Struct
		for _, s := range store {
			if s.GetFields()["kind"].GetStringValue() == "Secret" {
				out = append(out, s)
			}
		}
		return out
	}

	makeCluster := func(gvk schema.GroupVersionKind, ns string, spec map[string]any) *unstructured.Unstructured {
		md := map[string]any{"name": "example-rds"}
		if ns != "" {
			md["namespace"] = ns
		}
		return &unstructured.Unstructured{Object: map[string]any{
			"apiVersion": gvk.GroupVersion().String(),
			"kind":       gvk.Kind,
			"metadata":   md,
			"spec":       spec,
		}}
	}

	t.Run("UnchangedSecretRefSendsStubWithoutReadingSecrets", func(t *testing.T) {
		spec := map[string]any{
			"forProvider": map[string]any{
				"masterPasswordSecretRef": map[string]any{
					"name":      "rds-creds",
					"namespace": "prod",
					"key":       "password",
				},
			},
		}
		desired := makeCluster(clusterGVK, "", spec)
		live := desired.DeepCopy()

		secretGets := 0
		kube := fake.NewClientBuilder().WithScheme(sc).WithObjects(live).
			WithInterceptorFuncs(interceptor.Funcs{Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
				if obj.GetObjectKind().GroupVersionKind().Kind == "Secret" {
					secretGets++
				}
				return c.Get(ctx, key, obj, opts...)
			}}).Build()

		pc := &fakePlanClient{rsp: &diffv1alpha1.PlanResponse{Action: diffv1alpha1.Action_ACTION_UPDATE}}
		rp := NewPlanner(kube, rm, noCRDs(t), "default", &fakeRouter{client: pc}, time.Second).Plan(ctx, desired)
		if rp.Error != "" {
			t.Fatalf("Plan(...): unexpected error: %s", rp.Error)
		}
		if secretGets != 0 {
			t.Errorf("Plan(...): must not read Secrets from cluster, got %d Get calls", secretGets)
		}

		stubs := secretStubs(pc.got.GetKubernetesObjectStore())
		if len(stubs) != 1 {
			t.Fatalf("Plan(...): want 1 stub Secret, got %d", len(stubs))
		}
		s := stubs[0].AsMap()
		md := s["metadata"].(map[string]any)
		if md["name"] != "rds-creds" || md["namespace"] != "prod" {
			t.Errorf("stub metadata = %v, want prod/rds-creds", md)
		}
		data := s["data"].(map[string]any)
		if len(data) != 1 {
			t.Fatalf("stub data = %v, want only key password", data)
		}
		enc, ok := data["password"].(string)
		if !ok || enc == "" {
			t.Fatalf("stub data[password] = %v, want non-empty base64 string", data["password"])
		}
		if decoded, err := base64.StdEncoding.DecodeString(enc); err != nil || len(decoded) == 0 {
			t.Errorf("stub data[password] is not valid base64: %q, err=%v", enc, err)
		}
	})

	t.Run("NoStubWhenLiveIsNilOrRefChangedOrWholeSecret", func(t *testing.T) {
		kube := fake.NewClientBuilder().WithScheme(sc).Build()
		stores := newObjectStoreCache()

		withRef := func(ref map[string]any) *unstructured.Unstructured {
			return makeCluster(clusterGVK, "", map[string]any{
				"forProvider": map[string]any{"masterPasswordSecretRef": ref},
			})
		}

		// Create (live == nil): no stub.
		desired := withRef(map[string]any{"name": "s1", "namespace": "ns", "key": "pw"})
		if got := secretStubs(stores.gather(ctx, kube, rm, "default", desired, nil)); len(got) != 0 {
			t.Errorf("live=nil: want 0 stubs, got %d", len(got))
		}

		// Ref changed (different name): no stub.
		liveDiffName := withRef(map[string]any{"name": "s0", "namespace": "ns", "key": "pw"})
		if got := secretStubs(stores.gather(ctx, kube, rm, "default", desired, liveDiffName)); len(got) != 0 {
			t.Errorf("changed name: want 0 stubs, got %d", len(got))
		}

		// Ref changed (different key): no stub.
		liveDiffKey := withRef(map[string]any{"name": "s1", "namespace": "ns", "key": "other"})
		if got := secretStubs(stores.gather(ctx, kube, rm, "default", desired, liveDiffKey)); len(got) != 0 {
			t.Errorf("changed key: want 0 stubs, got %d", len(got))
		}

		// Whole-Secret ref (no key): no stub.
		whole := withRef(map[string]any{"name": "s1", "namespace": "ns"})
		if got := secretStubs(stores.gather(ctx, kube, rm, "default", whole, whole.DeepCopy())); len(got) != 0 {
			t.Errorf("whole-secret ref: want 0 stubs, got %d", len(got))
		}
	})

	t.Run("NamespacedLocalSecretRefAndMergedKeys", func(t *testing.T) {
		kube := fake.NewClientBuilder().WithScheme(sc).Build()
		stores := newObjectStoreCache()

		desired := makeCluster(nsClusterGVK, "", map[string]any{
			"forProvider": map[string]any{
				"usernameSecretRef": map[string]any{"name": "db-auth", "key": "user"},
				"passwordSecretRef": map[string]any{"name": "db-auth", "key": "pass"},
				"nested": map[string]any{
					"items": []any{
						map[string]any{
							"tokenSecretRef": map[string]any{"name": "db-auth", "key": "token"},
						},
					},
				},
			},
			"writeConnectionSecretToRef": map[string]any{"name": "conn-out"},
		})
		live := desired.DeepCopy()

		stubs := secretStubs(stores.gather(ctx, kube, rm, "team-a", desired, live))
		if len(stubs) != 1 {
			t.Fatalf("want 1 merged stub Secret, got %d", len(stubs))
		}
		s := stubs[0].AsMap()
		md := s["metadata"].(map[string]any)
		if md["namespace"] != "team-a" || md["name"] != "db-auth" {
			t.Errorf("stub metadata = %v, want team-a/db-auth", md)
		}
		data := s["data"].(map[string]any)
		if len(data) != 3 {
			t.Fatalf("stub data = %v, want 3 keys (user, pass, token)", data)
		}
		if data["user"] == data["pass"] || data["pass"] == data["token"] {
			t.Errorf("stub values for different keys must differ, got %v", data)
		}
	})

	t.Run("SecretRefListOfSelectors", func(t *testing.T) {
		kube := fake.NewClientBuilder().WithScheme(sc).Build()
		stores := newObjectStoreCache()

		desired := makeCluster(clusterGVK, "", map[string]any{
			"forProvider": map[string]any{
				"passwordsSecretRef": []any{
					map[string]any{"name": "rds-creds", "namespace": "prod", "key": "pw1"},
					map[string]any{"name": "rds-creds", "namespace": "prod", "key": "pw2"},
					map[string]any{"name": "rds-creds", "namespace": "prod", "key": "pw3"},
				},
			},
		})
		live := makeCluster(clusterGVK, "", map[string]any{
			"forProvider": map[string]any{
				"passwordsSecretRef": []any{
					map[string]any{"name": "rds-creds", "namespace": "prod", "key": "pw1"},
					map[string]any{"name": "rds-creds", "namespace": "prod", "key": "pw2-old"},
				},
			},
		})

		stubs := secretStubs(stores.gather(ctx, kube, rm, "default", desired, live))
		if len(stubs) != 1 {
			t.Fatalf("want 1 stub Secret for unchanged list selector, got %d", len(stubs))
		}
		data := stubs[0].AsMap()["data"].(map[string]any)
		if len(data) != 1 || data["pw1"] == "" {
			t.Errorf("stub data = %v, want only unchanged key pw1", data)
		}
	})

	t.Run("NoStubWhenSameSecretAlsoHasWholeSecretRef", func(t *testing.T) {
		kube := fake.NewClientBuilder().WithScheme(sc).Build()
		stores := newObjectStoreCache()

		// Whole-Secret ref in desired excludes that Secret, while unrelated Secret still gets a stub.
		desired := makeCluster(clusterGVK, "", map[string]any{
			"forProvider": map[string]any{
				"masterPasswordSecretRef": map[string]any{"name": "shared-creds", "namespace": "prod", "key": "password"},
				"allCredsSecretRef":       map[string]any{"name": "shared-creds", "namespace": "prod"},
				"otherPasswordSecretRef":  map[string]any{"name": "other-creds", "namespace": "prod", "key": "pw"},
			},
		})
		live := makeCluster(clusterGVK, "", map[string]any{
			"forProvider": map[string]any{
				"masterPasswordSecretRef": map[string]any{"name": "shared-creds", "namespace": "prod", "key": "password"},
				"otherPasswordSecretRef":  map[string]any{"name": "other-creds", "namespace": "prod", "key": "pw"},
			},
		})
		stubs := secretStubs(stores.gather(ctx, kube, rm, "default", desired, live))
		if len(stubs) != 1 {
			t.Fatalf("whole-secret in desired: want 1 stub (other-creds only), got %d", len(stubs))
		}
		if md := stubs[0].AsMap()["metadata"].(map[string]any); md["name"] != "other-creds" {
			t.Errorf("whole-secret in desired: got stub %v, want other-creds", md)
		}

		// Whole-Secret ref only in live (e.g. initProvider) also excludes that Secret.
		desiredLiveWhole := makeCluster(clusterGVK, "", map[string]any{
			"forProvider": map[string]any{
				"masterPasswordSecretRef": map[string]any{"name": "shared-creds", "namespace": "prod", "key": "password"},
			},
		})
		liveWhole := makeCluster(clusterGVK, "", map[string]any{
			"forProvider": map[string]any{
				"masterPasswordSecretRef": map[string]any{"name": "shared-creds", "namespace": "prod", "key": "password"},
			},
			"initProvider": map[string]any{
				"allCredsSecretRef": map[string]any{"name": "shared-creds", "namespace": "prod"},
			},
		})
		if got := secretStubs(stores.gather(ctx, kube, rm, "default", desiredLiveWhole, liveWhole)); len(got) != 0 {
			t.Errorf("whole-secret in live: want 0 stubs, got %d", len(got))
		}
	})

	t.Run("PlanWithLiveAlsoSendsStub", func(t *testing.T) {
		desired := makeCluster(clusterGVK, "", map[string]any{
			"initProvider": map[string]any{
				"masterPasswordSecretRef": map[string]any{"name": "init-pw", "namespace": "prod", "key": "pw"},
			},
		})
		live := desired.DeepCopy()

		kube := fake.NewClientBuilder().WithScheme(sc).Build()
		pc := &fakePlanClient{rsp: &diffv1alpha1.PlanResponse{Action: diffv1alpha1.Action_ACTION_UPDATE}}
		rp := NewPlanner(kube, rm, noCRDs(t), "default", &fakeRouter{client: pc}, time.Second).PlanWithLive(ctx, desired, live)
		if rp.Error != "" {
			t.Fatalf("PlanWithLive(...): unexpected error: %s", rp.Error)
		}
		if stubs := secretStubs(pc.got.GetKubernetesObjectStore()); len(stubs) != 1 {
			t.Errorf("PlanWithLive(...): want 1 stub Secret, got %d", len(stubs))
		}
	})
}
