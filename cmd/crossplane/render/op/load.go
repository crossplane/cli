/*
Copyright 2025 The Crossplane Authors.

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

package op

import (
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	opsv1alpha1 "github.com/crossplane/crossplane/apis/v2/ops/v1alpha1"
)

// InjectWatchedResource adds a RequiredResourceSelector for the watched resource
// to every pipeline step. This replicates what the WatchOperation controller does
// when creating an Operation from a WatchOperation.
func InjectWatchedResource(op *opsv1alpha1.Operation, watched *unstructured.Unstructured) {
	sel := opsv1alpha1.RequiredResourceSelector{
		RequirementName: opsv1alpha1.RequirementNameWatchedResource,
		APIVersion:      watched.GetAPIVersion(),
		Kind:            watched.GetKind(),
		Name:            new(watched.GetName()),
	}
	if watched.GetNamespace() != "" {
		sel.Namespace = new(watched.GetNamespace())
	}

	for i := range op.Spec.Pipeline {
		step := &op.Spec.Pipeline[i]
		if step.Requirements == nil {
			step.Requirements = &opsv1alpha1.FunctionRequirements{}
		}
		step.Requirements.RequiredResources = append(step.Requirements.RequiredResources, sel)
	}
}
