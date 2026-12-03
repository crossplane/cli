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

package v1alpha1

import (
	"k8s.io/apimachinery/pkg/runtime"
)

// Group is the API group for Crossplane test resources.
const Group = "test.crossplane.io"

// Version is the API version of the test resources.
const Version = "v1alpha1"

// CompositionTestKind is the kind of the CompositionTest resource.
const CompositionTestKind = "CompositionTest"

// OperationTestKind is the kind of the OperationTest resource.
const OperationTestKind = "OperationTest"

// Resource specifies a single Kubernetes resource as either an inline raw
// value or a path to a manifest file. When the input is given, exactly one
// of Raw or Path must be set; they are mutually exclusive.
//
// +kubebuilder:validation:XValidation:rule="has(self.raw) != has(self.path)",message="exactly one of raw or path must be set"
type Resource struct {
	// Raw is an inline representation of the resource, which must have an
	// apiVersion and a kind. Mutually exclusive with Path.
	//
	// +optional
	// +kubebuilder:validation:EmbeddedResource
	// +kubebuilder:validation:XValidation:rule="has(self.apiVersion) && has(self.kind) && type(self.apiVersion) == string && type(self.kind) == string && self.apiVersion != '' && self.kind != ''",message="must be a Kubernetes object with an apiVersion and a kind"
	Raw *runtime.RawExtension `json:"raw,omitempty"`

	// Path is the path to a resource manifest. Resolved relative to the
	// directory containing the enclosing test file. Mutually exclusive
	// with Raw.
	//
	// +optional
	// +kubebuilder:validation:XValidation:rule="self.trim() != ''",message="must not be blank"
	Path string `json:"path,omitempty"`
}

// Resources specifies a list of Kubernetes resources as either an inline
// raw list or a path to a manifest or directory of manifests. When the input
// is given, exactly one of Raw or Path must be set; they are mutually
// exclusive.
//
// +kubebuilder:validation:XValidation:rule="has(self.raw) != has(self.path)",message="exactly one of raw or path must be set"
type Resources struct {
	// Raw is an inline list of resources, each of which must be an object.
	// Mutually exclusive with Path.
	//
	// +optional
	// +kubebuilder:validation:MinItems=1
	Raw []runtime.RawExtension `json:"raw,omitempty"`

	// Path is the path to a resource manifest or a directory of manifests.
	// Resolved relative to the directory containing the enclosing test
	// file. Mutually exclusive with Raw.
	//
	// +optional
	// +kubebuilder:validation:XValidation:rule="self.trim() != ''",message="must not be blank"
	Path string `json:"path,omitempty"`
}
