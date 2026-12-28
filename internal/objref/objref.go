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

// Package objref identifies Kubernetes objects. It imports nothing from this
// module, so any package can use it.
package objref

import (
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
)

// Key identifies an object across API versions. It is comparable, for use as a map key.
type Key struct {
	schema.GroupKind
	types.NamespacedName
}

// KeyOf returns the Key of the object with the given API version, kind, namespace and name.
func KeyOf(apiVersion, kind, namespace, name string) Key {
	return Key{
		GroupKind: schema.FromAPIVersionAndKind(apiVersion, kind).GroupKind(),
		Namespace: namespace, Name: name,
	}
}
