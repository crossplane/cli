/*
Copyright 2023 The Crossplane Authors.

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

// Package xr implements composite resource (XR) rendering.
package xr

import (
	"cmp"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"dario.cat/mergo"
	"github.com/alecthomas/kong"
	"github.com/spf13/afero"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	kruntime "k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/serializer/json"
	"k8s.io/apimachinery/pkg/util/sets"
	"k8s.io/kube-openapi/pkg/spec3"
	"k8s.io/utils/ptr"

	"github.com/crossplane/crossplane-runtime/v2/pkg/errors"
	"github.com/crossplane/crossplane-runtime/v2/pkg/logging"
	"github.com/crossplane/crossplane-runtime/v2/pkg/resource/unstructured/composed"
	"github.com/crossplane/crossplane-runtime/v2/pkg/xcrd"
	runtimexpkg "github.com/crossplane/crossplane-runtime/v2/pkg/xpkg"

	apiextensionsv1 "github.com/crossplane/crossplane/apis/v2/apiextensions/v1"
	pkgv1 "github.com/crossplane/crossplane/apis/v2/pkg/v1"

	"github.com/crossplane/cli/v2/cmd/crossplane/render/contextfn"
	"github.com/crossplane/cli/v2/internal/config"
	"github.com/crossplane/cli/v2/internal/containerruntime"
	"github.com/crossplane/cli/v2/internal/dependency"
	"github.com/crossplane/cli/v2/internal/project"
	"github.com/crossplane/cli/v2/internal/project/projectfile"
	"github.com/crossplane/cli/v2/internal/terminal"
	clixpkg "github.com/crossplane/cli/v2/internal/xpkg"
	"github.com/crossplane/cli/v2/pkg/render"
	xrpkg "github.com/crossplane/cli/v2/pkg/xr"

	_ "embed"
)

//go:embed help/render.md
var helpDetail string

// Cmd arguments and flags for the `render xr` subcommand.
type Cmd struct {
	render.EngineFlags `prefix:""`

	// Arguments.
	CompositeResource string `arg:"" help:"A YAML file specifying the composite resource (XR) to render."                                                                                                                                                  predictor:"yaml_file" type:"existingfile"`
	Composition       string `arg:"" help:"A YAML file specifying the Composition to use to render the XR. Must be mode: Pipeline."                                                                                                                        predictor:"yaml_file" type:"existingfile"`
	Functions         string `arg:"" help:"A YAML file or directory of YAML files specifying the Composition Functions to use to render the XR. Optional when running in a project, or when every pipeline step references its function by OCI reference." optional:""           predictor:"yaml_file_or_directory" type:"path"`

	// Flags. Keep them in alphabetical order.
	ContextFiles                     map[string]string `help:"Comma-separated context key-value pairs to pass to the Function pipeline. Values must be files containing JSON/YAML."                                                                                         mapsep:""               predictor:"file"`
	ContextValues                    map[string]string `help:"Comma-separated context key-value pairs to pass to the Function pipeline. Values must be JSON/YAML. Keys take precedence over --context-files."                                                               mapsep:""`
	EnableFunctionControlledDeletion bool              `help:"Render as Crossplane does with --enable-function-controlled-deletion, which enables Composition deletion policies. Requires Crossplane v2.5.0 or later."`
	IncludeFunctionResults           bool              `help:"Include informational and warning messages from Functions in the rendered output as resources of kind: Result."                                                                                               short:"r"`
	IncludeDeletedResources          bool              `help:"Include the composed resources Crossplane deleted in the rendered output as resources of kind: DeletedResource."`
	IncludeFullXR                    bool              `help:"Include a direct copy of the input XR's spec and metadata fields in the rendered output."                                                                                                                     short:"x"`
	ObservedResources                string            `help:"A YAML file or directory of YAML files specifying the observed state of composed resources."                                                                                                                  placeholder:"PATH"      predictor:"yaml_file_or_directory" short:"o"   type:"path"`
	ExtraResources                   []string          `help:"A YAML file or directory of YAML files specifying required resources (deprecated, use --required-resources). Provide multiple files by repeating the argument."                                               placeholder:"PATH"      predictor:"yaml_file_or_directory" type:"path"`
	RequiredResources                []string          `help:"A YAML file or directory of YAML files specifying required resources to pass to the Function pipeline. Provide multiple files by repeating the argument."                                                     placeholder:"PATH"      predictor:"yaml_file_or_directory" short:"e"   type:"path"`
	RequiredSchemas                  string            `help:"A directory of JSON files specifying OpenAPI v3 schemas (from kubectl get --raw /openapi/v3/<group-version>)."                                                                                                placeholder:"DIR"       predictor:"directory"              short:"s"   type:"path"`
	IncludeContext                   bool              `help:"Include the context in the rendered output as a resource of kind: Context."                                                                                                                                   short:"c"`
	FunctionCredentials              string            `help:"A YAML file or directory of YAML files specifying credentials to use for Functions to render the XR."                                                                                                         placeholder:"PATH"      predictor:"yaml_file_or_directory" type:"path"`
	FunctionAnnotations              []string          `help:"Override function annotations for all functions. Provide multiple annotations by repeating the argument."                                                                                                     placeholder:"KEY=VALUE" short:"a"`
	FunctionLogs                     bool              `help:"Print each function container's logs on stderr after rendering, for debugging compositions. Omits functions that write no output; sdk-go based functions typically return errors in-band instead of logging." name:"function-logs"`

	CacheDir       string        `env:"CROSSPLANE_XPKG_CACHE"                                                                                      help:"Directory for cached xpkg package contents."          name:"cache-dir"`
	MaxConcurrency uint          `default:"8"                                                                                                      help:"Maximum concurrency for building embedded functions."`
	ProjectFile    string        `help:"Path to the project file or package metadata file (crossplane.yaml). Autodetects the file type."           optional:""                                                 predictor:"yaml_file" short:"f"           type:"path"`
	Timeout        time.Duration `default:"1m"                                                                                                     help:"How long to run before timing out."`
	XRD            string        `help:"A YAML file specifying the CompositeResourceDefinition (XRD) that defines the XR's schema and properties." optional:""                                                 placeholder:"PATH"    type:"existingfile"`

	fs afero.Fs

	// newEngine constructs the render Engine.
	newEngine func(*render.EngineFlags, logging.Logger) render.Engine
}

// Help prints out the help for the render command.
func (c *Cmd) Help() string {
	return helpDetail
}

// AfterApply implements kong.AfterApply.
func (c *Cmd) AfterApply() error {
	c.fs = afero.NewOsFs()
	c.newEngine = render.NewEngineFromFlags

	return nil
}

// Run render.
func (c *Cmd) Run(baseCtx context.Context, k *kong.Context, log logging.Logger, sp terminal.SpinnerPrinter, cfg *config.Config) error { //nolint:gocognit // Orchestration is inherently complex.
	ctx, cancel := context.WithTimeout(baseCtx, c.Timeout)
	defer cancel()

	xr, err := render.LoadCompositeResource(c.fs, c.CompositeResource)
	if err != nil {
		return errors.Wrapf(err, "cannot load composite resource from %q", c.CompositeResource)
	}

	comp, err := render.LoadComposition(c.fs, c.Composition)
	if err != nil {
		return errors.Wrapf(err, "cannot load Composition from %q", c.Composition)
	}

	// Validate that Composition's compositeTypeRef matches the XR's GroupVersionKind.
	xrGVK := xr.GetObjectKind().GroupVersionKind()
	compRef := comp.Spec.CompositeTypeRef

	if compRef.Kind != xrGVK.Kind {
		return errors.Errorf("composition's compositeTypeRef.kind (%s) does not match XR's kind (%s)", compRef.Kind, xrGVK.Kind)
	}

	if compRef.APIVersion != xrGVK.GroupVersion().String() {
		return errors.Errorf("composition's compositeTypeRef.apiVersion (%s) does not match XR's apiVersion (%s)", compRef.APIVersion, xrGVK.GroupVersion().String())
	}

	// check if XR's matchLabels have corresponding label at composition
	xrSelector := xr.GetCompositionSelector()
	if xrSelector != nil {
		for key, value := range xrSelector.MatchLabels {
			compValue, exists := comp.Labels[key]
			if !exists {
				return fmt.Errorf("composition %q is missing required label %q", comp.GetName(), key)
			}

			if compValue != value {
				return fmt.Errorf("composition %q has incorrect value for label %q: want %q, got %q",
					comp.GetName(), key, value, compValue)
			}
		}
	}

	if comp.Spec.Mode != apiextensionsv1.CompositionModePipeline {
		return errors.Errorf("render only supports Composition Function pipelines: Composition %q must use spec.mode: Pipeline", comp.GetName())
	}

	if c.needsFunctions(comp) && c.Functions == "" {
		return errors.New("functions argument is required when not in a project or configuration")
	}

	fns, err := c.loadFunctions(ctx, log, sp, cfg, comp)
	if err != nil {
		return err
	}

	// Apply global annotation overrides to each function
	if err := render.OverrideFunctionAnnotations(fns, c.FunctionAnnotations); err != nil {
		return errors.Wrap(err, "cannot apply function annotation overrides")
	}

	var xrdUnstructured *unstructured.Unstructured
	legacy := false
	if c.XRD != "" {
		xrd, err := render.LoadXRD(c.fs, c.XRD)
		if err != nil {
			return errors.Wrapf(err, "cannot load XRD from %q", c.XRD)
		}
		legacy = ptr.Deref(xrd.Spec.Scope, "") == apiextensionsv1.CompositeResourceScopeLegacyCluster

		if err := xrpkg.ApplyXRDDefaults(xr.GetUnstructured(), xrd); err != nil {
			return errors.Wrapf(err, "cannot apply XRD defaults to XR %q", xr.GetName())
		}

		obj, err := kruntime.DefaultUnstructuredConverter.ToUnstructured(xrd)
		if err != nil {
			return errors.Wrapf(err, "cannot convert XRD %q to unstructured", xrd.GetName())
		}
		xrdUnstructured = &unstructured.Unstructured{Object: obj}
	}

	if w := ignoredDeletionPolicyWarning(xr, comp, legacy, c.EnableFunctionControlledDeletion); w != "" {
		_, _ = fmt.Fprintln(k.Stderr, w)
	}

	fcreds := []corev1.Secret{}
	if c.FunctionCredentials != "" {
		fcreds, err = render.LoadCredentials(c.fs, c.FunctionCredentials)
		if err != nil {
			return errors.Wrapf(err, "cannot load secrets from %q", c.FunctionCredentials)
		}
	}

	ors := []composed.Unstructured{}
	if c.ObservedResources != "" {
		ors, err = render.LoadObservedResources(c.fs, c.ObservedResources)
		if err != nil {
			return errors.Wrapf(err, "cannot load observed composed resources from %q", c.ObservedResources)
		}
	}

	rrs := []unstructured.Unstructured{}
	for _, path := range c.RequiredResources {
		loaded, err := render.LoadRequiredResources(c.fs, path)
		if err != nil {
			return errors.Wrapf(err, "cannot load required resources from %q", path)
		}
		rrs = append(rrs, loaded...)
	}

	for _, path := range c.ExtraResources {
		loaded, err := render.LoadRequiredResources(c.fs, path)
		if err != nil {
			return errors.Wrapf(err, "cannot load extra resources from %q", path)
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

	c.SetDefaultCrossplaneDockerNetwork(fns)

	c.FunctionControlledDeletion = c.EnableFunctionControlledDeletion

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
	for _, step := range comp.Spec.Pipeline {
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
			comp.Spec.Pipeline = append([]apiextensionsv1.PipelineStep{ctxHandle.CompositeSeedStep()}, comp.Spec.Pipeline...)
		}
		if captureCtx {
			comp.Spec.Pipeline = append(comp.Spec.Pipeline, ctxHandle.CompositeCaptureStep())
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
	in := render.CompositionInputs{
		CompositeResource:   xr,
		Composition:         comp,
		FunctionAddrs:       fnAddrs,
		ObservedResources:   ors,
		RequiredResources:   rrs,
		RequiredSchemas:     rsc,
		FunctionCredentials: fcreds,
		XRD:                 xrdUnstructured,
	}
	req, err := render.BuildCompositeRequest(in)
	if err != nil {
		return errors.Wrap(err, "cannot build render request")
	}

	rsp, err := sess.Render(ctx, req)
	if err != nil {
		return errors.Wrap(err, "cannot render composite resource")
	}

	compositeOut := rsp.GetComposite()
	if compositeOut == nil {
		return errors.New("render response does not contain a composite output")
	}

	out, err := render.ParseCompositeResponse(compositeOut)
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

	s := json.NewSerializerWithOptions(json.DefaultMetaFactory, nil, nil, json.SerializerOptions{Yaml: true})

	if c.IncludeFullXR {
		// Make our best effort to merge the composition pipeline's changes into
		// the original XR. Note that this may not be 100% accurate, since we
		// don't know how the apiserver would merge lists.
		updatedXR := xr.DeepCopy()
		if err := mergo.Merge(&updatedXR.Object, out.CompositeResource.Object, mergo.WithOverride); err != nil {
			return errors.Wrap(err, "cannot merge updated XR")
		}
		// Crossplane removes its finalizer from a deleted XR when it's done
		// deleting it, but the merge above keeps the input XR's finalizer. Take
		// the rendered finalizers as they are.
		if xr.GetDeletionTimestamp() != nil {
			updatedXR.SetFinalizers(out.CompositeResource.GetFinalizers())
		}
		out.CompositeResource = updatedXR
	}

	// Replace condition timestamps in the XR and any composed resources with a
	// stable value.
	if err := render.ReplaceConditionTimestamps(&out.CompositeResource.Unstructured); err != nil {
		return errors.Wrap(err, "cannot replace condition timestamps in xr")
	}
	for i, cr := range out.ComposedResources {
		if err := render.ReplaceConditionTimestamps(&out.ComposedResources[i].Unstructured); err != nil {
			return errors.Wrapf(err, "cannot replace condition timestamps in composed resource %s", cr.GetName())
		}
	}

	// Sort composite resources by composition-resource-name to ensure stable
	// output across runs.
	slices.SortStableFunc(out.ComposedResources, func(a, b composed.Unstructured) int {
		nameA, nameB := "", ""
		if anns := a.GetAnnotations(); anns != nil {
			nameA = anns[xcrd.AnnotationKeyCompositionResourceName]
		}
		if anns := b.GetAnnotations(); anns != nil {
			nameB = anns[xcrd.AnnotationKeyCompositionResourceName]
		}

		return strings.Compare(nameA, nameB)
	})

	_, _ = fmt.Fprintln(k.Stdout, "---")
	if err := s.Encode(out.CompositeResource, k.Stdout); err != nil {
		return errors.Wrapf(err, "cannot marshal composite resource %q to YAML", xr.GetName())
	}

	for i := range out.ComposedResources {
		_, _ = fmt.Fprintln(k.Stdout, "---")
		if err := s.Encode(&out.ComposedResources[i], k.Stdout); err != nil {
			return errors.Wrapf(err, "cannot marshal composed resource %q to YAML", out.ComposedResources[i].GetAnnotations()[xcrd.AnnotationKeyCompositionResourceName])
		}
	}

	if c.IncludeDeletedResources {
		// Crossplane deletes composed resources in no particular order. Sort
		// them by composition-resource-name, like composed resources, to
		// ensure stable output across runs.
		slices.SortStableFunc(out.DeletedResources, func(a, b unstructured.Unstructured) int {
			na, _, _ := unstructured.NestedString(a.Object, "resource", "metadata", "annotations", xcrd.AnnotationKeyCompositionResourceName)
			nb, _, _ := unstructured.NestedString(b.Object, "resource", "metadata", "annotations", xcrd.AnnotationKeyCompositionResourceName)
			return strings.Compare(na, nb)
		})

		for i := range out.DeletedResources {
			_, _ = fmt.Fprintln(k.Stdout, "---")
			if err := s.Encode(&out.DeletedResources[i], k.Stdout); err != nil {
				return errors.Wrap(err, "cannot marshal deleted resource to YAML")
			}
		}
	}

	if c.IncludeFunctionResults {
		for i := range out.Results {
			_, _ = fmt.Fprintln(k.Stdout, "---")
			if err := s.Encode(&out.Results[i], k.Stdout); err != nil {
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

func (c *Cmd) needsFunctions(comp *apiextensionsv1.Composition) bool {
	if path, err := c.resolveProjectFile(); err == nil && path != "" {
		return false
	}

	for _, step := range comp.Spec.Pipeline {
		if step.FunctionRef != nil {
			return true
		}
	}

	return false
}

func (c *Cmd) loadFunctions(ctx context.Context, log logging.Logger, sp terminal.SpinnerPrinter, cfg *config.Config, comp *apiextensionsv1.Composition) ([]pkgv1.Function, error) {
	ociRefs := make([]string, 0, len(comp.Spec.Pipeline))
	for _, step := range comp.Spec.Pipeline {
		if step.FunctionRef != nil {
			continue
		}
		ociRefs = append(ociRefs, step.Function)
	}

	// Load named functions from the functions file or project if required. When
	// all steps use OCI refs we don't need named functions.
	var fns []pkgv1.Function
	if c.Functions != "" || len(ociRefs) < len(comp.Spec.Pipeline) {
		namedFns, err := c.loadNamedFunctions(ctx, log, sp, cfg)
		if err != nil {
			return nil, err
		}
		fns = namedFns
	}

	// Convert OCI refs into synthetic functions the render engine can use.
	ociFns, err := render.OCIRefsToFunctions(ociRefs)
	if err != nil {
		return nil, errors.Wrapf(err, "cannot load functions referenced by Composition %q", comp.GetName())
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

	filePath, err := c.resolveProjectFile()
	if err != nil {
		return nil, err
	}

	dir := filepath.Dir(filePath)
	fs := afero.NewBasePathFs(afero.NewOsFs(), dir)
	fileName := filepath.Base(filePath)

	isProject, err := projectfile.IsProjectFile(fs, fileName)
	if err != nil {
		return nil, errors.Wrapf(err, "cannot detect file type of %q", filePath)
	}

	if isProject {
		return c.loadFunctionsFromProject(ctx, log, sp, cfg, fs, filePath, fileName)
	}

	return c.loadFunctionsFromConfiguration(ctx, log, fs, fileName)
}

// resolveProjectFile returns the absolute path of the project or configuration
// file to use. When the user supplied an explicit --project-file, that path is
// used as-is. Otherwise it probes for crossplane-project.yaml and then
// crossplane.yaml in the working directory.
func (c *Cmd) resolveProjectFile() (string, error) {
	if c.ProjectFile != "" {
		return filepath.Abs(c.ProjectFile)
	}

	for _, name := range []string{clixpkg.ProjectFile, runtimexpkg.MetaFile} {
		abs, err := filepath.Abs(name)
		if err != nil {
			return "", errors.Wrapf(err, "cannot determine path for %q", name)
		}
		if _, err := os.Stat(abs); err == nil {
			return abs, nil
		}
	}

	return "", nil
}

func (c *Cmd) loadFunctionsFromProject(ctx context.Context, log logging.Logger, sp terminal.SpinnerPrinter, cfg *config.Config, projFS afero.Fs, projFilePath, projFileName string) ([]pkgv1.Function, error) {
	log.Debug("Loading functions from project", "project-file", projFilePath)

	proj, err := projectfile.Parse(projFS, projFileName)
	if err != nil {
		return nil, errors.Wrapf(err, "cannot parse project file %q", projFilePath)
	}

	xpkgClient, err := clixpkg.NewClient(clixpkg.WithCacheDir(afero.NewOsFs(), cmp.Or(c.CacheDir, dependency.DefaultCacheDir())), clixpkg.WithImageConfigs(proj.Spec.ImageConfigs))
	if err != nil {
		return nil, errors.Wrap(err, "cannot create xpkg client")
	}

	generators := project.SchemaGenerators(proj, cfg)

	depMgr := dependency.NewManager(proj, projFS,
		dependency.WithProjectFile(projFileName),
		dependency.WithSchemaGenerators(generators),
		dependency.WithXpkgClient(xpkgClient),
	)

	fns, _, err := project.LoadFunctions(ctx, proj, projFS, depMgr, project.LoadFunctionsOptions{
		Logger:         log,
		Spinner:        sp,
		Generators:     generators,
		MaxConcurrency: c.MaxConcurrency,
	})
	return fns, err
}

func (c *Cmd) loadFunctionsFromConfiguration(ctx context.Context, log logging.Logger, cfgFS afero.Fs, cfgFileName string) ([]pkgv1.Function, error) {
	log.Debug("Loading functions from configuration file", "configuration-file", cfgFileName)

	cfgMeta, err := clixpkg.ParseConfiguration(cfgFS, cfgFileName)
	if err != nil {
		return nil, errors.Wrapf(err, "cannot parse configuration file %q", cfgFileName)
	}

	client, err := clixpkg.NewClient(clixpkg.WithCacheDir(afero.NewOsFs(), cmp.Or(c.CacheDir, dependency.DefaultCacheDir())))
	if err != nil {
		return nil, errors.Wrap(err, "cannot create xpkg client")
	}

	fns, err := clixpkg.ResolveConfigurationFunctions(ctx, cfgMeta, client)
	if err != nil {
		return nil, errors.Wrap(err, "cannot resolve function dependencies from configuration file")
	}

	return fns, nil
}
