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

// OperationTest describes a suite of operation test cases: each renders an
// Operation through a function pipeline. Paths in spec.tests[*].inputs are
// resolved relative to the directory containing the OperationTest YAML
// file.
//
// +kubebuilder:object:root=true
// +kubebuilder:resource:scope=Cluster,categories=crossplane
type OperationTest struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec OperationTestSpec `json:"spec"`
}

// OperationTestSpec defines an OperationTest.
type OperationTestSpec struct {
	// Tests are the operation test cases defined by this test suite
	// file. Each test case has its own inputs and is executed
	// independently.
	//
	// +kubebuilder:validation:MinItems=1
	Tests []OperationTestCase `json:"tests"`
}

// OperationTestCase is one operation test case within an OperationTest's spec.tests list.
type OperationTestCase struct {
	// Name is the human-readable name of this test case.
	//
	// +kubebuilder:validation:XValidation:rule="self.trim() != ''",message="must not be blank"
	Name string `json:"name"`

	// Inputs are the inputs handed to the render pipeline for this test case.
	Inputs OperationTestInputs `json:"inputs"`
}

// OperationTestInputs are the inputs of an OperationTest test case. They are the
// arguments of `crossplane operation render`, the Operation and the Functions, and
// some of its optional inputs: the required resources, the watched resource, the
// required schemas, the context files and the function credentials.
//
// The other flags of render are not inputs of a test case. --context-values is
// --context-files with the values inline, so it is left out. The flags that say
// how render runs (the Crossplane image, the cache, the timeout) and the ones
// that shape its output are decided by the test run.
type OperationTestInputs struct {
	// Operation is the Operation to render. The Operation must use mode Pipeline.
	Operation Resource `json:"operation"`

	// Functions are the Composition Functions used by the Operation's
	// pipeline. Optional when every pipeline step references its function by
	// OCI reference, or when run in a project, as for render.
	Functions *Resources `json:"functions,omitempty"`

	// RequiredResources are the resources that the Function pipeline asks for
	// (required resources). Optional.
	RequiredResources *Resources `json:"requiredResources,omitempty"`

	// WatchedResource is the resource that triggered the Operation, when it is the
	// one of a WatchOperation, as the --watched-resource flag of render. The
	// functions find it under the reserved name of the watched resource, and it need
	// not be in RequiredResources. Optional.
	WatchedResource *Resource `json:"watchedResource,omitempty"`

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

// OperationTestList is a list of OperationTest objects.
//
// +kubebuilder:object:root=true
type OperationTestList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`

	Items []OperationTest `json:"items"`
}
