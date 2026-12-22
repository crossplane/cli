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

package project

import (
	"io/fs"
	"path"
	"strings"

	"github.com/google/go-containerregistry/pkg/name"
	"github.com/spf13/afero"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/yaml"

	"github.com/crossplane/crossplane-runtime/v2/pkg/errors"
	"github.com/crossplane/crossplane-runtime/v2/pkg/xpkg"

	xpv1 "github.com/crossplane/crossplane/apis/v2/apiextensions/v1"
	xpv1alpha1 "github.com/crossplane/crossplane/apis/v2/ops/v1alpha1"
	xpmetav1 "github.com/crossplane/crossplane/apis/v2/pkg/meta/v1"
	xpkgv1 "github.com/crossplane/crossplane/apis/v2/pkg/v1"

	devv1alpha1 "github.com/crossplane/cli/v2/apis/dev/v1alpha1"
)

// PipelineOCIReferencesMinCrossplaneVersion is the default Crossplane version
// constraint when pipelines reference functions by OCI reference.
const PipelineOCIReferencesMinCrossplaneVersion = ">=v2.5.0-rc.1"

//nolint:gochecknoglobals // These are constants.
var (
	specPipeline     = []string{"spec", "pipeline"}
	templatePipeline = []string{"spec", "operationTemplate", "spec", "pipeline"}

	// pipelineFields maps each kind that has a function pipeline to the path
	// of the pipeline in its manifest.
	pipelineFields = map[schema.GroupVersionKind][]string{
		xpv1.CompositionGroupVersionKind:          specPipeline,
		xpv1alpha1.OperationGroupVersionKind:      specPipeline,
		xpv1alpha1.WatchOperationGroupVersionKind: templatePipeline,
		xpv1alpha1.CronOperationGroupVersionKind:  templatePipeline,
	}
)

// EmbeddedFunctionPath returns the path a pipeline step's function field uses
// to reference the named embedded function, for example
// "./functions/my-function".
func EmbeddedFunctionPath(proj *devv1alpha1.Project, fnName string) string {
	return "./" + path.Join(proj.Spec.Paths.Functions, fnName)
}

// EmbeddedFunctionRepository returns the OCI repository the named embedded
// function is built as.
func EmbeddedFunctionRepository(proj *devv1alpha1.Project, fnName string) string {
	return proj.Spec.Repository + "_" + fnName
}

// validatePipelineSteps validates that the steps of all operation and
// composition pipelines in fsys use valid references.
func validatePipelineSteps(fsys afero.Fs, proj *devv1alpha1.Project, fns []devv1alpha1.Function, useOCIRefs bool) error {
	// Build a set of valid function names - the in-cluster names for functions
	// the project depedns on, plus the in-cluster names of our embedded
	// functions when not using OCI refs.
	//
	// If OCI refs are in use, also build the set of valid function embedded
	// paths.
	fnNames := make(map[string]bool)
	fnPaths := make(map[string]bool)
	for _, dep := range proj.Spec.Dependencies {
		if dep.Type != devv1alpha1.DependencyTypeXpkg || dep.Xpkg == nil || dep.Xpkg.APIOnly {
			continue
		}
		if dep.Xpkg.APIVersion != xpkgv1.SchemeGroupVersion.String() || dep.Xpkg.Kind != xpkgv1.FunctionKind {
			continue
		}
		fnName, err := functionName(dep.Xpkg.Package)
		if err != nil {
			return err
		}
		fnNames[fnName] = true
	}
	for _, fn := range fns {
		if useOCIRefs {
			fnPaths[EmbeddedFunctionPath(proj, fn.Name())] = true
		} else {
			fnName, err := functionName(EmbeddedFunctionRepository(proj, fn.Name()))
			if err != nil {
				return err
			}
			fnNames[fnName] = true
		}
	}

	return walkPipelines(fsys, func(_ string, u *unstructured.Unstructured, _ []string, steps []any) error {
		for _, s := range steps {
			step, _ := s.(map[string]any)
			stepName, _ := step["step"].(string)

			if err := validatePipelineStep(step, fnNames, fnPaths, useOCIRefs); err != nil {
				return errors.Wrapf(err, "invalid pipeline step %q in %s %q", stepName, u.GetKind(), u.GetName())
			}
		}
		return nil
	})
}

