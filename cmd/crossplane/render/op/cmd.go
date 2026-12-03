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

// Package op implements operation rendering using operation functions.
package op

import (
	"cmp"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/alecthomas/kong"
	"github.com/spf13/afero"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	kjson "k8s.io/apimachinery/pkg/runtime/serializer/json"
	"k8s.io/apimachinery/pkg/util/sets"
	"k8s.io/kube-openapi/pkg/spec3"

	"github.com/crossplane/crossplane-runtime/v2/pkg/errors"
	"github.com/crossplane/crossplane-runtime/v2/pkg/logging"

	opsv1alpha1 "github.com/crossplane/crossplane/apis/v2/ops/v1alpha1"
	pkgv1 "github.com/crossplane/crossplane/apis/v2/pkg/v1"

	"github.com/crossplane/cli/v2/cmd/crossplane/render/contextfn"
	"github.com/crossplane/cli/v2/internal/async"
	"github.com/crossplane/cli/v2/internal/config"
	"github.com/crossplane/cli/v2/internal/containerruntime"
	"github.com/crossplane/cli/v2/internal/dependency"
	"github.com/crossplane/cli/v2/internal/project"
	"github.com/crossplane/cli/v2/internal/project/functions"
	"github.com/crossplane/cli/v2/internal/project/projectfile"
	"github.com/crossplane/cli/v2/internal/schemas/generator"
	"github.com/crossplane/cli/v2/internal/schemas/manager"
	"github.com/crossplane/cli/v2/internal/schemas/runner"
	"github.com/crossplane/cli/v2/internal/terminal"
	clixpkg "github.com/crossplane/cli/v2/internal/xpkg"
	"github.com/crossplane/cli/v2/pkg/render"

	_ "embed"
)

//go:embed help/render.md
var helpDetail string

// Cmd arguments and flags for alpha render op subcommand.
type Cmd struct {
	render.EngineFlags `prefix:""`

	// Arguments.
	Operation string `arg:"" help:"A YAML file specifying the Operation to render."                                                                                                                                                                predictor:"yaml_file" type:"existingfile"`
	Functions string `arg:"" help:"A YAML file or directory of YAML files specifying the Composition Functions to use to render the XR. Optional when running in a project, or when every pipeline step references its function by OCI reference." optional:""           predictor:"yaml_file_or_directory" type:"path"`

	// Flags. Keep them in alphabetical order.
	ContextFiles           map[string]string `help:"Comma-separated context key-value pairs to pass to the function pipeline. Values must be files containing JSON."                                                                                                mapsep:""               predictor:"file"`
	ContextValues          map[string]string `help:"Comma-separated context key-value pairs to pass to the function pipeline. Values must be JSON. Keys take precedence over --context-files."                                                                      mapsep:""`
	FunctionCredentials    string            `help:"A YAML file or directory of YAML files specifying credentials to use for functions."                                                                                                                            placeholder:"PATH"      predictor:"yaml_file_or_directory" type:"path"`
	FunctionAnnotations    []string          `help:"Override function annotations for all functions. Provide multiple annotations by repeating the argument."                                                                                                       placeholder:"KEY=VALUE" short:"a"`
	FunctionLogs           bool              `help:"Print each function container's logs on stderr after rendering, for debugging operations. Functions that write no output are omitted; sdk-go based functions usually return errors in-band instead of logging." name:"function-logs"`
	IncludeContext         bool              `help:"Include the context in the rendered output as a resource of kind: Context."                                                                                                                                     short:"c"`
	IncludeFullOperation   bool              `help:"Include a direct copy of the input Operation's spec and metadata fields in the rendered output."                                                                                                                short:"o"`
	IncludeFunctionResults bool              `help:"Include informational and warning messages from functions in the rendered output as resources of kind: Result."                                                                                                 short:"r"`
	RequiredResources      []string          `help:"A YAML file or directory of YAML files specifying required resources to pass to the function pipeline. Provide multiple files by repeating the argument."                                                       placeholder:"PATH"      predictor:"yaml_file_or_directory" short:"e"   type:"path"`
	RequiredSchemas        string            `help:"A directory of JSON files specifying OpenAPI schemas to pass to the function pipeline."                                                                                                                         placeholder:"DIR"       predictor:"directory"              type:"path"`
	WatchedResource        string            `help:"A YAML file specifying the watched resource for WatchOperation rendering. The resource is also added to required resources."                                                                                    placeholder:"PATH"      predictor:"yaml_file"              short:"w"   type:"existingfile"`

	CacheDir       string        `env:"CROSSPLANE_XPKG_CACHE" help:"Directory for cached xpkg package contents."          name:"cache-dir"`
	MaxConcurrency uint          `default:"8"                 help:"Maximum concurrency for building embedded functions."`
	ProjectFile    string        `default:"${project_file}"   help:"Path to the project file. Optional."                  optional:""      predictor:"yaml_file" short:"f" type:"path"`
	Timeout        time.Duration `default:"1m"                help:"How long to run before timing out."`

	fs afero.Fs

	// newEngine constructs the render Engine.
	newEngine func(*render.EngineFlags, logging.Logger) render.Engine
}

