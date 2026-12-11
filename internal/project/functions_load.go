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
	"context"
	"os"

	"github.com/google/go-containerregistry/pkg/name"
	"github.com/spf13/afero"

	"github.com/crossplane/crossplane-runtime/v2/pkg/errors"
	"github.com/crossplane/crossplane-runtime/v2/pkg/logging"

	pkgv1 "github.com/crossplane/crossplane/apis/v2/pkg/v1"

	devv1alpha1 "github.com/crossplane/cli/v2/apis/dev/v1alpha1"
	"github.com/crossplane/cli/v2/internal/async"
	"github.com/crossplane/cli/v2/internal/dependency"
	"github.com/crossplane/cli/v2/internal/project/functions"
	"github.com/crossplane/cli/v2/internal/schemas/generator"
	"github.com/crossplane/cli/v2/internal/schemas/manager"
	"github.com/crossplane/cli/v2/internal/schemas/runner"
	"github.com/crossplane/cli/v2/internal/terminal"
)

// LoadFunctionsOptions configure LoadFunctions.
type LoadFunctionsOptions struct {
	Logger  logging.Logger
	Spinner terminal.SpinnerPrinter

	// Generators generate the language schemas the embedded functions build
	// against; nil generates none. Pass the ones the dependency manager was
	// built with, so both generate schemas the same way.
	Generators []generator.Interface

	// MaxConcurrency is the most embedded functions built at once.
	MaxConcurrency uint

	// BasePath is the real on-disk base path of projFS, needed to build
	// embedded functions whose runtimes are built with Docker or whose
	// sources are symlinked. Without it the builder falls back to
	// unwrapping projFS, which works only for an afero.BasePathFs.
	BasePath string

	// PipelineOCIReferences builds the project with pipeline OCI references
	// enabled. See BuildWithPipelineOCIReferences.
	PipelineOCIReferences bool
}

// LoadFunctions resolves a project's function dependencies with depMgr and
// builds its embedded functions, loading their images into the docker daemon.
// It returns a Function for each dependency and each embedded function and the
// index digest of each embedded function, as Build does.
func LoadFunctions(ctx context.Context, proj *devv1alpha1.Project, projFS afero.Fs, depMgr *dependency.Manager, o LoadFunctionsOptions) ([]pkgv1.Function, map[string]name.Digest, error) {
	log, sp := o.Logger, o.Spinner

	var fns []pkgv1.Function
	var digests map[string]name.Digest
	if err := sp.WrapWithSuccessSpinner("Resolving function dependencies", func() error {
		var err error
		fns, err = LoadFunctionDependencies(depMgr, proj)
		return err
	}); err != nil {
		return nil, nil, errors.Wrap(err, "cannot load project functions")
	}

	if err := sp.WrapAsyncWithSuccessSpinners(func(ch async.EventChannel) error {
		schemasFS := afero.NewBasePathFs(projFS, proj.Spec.Paths.Schemas)
		schemaRunner := runner.NewRealSchemaRunner(runner.WithImageConfig(proj.Spec.ImageConfigs))
		schemaMgr := manager.New(schemasFS, o.Generators, schemaRunner)

		tempDir, err := os.MkdirTemp("", "crossplane-build-")
		if err != nil {
			return errors.Wrap(err, "failed to create temporary build directory")
		}
		defer os.RemoveAll(tempDir) //nolint:errcheck // Best-effort cleanup of temporary files.

		b := NewBuilder(
			BuildWithMaxConcurrency(o.MaxConcurrency),
			BuildWithFunctionIdentifier(functions.DefaultIdentifier),
			BuildWithSchemaManager(schemaMgr),
			BuildWithDependencyManager(depMgr),
			BuildWithTempDir(tempDir),
			BuildWithBaseImageCacheDir(functions.DefaultBaseImageCacheDir()),
			BuildWithPipelineOCIReferences(o.PipelineOCIReferences),
		)

		buildOpts := []BuildOption{
			BuildWithLogger(log),
			BuildWithEventChannel(ch),
		}
		if o.BasePath != "" {
			buildOpts = append(buildOpts, BuildWithProjectBasePath(o.BasePath))
		}

		imgMap, built, err := b.Build(ctx, proj, projFS, buildOpts...)
		if err != nil {
			return err
		}

		digests = built

		embeddedFns, err := EmbeddedFunctionsToDaemon(ctx, imgMap)
		fns = append(fns, embeddedFns...)
		return err
	}); err != nil {
		return nil, nil, errors.Wrap(err, "cannot build embedded functions")
	}

	return fns, digests, nil
}
