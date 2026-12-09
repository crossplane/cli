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
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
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

// Ref identifies an object at one API version. It is comparable, for use as a map key.
type Ref struct {
	schema.GroupVersionKind
	types.NamespacedName
}

// RefOf returns the Ref of the object with the given API version, kind, namespace and name.
func RefOf(apiVersion, kind, namespace, name string) Ref {
	return Ref{
		GroupVersionKind: schema.FromAPIVersionAndKind(apiVersion, kind),
		Namespace:        namespace, Name: name,
	}
}

// FromObjectReference returns the Ref an object reference names.
func FromObjectReference(o corev1.ObjectReference) Ref {
	return RefOf(o.APIVersion, o.Kind, o.Namespace, o.Name)
}

// FromUnstructured returns the Ref of u.
func FromUnstructured(u *unstructured.Unstructured) Ref {
	return RefOf(u.GetAPIVersion(), u.GetKind(), u.GetNamespace(), u.GetName())
}

// FromOwnerReference returns the Ref an owner reference names. Owner
// references carry no namespace, so the caller supplies it.
func FromOwnerReference(o metav1.OwnerReference, namespace string) Ref {
	return RefOf(o.APIVersion, o.Kind, namespace, o.Name)
}

// FromStringMap returns the Ref a reference map such as spec.resourceRef
// names, read from its apiVersion, kind, namespace and name keys.
func FromStringMap(m map[string]string) Ref {
	return RefOf(m["apiVersion"], m["kind"], m["namespace"], m["name"])
}

// ObjectReference returns r as an object reference.
func (r Ref) ObjectReference() corev1.ObjectReference {
	apiVersion, kind := r.ToAPIVersionAndKind()
	return corev1.ObjectReference{APIVersion: apiVersion, Kind: kind, Namespace: r.Namespace, Name: r.Name}
}

// Key returns the version-insensitive Key of r.
func (r Ref) Key() Key {
	return Key{GroupKind: r.GroupKind(), NamespacedName: r.NamespacedName}
}

// DiffKey returns e.g. "example.org/v1/XR/ns/name", or "v1/ConfigMap//cm" for
// an object with no namespace.
func (r Ref) DiffKey() string {
	apiVersion, kind := r.ToAPIVersionAndKind()
	return apiVersion + "/" + kind + "/" + r.Namespace + "/" + r.Name
}

// KindGroupName returns e.g. "XNetwork.example.org prod/network", or
// "ConfigMap. cm" for a core object with no namespace.
func (r Ref) KindGroupName() string {
	return r.Kind + "." + r.Group + " " + r.namespacedName()
}

// KindNamespacedName returns e.g. "XR/ns/name", or "XR/name" with no namespace.
func (r Ref) KindNamespacedName() string {
	if r.Namespace != "" {
		return r.Kind + "/" + r.Namespace + "/" + r.Name
	}
	return r.Kind + "/" + r.Name
}

// KindName returns e.g. "XR/name", leaving out any namespace.
func (r Ref) KindName() string {
	return r.Kind + "/" + r.Name
}

// APIVersionKindName returns e.g. "example.org/v1/XR ns/name", "example.org/v1/XR
// name" with no namespace, or "example.org/v1/XR" with no name.
func (r Ref) APIVersionKindName() string {
	apiVersion, kind := r.ToAPIVersionAndKind()
	if r.Name == "" {
		return apiVersion + "/" + kind
	}
	return apiVersion + "/" + kind + " " + r.namespacedName()
}

// namespacedName returns "ns/name", or "name" with no namespace.
func (r Ref) namespacedName() string {
	if r.Namespace != "" {
		return r.Namespace + "/" + r.Name
	}
	return r.Name
}