func functionName(repository string) (string, error) {
	repo, err := name.NewRepository(repository, name.StrictValidation)
	if err != nil {
		return "", errors.Wrapf(err, "cannot parse function repository %q", repository)
	}
	return xpkg.ToDNSLabel(repo.RepositoryStr()), nil
}

func validatePipelineStep(step map[string]any, fnNames map[string]bool, fnPaths map[string]bool, useOCIRefs bool) error {
	fnRef, _, _ := unstructured.NestedString(step, "functionRef", "name")
	fn, _ := step["function"].(string)

	if fnRef != "" && !fnNames[fnRef] {
		return errors.Errorf("function %q is not a project dependency", fnRef)
	}

	if fn != "" && !useOCIRefs {
		return errors.New("function referenced by OCI ref but enablePipelineOCIReferences is not enabled")
	}

	if strings.HasPrefix(fn, "./") && !fnPaths[fn] {
		return errors.Errorf("%q is not an embedded function", fn)
	}

	return nil
}

// rewritePipelines rewrites references to embedded function paths to OCI digest
// references based on the embedded functions in fns and their built dependency
// representations in deps.
func rewritePipelines(fsys afero.Fs, proj *devv1alpha1.Project, fns []devv1alpha1.Function, deps []xpmetav1.Dependency) error {
	refs := make(map[string]string, len(fns)) // Embedded function path -> OCI reference.
	for i, fn := range fns {
		refs[EmbeddedFunctionPath(proj, fn.Name())] = *deps[i].Package + "@" + deps[i].Version
	}

	return walkPipelines(fsys, func(p string, u *unstructured.Unstructured, field []string, steps []any) error {
		for _, s := range steps {
			step, _ := s.(map[string]any)
			fn, _ := step["function"].(string)
			if ref, ok := refs[fn]; ok {
				step["function"] = ref
			}
		}
		if err := unstructured.SetNestedSlice(u.Object, steps, field...); err != nil {
			return errors.Wrapf(err, "failed to update pipeline of %s %q", u.GetKind(), u.GetName())
		}
		out, err := yaml.Marshal(u.Object)
		if err != nil {
			return errors.Wrapf(err, "failed to marshal %s %q", u.GetKind(), u.GetName())
		}
		return errors.Wrapf(afero.WriteFile(fsys, p, out, 0o644), "failed to write file %q", p)
	})
}

// walkPipelines calls fn for each manifest in fsys that has a function
// pipeline, passing the manifest's path, the manifest, the path of its pipeline
// field, and the pipeline's steps.
func walkPipelines(fsys afero.Fs, fn func(p string, u *unstructured.Unstructured, field []string, steps []any) error) error {
	return afero.Walk(fsys, "/", func(p string, info fs.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return err
		}
		bs, err := afero.ReadFile(fsys, p)
		if err != nil {
			return errors.Wrapf(err, "failed to read file %q", p)
		}
		u := &unstructured.Unstructured{}
		if err := yaml.Unmarshal(bs, &u.Object); err != nil {
			return errors.Wrapf(err, "failed to parse file %q", p)
		}
		field, ok := pipelineFields[u.GroupVersionKind()]
		if !ok {
			return nil
		}
		steps, found, err := unstructured.NestedSlice(u.Object, field...)
		if err != nil || !found {
			return errors.Wrapf(err, "failed to read pipeline of %s %q", u.GetKind(), u.GetName())
		}
		return fn(p, u, field, steps)
	})
}
