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

// Package v1 is a fixture for XRD generation: it defines schema fields
// that Crossplane reserves on composite resources, which must be stripped,
// and references a type from another package. It also defines two root kinds
// to exercise multi-kind generation.
// +kubebuilder:object:generate=true
// +groupName=reserved.example.crossplane.io
package v1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/crossplane/cli/v2/internal/xrd/fromgo/testdata/otherpkg"
)

// +kubebuilder:object:root=true

// XFirst defines fields Crossplane reserves on composite resources.
type XFirst struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   XFirstSpec   `json:"spec"`
	Status XFirstStatus `json:"status,omitempty"`
}

// XFirstSpec is the desired state of an XFirst.
type XFirstSpec struct {
	// Crossplane collides with the field Crossplane injects into XR specs.
	// +optional
	Crossplane string `json:"crossplane,omitempty"`

	// Endpoint comes from another package.
	Endpoint otherpkg.Endpoint `json:"endpoint"`
}

// XFirstStatus is the observed state of an XFirst.
type XFirstStatus struct {
	// Conditions collides with the conditions Crossplane injects into XR
	// statuses.
	// +optional
	Conditions []string `json:"conditions,omitempty"`

	// Ready reports readiness.
	// +optional
	Ready bool `json:"ready,omitempty"`
}

// +kubebuilder:object:root=true

// XSecond is a second root kind in the same package.
type XSecond struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec XSecondSpec `json:"spec"`
}

// XSecondSpec is the desired state of an XSecond.
type XSecondSpec struct {
	// Name of the thing.
	Name string `json:"name"`
}