// Help prints out the help for the alpha render op command.
func (c *Cmd) Help() string {
	return helpDetail
}

// AfterApply implements kong.AfterApply.
func (c *Cmd) AfterApply() error {
	c.fs = afero.NewOsFs()
	c.newEngine = render.NewEngineFromFlags

	return nil
}

// Run alpha render op.
func (c *Cmd) Run(baseCtx context.Context, k *kong.Context, log logging.Logger, sp terminal.SpinnerPrinter, cfg *config.Config) error { //nolint:gocognit // Orchestration is inherently complex.
	ctx, cancel := context.WithTimeout(baseCtx, c.Timeout)
	defer cancel()

	// Load operation (extracts Operation template from CronOperation/WatchOperation)
	op, err := LoadOperation(c.fs, c.Operation)
	if err != nil {
		return err
	}

	if c.needsFunctions(op) && c.Functions == "" {
		return errors.New("functions file is required")
	}

	// Load required resources
	rrs := []unstructured.Unstructured{}
	for _, path := range c.RequiredResources {
		loaded, err := render.LoadRequiredResources(c.fs, path)
		if err != nil {
			return errors.Wrapf(err, "cannot load required resources from %q", path)
		}
		rrs = append(rrs, loaded...)
	}

	// Load required schemas
	rsc := []spec3.OpenAPI{}
	if c.RequiredSchemas != "" {
		rsc, err = render.LoadRequiredSchemas(c.fs, c.RequiredSchemas)
		if err != nil {
			return errors.Wrapf(err, "cannot load required schemas from %q", c.RequiredSchemas)
		}
	}

	// Handle watched resource for WatchOperation rendering
	if c.WatchedResource != "" {
		watched, err := render.LoadRequiredResources(c.fs, c.WatchedResource)
		if err != nil {
			return errors.Wrapf(err, "cannot load watched resource from %q", c.WatchedResource)
		}

		if len(watched) != 1 {
			return errors.Errorf("--watched-resource must contain exactly one resource, got %d", len(watched))
		}

		// Inject selector into all pipeline steps (replicates WatchOperation controller behavior)
		InjectWatchedResource(op, &watched[0])

		// Add to required resources so it can be fetched by functions
		rrs = append(rrs, watched[0])
	}

	// Load functions
	fns, err := c.loadFunctions(ctx, log, sp, cfg, op)
	if err != nil {
		return err
	}

	// Apply global annotation overrides to each function
	if err := render.OverrideFunctionAnnotations(fns, c.FunctionAnnotations); err != nil {
		return errors.Wrap(err, "cannot apply function annotation overrides")
	}

	// Load function credentials
	fcreds := []corev1.Secret{}
	if c.FunctionCredentials != "" {
		fcreds, err = render.LoadCredentials(c.fs, c.FunctionCredentials)
		if err != nil {
			return errors.Wrapf(err, "cannot load function credentials from %q", c.FunctionCredentials)
		}
	}

	c.SetDefaultCrossplaneDockerNetwork(fns)

	sess := render.NewSession(c.EngineFlags, log,
		render.WithEngineFactory(c.newEngine),
		render.WithLeaseDir(containerruntime.DefaultLeaseDir()),
		// Leasing this run and reclaiming dead runs is best effort, and
		// must not change this command's output.
		render.WithWarn(func(err error) {
			log.Debug("Cannot lease this run or reclaim dead runs' Docker resources", "error", err)
		}),
	)

	// If any step uses an OCI ref, check that the engine is using a Crossplane
	// version that supports them.
	for _, step := range op.Spec.Pipeline {
		if step.FunctionRef != nil {
			continue
		}
		if err := sess.CheckOCIFunctionSupport(ctx); err != nil {
			return err
		}
		break
	}

	seedCtx := len(c.ContextValues) > 0 || len(c.ContextFiles) > 0
	captureCtx := c.IncludeContext

	var ctxHandle *contextfn.Handle
	if seedCtx || captureCtx {
		if err := sess.CheckContextSupport(); err != nil {
			return err
		}

		raw, err := render.BuildContextData(c.fs, c.ContextFiles, c.ContextValues)
		if err != nil {
			return errors.Wrap(err, "cannot build context data")
		}

		parsed, err := render.ParseContextData(raw)
		if err != nil {
			return errors.Wrap(err, "cannot parse context data")
		}

		ctxHandle, err = contextfn.Start(ctx, log, parsed)
		if err != nil {
			return errors.Wrap(err, "cannot start context function")
		}
		defer ctxHandle.Stop()

		fns = append(fns, ctxHandle.Function())
		if seedCtx {
			op.Spec.Pipeline = append([]opsv1alpha1.PipelineStep{ctxHandle.OperationSeedStep()}, op.Spec.Pipeline...)
		}
		if captureCtx {
			op.Spec.Pipeline = append(op.Spec.Pipeline, ctxHandle.OperationCaptureStep())
		}
	}

	// Close stops the function runtimes, then removes what Setup created.
	defer func() {
		if err := sess.Close(ctx); err != nil {
			log.Info("Error cleaning up render session", "error", err)
			render.WarnCleanupFailure(k.Stderr, err)
		}
	}()

	// Function logs must be collected on the way out, before Close stops the
	// runtimes and removes their containers (deferred functions run in LIFO
	// order). Rendering may have failed, so collect on a detached context.
	var collector *render.FunctionLogCollector
	if c.FunctionLogs {
		collector = render.NewFunctionLogCollector(log)
		collector.AnnotateFunctions(fns)
		defer func() { //nolint:contextcheck // Intentionally detached collection.
			collectCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			collector.Collect(collectCtx)
			collector.WriteLogs(k.Stderr)
		}()
	}

	fnAddrs, err := sess.Start(ctx, fns)
	if err != nil {
		return err
	}

	// Build and execute the render request.
	in := render.OperationInputs{
		Operation:           op,
		FunctionAddrs:       fnAddrs,
		RequiredResources:   rrs,
		RequiredSchemas:     rsc,
		FunctionCredentials: fcreds,
	}
	req, err := render.BuildOperationRequest(in)
	if err != nil {
		return errors.Wrap(err, "cannot build render request")
	}

	rsp, err := sess.Render(ctx, req)
	if err != nil {
		return errors.Wrap(err, "cannot render operation")
	}

	operationOut := rsp.GetOperation()
	if operationOut == nil {
		return errors.New("render response does not contain an operation output")
	}

	out, err := render.ParseOperationResponse(operationOut)
	if err != nil {
		return errors.Wrap(err, "cannot parse render response")
	}

	if captureCtx && ctxHandle != nil {
		if s := ctxHandle.Captured(); s != nil {
			out.Context = &unstructured.Unstructured{Object: map[string]any{
				"apiVersion": "render.crossplane.io/v1beta1",
				"kind":       "Context",
				"fields":     s.AsMap(),
			}}
		}
	}

	// Output results
	s := kjson.NewSerializerWithOptions(kjson.DefaultMetaFactory, nil, nil, kjson.SerializerOptions{Yaml: true})

	// Only include spec when IncludeFullOperation flag is set
	if c.IncludeFullOperation && out.Operation != nil {
		out.Operation.Spec = *op.Spec.DeepCopy()
	}

	// Replace condition timestamps in the operation and any applied resources with a
	// stable value.
	if err := render.ReplaceConditionTimestamps(out.Operation); err != nil {
		return errors.Wrap(err, "cannot replace condition timestamps in operation")
	}
	for i, ar := range out.AppliedResources {
		if err := render.ReplaceConditionTimestamps(&out.AppliedResources[i]); err != nil {
			return errors.Wrapf(err, "cannot replace condition timestamps in applied resource %s", ar.GetName())
		}
	}

	// Always output the Operation (with metadata and status, optionally with spec)
	if out.Operation != nil {
		_, _ = fmt.Fprintln(k.Stdout, "---")
		if err := s.Encode(out.Operation, k.Stdout); err != nil {
			return errors.Wrapf(err, "cannot marshal operation %q to YAML", op.GetName())
		}
	}

	// Output applied resources
	for _, res := range out.AppliedResources {
		_, _ = fmt.Fprintln(k.Stdout, "---")
		if err := s.Encode(&res, k.Stdout); err != nil {
			return errors.Wrap(err, "cannot marshal applied resource to YAML")
		}
	}

	// Output results if requested
	if c.IncludeFunctionResults {
		for _, res := range out.Results {
			_, _ = fmt.Fprintln(k.Stdout, "---")
			if err := s.Encode(&res, k.Stdout); err != nil {
				return errors.Wrap(err, "cannot marshal result to YAML")
			}
		}
	}

	if c.IncludeContext && out.Context != nil {
		_, _ = fmt.Fprintln(k.Stdout, "---")
		if err := s.Encode(out.Context, k.Stdout); err != nil {
			return errors.Wrap(err, "cannot marshal context to YAML")
		}
	}

	return nil
}

