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
	"testing"

	"github.com/google/go-cmp/cmp"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	opsv1alpha1 "github.com/crossplane/crossplane/apis/v2/ops/v1alpha1"
)

func TestInjectWatchedResource(t *testing.T) {
	type args struct {
		op      *opsv1alpha1.Operation
		watched *unstructured.Unstructured
	}

	sn := "cool-secret"
	sns := "default"

	cases := map[string]struct {
		reason string
		args   args
		want   *opsv1alpha1.Operation
	}{
		"InjectIntoAllSteps": {
			reason: "Should inject the watched resource selector into all pipeline steps",
			args: args{
				op: &opsv1alpha1.Operation{
					Spec: opsv1alpha1.OperationSpec{
						Mode: opsv1alpha1.OperationModePipeline,
						Pipeline: []opsv1alpha1.PipelineStep{
							{
								Step: "step-one",
								FunctionRef: &opsv1alpha1.FunctionReference{
									Name: "fn-one",
								},
							},
							{
								Step: "step-two",
								FunctionRef: &opsv1alpha1.FunctionReference{
									Name: "fn-two",
								},
							},
						},
					},
				},
				watched: &unstructured.Unstructured{
					Object: map[string]any{
						"apiVersion": "v1",
						"kind":       "Secret",
						"metadata": map[string]any{
							"name":      "cool-secret",
							"namespace": "default",
						},
					},
				},
			},
			want: &opsv1alpha1.Operation{
				Spec: opsv1alpha1.OperationSpec{
					Mode: opsv1alpha1.OperationModePipeline,
					Pipeline: []opsv1alpha1.PipelineStep{
						{
							Step: "step-one",
							FunctionRef: &opsv1alpha1.FunctionReference{
								Name: "fn-one",
							},
							Requirements: &opsv1alpha1.FunctionRequirements{
								RequiredResources: []opsv1alpha1.RequiredResourceSelector{
									{
										RequirementName: opsv1alpha1.RequirementNameWatchedResource,
										APIVersion:      "v1",
										Kind:            "Secret",
										Name:            &sn,
										Namespace:       &sns,
									},
								},
							},
						},
						{
							Step: "step-two",
							FunctionRef: &opsv1alpha1.FunctionReference{
								Name: "fn-two",
							},
							Requirements: &opsv1alpha1.FunctionRequirements{
								RequiredResources: []opsv1alpha1.RequiredResourceSelector{
									{
										RequirementName: opsv1alpha1.RequirementNameWatchedResource,
										APIVersion:      "v1",
										Kind:            "Secret",
										Name:            &sn,
										Namespace:       &sns,
									},
								},
							},
						},
					},
				},
			},
		},
		"ClusterScopedResource": {
			reason: "Should not set namespace for cluster-scoped resources",
			args: args{
				op: &opsv1alpha1.Operation{
					Spec: opsv1alpha1.OperationSpec{
						Mode: opsv1alpha1.OperationModePipeline,
						Pipeline: []opsv1alpha1.PipelineStep{
							{
								Step: "test-step",
								FunctionRef: &opsv1alpha1.FunctionReference{
									Name: "test-fn",
								},
							},
						},
					},
				},
				watched: &unstructured.Unstructured{
					Object: map[string]any{
						"apiVersion": "v1",
						"kind":       "Node",
						"metadata": map[string]any{
							"name": "my-node",
						},
					},
				},
			},
			want: &opsv1alpha1.Operation{
				Spec: opsv1alpha1.OperationSpec{
					Mode: opsv1alpha1.OperationModePipeline,
					Pipeline: []opsv1alpha1.PipelineStep{
						{
							Step: "test-step",
							FunctionRef: &opsv1alpha1.FunctionReference{
								Name: "test-fn",
							},
							Requirements: &opsv1alpha1.FunctionRequirements{
								RequiredResources: []opsv1alpha1.RequiredResourceSelector{
									{
										RequirementName: opsv1alpha1.RequirementNameWatchedResource,
										APIVersion:      "v1",
										Kind:            "Node",
										Name:            new("my-node"),
									},
								},
							},
						},
					},
				},
			},
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			InjectWatchedResource(tc.args.op, tc.args.watched)
			if diff := cmp.Diff(tc.want, tc.args.op); diff != "" {
				t.Errorf("\n%s\nInjectWatchedResource(...): -want, +got:\n%s", tc.reason, diff)
			}
		})
	}
}
