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
	"cmp"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"slices"
	"strings"

	"google.golang.org/protobuf/types/known/structpb"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

type secretKeyRef struct {
	namespace string
	name      string
	key       string
}

// unchangedSecretRefStubs builds stub v1.Secret objects for every *SecretRef
// field under spec.forProvider and spec.initProvider that carries a key and is
// unchanged between live and desired. No Secret is read from the cluster: each
// stub carries only the referenced key(s) with a deterministic value derived
// from the Secret's namespace, name, and key so the diff server plans
// unchanged secret references cleanly instead of reporting false drift.
//
// Changed references, creates (live == nil), and whole-Secret references
// (without a key) are omitted so they remain unresolved. If a resource also
// has a whole-Secret reference to the same Secret (in desired or live), that
// Secret is excluded entirely so a partial stub does not resolve the
// whole-Secret reference with synthetic data.
func unchangedSecretRefStubs(rmapper meta.RESTMapper, defaultNamespace string, desired, live *unstructured.Unstructured) []*structpb.Struct {
	if desired == nil || live == nil {
		return nil
	}

	fallbackNS := resourceNamespace(rmapper, defaultNamespace, desired, live)
	bySecret := map[client.ObjectKey]map[string]struct{}{}
	wholeSecrets := map[client.ObjectKey]struct{}{}
	for _, section := range []string{"forProvider", "initProvider"} {
		dSec, okD, _ := unstructured.NestedMap(desired.Object, "spec", section)
		lSec, okL, _ := unstructured.NestedMap(live.Object, "spec", section)
		if okD && okL {
			collectUnchangedSecretRefs(dSec, lSec, fallbackNS, bySecret)
		}
		if okD {
			collectWholeSecretRefs(dSec, fallbackNS, wholeSecrets)
		}
		if okL {
			collectWholeSecretRefs(lSec, fallbackNS, wholeSecrets)
		}
	}
	for k := range wholeSecrets {
		delete(bySecret, k)
	}
	if len(bySecret) == 0 {
		return nil
	}

	objKeys := make([]client.ObjectKey, 0, len(bySecret))
	for k := range bySecret {
		objKeys = append(objKeys, k)
	}
	slices.SortFunc(objKeys, func(a, b client.ObjectKey) int {
		if c := cmp.Compare(a.Namespace, b.Namespace); c != 0 {
			return c
		}
		return cmp.Compare(a.Name, b.Name)
	})

	stubs := make([]*structpb.Struct, 0, len(objKeys))
	for _, objKey := range objKeys {
		data := make(map[string]any, len(bySecret[objKey]))
		for k := range bySecret[objKey] {
			sum := sha256.Sum256([]byte(objKey.Namespace + "\x00" + objKey.Name + "\x00" + k))
			data[k] = base64.StdEncoding.EncodeToString([]byte(hex.EncodeToString(sum[:])))
		}
		obj := map[string]any{
			"apiVersion": "v1",
			"kind":       "Secret",
			"metadata": map[string]any{
				"name":      objKey.Name,
				"namespace": objKey.Namespace,
			},
			"data": data,
		}
		if s, err := structpb.NewStruct(obj); err == nil {
			stubs = append(stubs, s)
		}
	}
	return stubs
}

func resourceNamespace(rmapper meta.RESTMapper, defaultNamespace string, desired, live *unstructured.Unstructured) string {
	if ns := desired.GetNamespace(); ns != "" {
		return ns
	}
	if ns := live.GetNamespace(); ns != "" {
		return ns
	}
	if rmapper != nil {
		gvk := desired.GroupVersionKind()
		if m, err := rmapper.RESTMapping(gvk.GroupKind(), gvk.Version); err == nil && m.Scope.Name() == meta.RESTScopeNameNamespace {
			return defaultNamespace
		}
	}
	return ""
}

func isSecretRefField(field string) bool {
	return strings.HasSuffix(field, "SecretRef") || field == "secretRef"
}

func collectUnchangedSecretRefs(desired, live any, fallbackNS string, out map[client.ObjectKey]map[string]struct{}) {
	switch dm := desired.(type) {
	case map[string]any:
		lm, ok := live.(map[string]any)
		if !ok {
			return
		}
		for k, dv := range dm {
			lv, exists := lm[k]
			if !exists {
				continue
			}
			if isSecretRefField(k) {
				collectUnchangedSecretRefValue(dv, lv, fallbackNS, out)
				continue
			}
			collectUnchangedSecretRefs(dv, lv, fallbackNS, out)
		}
	case []any:
		ls, ok := live.([]any)
		if !ok {
			return
		}
		n := min(len(dm), len(ls))
		for i := range n {
			collectUnchangedSecretRefs(dm[i], ls[i], fallbackNS, out)
		}
	}
}

func collectUnchangedSecretRefValue(dv, lv any, fallbackNS string, out map[client.ObjectKey]map[string]struct{}) {
	if dRef, okD := parseSecretKeyRef(dv, fallbackNS); okD {
		if lRef, okL := parseSecretKeyRef(lv, fallbackNS); okL && dRef == lRef {
			objKey := client.ObjectKey{Namespace: dRef.namespace, Name: dRef.name}
			if out[objKey] == nil {
				out[objKey] = map[string]struct{}{}
			}
			out[objKey][dRef.key] = struct{}{}
		}
		return
	}
	ds, okD := dv.([]any)
	ls, okL := lv.([]any)
	if !okD || !okL {
		return
	}
	for i := range min(len(ds), len(ls)) {
		collectUnchangedSecretRefValue(ds[i], ls[i], fallbackNS, out)
	}
}

func parseSecretKeyRef(v any, fallbackNS string) (secretKeyRef, bool) {
	m, ok := v.(map[string]any)
	if !ok {
		return secretKeyRef{}, false
	}
	name, _ := m["name"].(string)
	key, _ := m["key"].(string)
	ns, _ := m["namespace"].(string)
	if ns == "" {
		ns = fallbackNS
	}
	if name == "" || key == "" || ns == "" {
		return secretKeyRef{}, false
	}
	return secretKeyRef{namespace: ns, name: name, key: key}, true
}

func collectWholeSecretRefs(v any, fallbackNS string, out map[client.ObjectKey]struct{}) {
	switch cur := v.(type) {
	case map[string]any:
		for k, val := range cur {
			if isSecretRefField(k) {
				collectWholeSecretRefValue(val, fallbackNS, out)
				continue
			}
			collectWholeSecretRefs(val, fallbackNS, out)
		}
	case []any:
		for _, elem := range cur {
			collectWholeSecretRefs(elem, fallbackNS, out)
		}
	}
}

func collectWholeSecretRefValue(v any, fallbackNS string, out map[client.ObjectKey]struct{}) {
	if objKey, ok := parseWholeSecretRef(v, fallbackNS); ok {
		out[objKey] = struct{}{}
		return
	}
	s, ok := v.([]any)
	if !ok {
		return
	}
	for _, elem := range s {
		collectWholeSecretRefValue(elem, fallbackNS, out)
	}
}

func parseWholeSecretRef(v any, fallbackNS string) (client.ObjectKey, bool) {
	m, ok := v.(map[string]any)
	if !ok {
		return client.ObjectKey{}, false
	}
	name, _ := m["name"].(string)
	key, _ := m["key"].(string)
	ns, _ := m["namespace"].(string)
	if ns == "" {
		ns = fallbackNS
	}
	if name == "" || key != "" || ns == "" {
		return client.ObjectKey{}, false
	}
	return client.ObjectKey{Namespace: ns, Name: name}, true
}