func (c *Cmd) needsFunctions(op *opsv1alpha1.Operation) bool {
	if isProj, err := projectfile.IsProjectFile(c.fs, c.ProjectFile); err == nil && isProj {
		return false
	}

	for _, step := range op.Spec.Pipeline {
		if step.FunctionRef != nil {
			return true
		}
	}

	return false
}

func (c *Cmd) loadFunctions(ctx context.Context, log logging.Logger, sp terminal.SpinnerPrinter, cfg *config.Config, op *opsv1alpha1.Operation) ([]pkgv1.Function, error) {
	ociRefs := make([]string, 0, len(op.Spec.Pipeline))
	for _, step := range op.Spec.Pipeline {
		if step.FunctionRef != nil {
			continue
		}
		ociRefs = append(ociRefs, step.Function)
	}

	// Load named functions from the functions file or project if required. When
	// all steps use OCI refs we don't need named functions.
	var fns []pkgv1.Function
	if c.Functions != "" || len(ociRefs) < len(op.Spec.Pipeline) {
		namedFns, err := c.loadNamedFunctions(ctx, log, sp, cfg)
		if err != nil {
			return nil, err
		}
		fns = namedFns
	}

	// Convert OCI refs into synthetic functions the render engine can use.
	ociFns, err := render.OCIRefsToFunctions(ociRefs)
	if err != nil {
		return nil, errors.Wrapf(err, "cannot load functions referenced by Operation %q", op.GetName())
	}

	// If the user specified OCI ref functions in their functions file, those
	// take precedence over the ones we create automatically.
	names := sets.NewString()
	for _, fn := range fns {
		names.Insert(fn.Name)
	}
	for _, fn := range ociFns {
		if names.Has(fn.Name) {
			continue
		}
		fns = append(fns, fn)
	}

	return fns, nil
}

