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

// CompositionTest describes a suite of composition test cases: each renders an
// XR against a Composition through a function pipeline. Paths in
// spec.tests[*].inputs are resolved relative to the directory containing the
// CompositionTest YAML file, so test fixtures stay portable.
//
// +kubebuilder:object:root=true
// +kubebuilder:resource:scope=Cluster,categories=crossplane
type CompositionTest struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec CompositionTestSpec `json:"spec"`
}

// CompositionTestSpec defines a CompositionTest.
type CompositionTestSpec struct {
	// Tests are the composition test cases defined by this test suite
	// file. Each test case has its own inputs and is executed
	// independently.
	//
	// +kubebuilder:validation:MinItems=1
	Tests []CompositionTestCase `json:"tests"`
}

// CompositionTestCase is one composition test case within a
// CompositionTest's spec.tests list.
type CompositionTestCase struct {
	// Name is the human-readable name of this test case.
	//
	// +kubebuilder:validation:XValidation:rule="self.trim() != ''",message="must not be blank"
	Name string `json:"name"`

	// Inputs are the inputs handed to the render pipeline for this test case.
	Inputs CompositionTestInputs `json:"inputs"`
}

// CompositionTestInputs are the inputs of a CompositionTest test case. They are
// the arguments of `crossplane composition render`, the XR, the Composition and
// the Functions, and some of its optional inputs: the XRD, the observed and the
// required resources, the required schemas, the context files and the function
// credentials.
//
// The other flags of render are not inputs of a test case. --context-values is
// --context-files with the values inline, so it is left out. The flags that say
// how render runs (the Crossplane image, the cache, the timeout) and the ones
// that shape its output are decided by the test run.
type CompositionTestInputs struct {
	// XR is the Composite Resource (XR) to render.
	XR Resource `json:"xr"`

	// Composition is the Composition used to render the XR. The
	// Composition must use mode Pipeline.
	Composition Resource `json:"composition"`

	// Functions are the Composition Functions used by the Composition's
	// pipeline. Optional when every pipeline step references its function by
	// OCI reference, or when run in a project, as for render.
	Functions *Resources `json:"functions,omitempty"`

	// XRD is the CompositeResourceDefinition that defines the XR's
	// schema and properties. Optional.
	XRD *Resource `json:"xrd,omitempty"`

	// ObservedResources is the observed state of the composed resources. Optional.
	ObservedResources *Resources `json:"observedResources,omitempty"`

	// RequiredResources are the resources that the Function pipeline asks for
	// (required resources). Optional.
	RequiredResources *Resources `json:"requiredResources,omitempty"`

	// RequiredSchemas is the path to a directory of JSON files with OpenAPI schemas
	// for the Functions. Resolved relative to the directory containing the enclosing
	// test file. Optional.
	//
	// +optional
	// +kubebuilder:validation:XValidation:rule="self.trim() != ''",message="must not be blank"
	RequiredSchemas string `json:"requiredSchemas,omitempty"`

	// ContextFiles are the keys of the context of the Function pipeline, each with
	// the path to a file that has its value, as JSON or YAML. Paths are resolved relative to the
	// directory containing the enclosing test file. Optional.
	//
	// +optional
	// +kubebuilder:validation:MinProperties=1
	// +kubebuilder:validation:XValidation:rule="self.all(k, k.trim() != '' && self[k].trim() != '')",message="keys and paths must not be blank"
	ContextFiles map[string]string `json:"contextFiles,omitempty"`

	// FunctionCredentials are the credentials to use for the Functions. Optional.
	FunctionCredentials *Resources `json:"functionCredentials,omitempty"`
}

// CompositionTestList is a list of CompositionTest objects.
//
// +kubebuilder:object:root=true
type CompositionTestList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`

	Items []CompositionTest `json:"items"`
}
