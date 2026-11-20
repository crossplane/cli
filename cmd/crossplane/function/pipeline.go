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

package function

import (
	"github.com/spf13/afero"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/yaml"

	"github.com/crossplane/crossplane-runtime/v2/pkg/errors"

	apiextv1 "github.com/crossplane/crossplane/apis/v2/apiextensions/v1"
)

func addStepToComposition(fs afero.Fs, path string, step apiextv1.PipelineStep) error {
	comp, err := readAndUnmarshalComposition(fs, path)
	if err != nil {
		return err
	}

	if err := addCompositionStep(comp, step); err != nil {
		return err
	}

	data, err := marshalComposition(comp)
	if err != nil {
		return errors.Wrap(err, "cannot marshal composition")
	}

	return afero.WriteFile(fs, path, data, 0o644)
}

func addCompositionStep(comp *apiextv1.Composition, step apiextv1.PipelineStep) error {
	for _, s := range comp.Spec.Pipeline {
		if s.Step == step.Step && s.Function == step.Function && ptr.Equal(s.FunctionRef, step.FunctionRef) {
			return nil // already exists
		}
	}

	comp.Spec.Pipeline = append([]apiextv1.PipelineStep{step}, comp.Spec.Pipeline...)
	return nil
}

func readAndUnmarshalComposition(fs afero.Fs, path string) (*apiextv1.Composition, error) {
	data, err := afero.ReadFile(fs, path)
	if err != nil {
		return nil, errors.Wrapf(err, "cannot read composition at %q", path)
	}

	var comp apiextv1.Composition
	if err := yaml.Unmarshal(data, &comp); err != nil {
		return nil, errors.Wrap(err, "cannot unmarshal composition")
	}
	return &comp, nil
}

func marshalComposition(obj any) ([]byte, error) {
	unst, err := runtime.DefaultUnstructuredConverter.ToUnstructured(obj)
	if err != nil {
		return nil, err
	}

	unstructured.RemoveNestedField(unst, "status")
	unstructured.RemoveNestedField(unst, "metadata", "creationTimestamp")

	return yaml.Marshal(unst)
}