func (c *Cmd) loadNamedFunctions(ctx context.Context, log logging.Logger, sp terminal.SpinnerPrinter, cfg *config.Config) ([]pkgv1.Function, error) {
	if c.Functions != "" {
		fns, err := render.LoadFunctions(c.fs, c.Functions)
		if err != nil {
			return nil, errors.Wrapf(err, "cannot load functions from %q", c.Functions)
		}
		return fns, nil
	}

	projFilePath, err := filepath.Abs(c.ProjectFile)
	if err != nil {
		return nil, errors.Wrap(err, "cannot determine project file path")
	}
	log.Debug("Loading functions from project", "project-file", projFilePath)

	projDir := filepath.Dir(projFilePath)
	projFS := afero.NewBasePathFs(afero.NewOsFs(), projDir)
	proj, err := projectfile.Parse(projFS, filepath.Base(projFilePath))
	if err != nil {
		return nil, errors.Wrapf(err, "cannot parse project file %q", projFilePath)
	}

	xpkgClient, err := clixpkg.NewClient(clixpkg.WithCacheDir(afero.NewOsFs(), cmp.Or(c.CacheDir, dependency.DefaultCacheDir())), clixpkg.WithImageConfigs(proj.Spec.ImageConfigs))
	if err != nil {
		return nil, errors.Wrap(err, "cannot create xpkg client")
	}

	// Built here rather than alongside the schema manager below so the
	// dependency manager generates dependency schemas the same way.
	generators := generator.AllLanguages(
		generator.WithGoModelAccessors(cfg.Features.GenerateGoModelAccessors),
		generator.WithGoRuntimeObjects(cfg.Features.GenerateGoRuntimeObjects),
		generator.WithGoRequiredObjectFields(cfg.Features.GenerateGoRequiredObjectFields),
	)

	depMgr := dependency.NewManager(proj, projFS,
		dependency.WithProjectFile(filepath.Base(projFilePath)),
		dependency.WithSchemaGenerators(generators),
		dependency.WithXpkgClient(xpkgClient),
	)

	var fns []pkgv1.Function
	if err := sp.WrapWithSuccessSpinner("Resolving function dependencies", func() error {
		var err error
		fns, err = project.LoadFunctionDependencies(depMgr, proj)
		return err
	}); err != nil {
		return nil, errors.Wrap(err, "cannot load project functions")
	}

	if err := sp.WrapAsyncWithSuccessSpinners(func(ch async.EventChannel) error {
		schemasFS := afero.NewBasePathFs(projFS, proj.Spec.Paths.Schemas)
		schemaRunner := runner.NewRealSchemaRunner(runner.WithImageConfig(proj.Spec.ImageConfigs))
		schemaMgr := manager.New(schemasFS, generators, schemaRunner)

		// The builder may decompress function runtime tarballs into this
		// directory; the built images read from it lazily, so we remove it only
		// after they have been written to the daemon below.
		tempDir, err := os.MkdirTemp("", "crossplane-build-")
		if err != nil {
			return errors.Wrap(err, "failed to create temporary build directory")
		}
		defer os.RemoveAll(tempDir) //nolint:errcheck // Best-effort cleanup of temporary files.

		b := project.NewBuilder(
			project.BuildWithMaxConcurrency(c.MaxConcurrency),
			project.BuildWithFunctionIdentifier(functions.DefaultIdentifier),
			project.BuildWithSchemaManager(schemaMgr),
			project.BuildWithDependencyManager(depMgr),
			project.BuildWithTempDir(tempDir),
			project.BuildWithBaseImageCacheDir(functions.DefaultBaseImageCacheDir()),
		)

		imgMap, _, err := b.Build(ctx, proj, projFS,
			project.BuildWithLogger(log),
			project.BuildWithEventChannel(ch),
		)
		if err != nil {
			return err
		}

		embeddedFns, err := project.EmbeddedFunctionsToDaemon(ctx, imgMap)
		fns = append(fns, embeddedFns...)
		return err
	}); err != nil {
		return nil, errors.Wrap(err, "cannot build embedded functions")
	}

	return fns, nil
}
