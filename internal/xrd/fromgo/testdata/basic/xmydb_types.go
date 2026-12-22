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
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// +kubebuilder:object:root=true
// +kubebuilder:resource:scope=Namespaced,categories=crossplane,shortName=mydb
// +kubebuilder:printcolumn:name="VERSION",type="string",JSONPath=".spec.version"
// +kubebuilder:metadata:labels="app.kubernetes.io/part-of=mydb"
// +crossplane:xrd:defaultCompositionRef=xmydb-aws
// +crossplane:xrd:defaultCompositionUpdatePolicy=Automatic

// XMyDB is a database cluster.
type XMyDB struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   XMyDBSpec   `json:"spec"`
	Status XMyDBStatus `json:"status,omitempty"`
}

// XMyDBSpec is the desired state of an XMyDB.
type XMyDBSpec struct {
	// Version of the database engine.
	// +kubebuilder:default="17.2"
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="version is immutable"
	Version string `json:"version"`

	// Replicas the database cluster runs.
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=10
	// +optional
	Replicas int32 `json:"replicas,omitempty"`
}

// XMyDBStatus is the observed state of an XMyDB.
type XMyDBStatus struct {
	// Address clients connect to.
	// +optional
	Address string `json:"address,omitempty"`
}
