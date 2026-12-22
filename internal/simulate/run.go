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

package simulate

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/alecthomas/kong"
	"github.com/charmbracelet/x/term"
	"github.com/google/go-containerregistry/pkg/name"
	"github.com/spf13/afero"
	corev1 "k8s.io/api/core/v1"
	kerrors "k8s.io/apimachinery/pkg/api/errors"
	un "k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	k8stypes "k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/rest"

	"github.com/crossplane/crossplane-runtime/v2/pkg/errors"
	"github.com/crossplane/crossplane-runtime/v2/pkg/logging"
	runtimexpkg "github.com/crossplane/crossplane-runtime/v2/pkg/xpkg"

	pkgv1 "github.com/crossplane/crossplane/apis/v2/pkg/v1"
	pkgv1beta1 "github.com/crossplane/crossplane/apis/v2/pkg/v1beta1"

	"github.com/crossplane/cli/v2/apis/dev/v1alpha1"
	"github.com/crossplane/cli/v2/internal/async"
	"github.com/crossplane/cli/v2/internal/dependency"
	"github.com/crossplane/cli/v2/internal/diff/client"
	xpclient "github.com/crossplane/cli/v2/internal/diff/client/crossplane"
	k8client "github.com/crossplane/cli/v2/internal/diff/client/kubernetes"
	dp "github.com/crossplane/cli/v2/internal/diff/diffprocessor"
	"github.com/crossplane/cli/v2/internal/diff/ref"
	"github.com/crossplane/cli/v2/internal/diff/renderer"
	dt "github.com/crossplane/cli/v2/internal/diff/result"
	"github.com/crossplane/cli/v2/internal/diffserver"
	"github.com/crossplane/cli/v2/internal/docker"
	"github.com/crossplane/cli/v2/internal/exitcode"
	"github.com/crossplane/cli/v2/internal/kube"
	"github.com/crossplane/cli/v2/internal/plan"
	"github.com/crossplane/cli/v2/internal/project"
	"github.com/crossplane/cli/v2/internal/style"
	"github.com/crossplane/cli/v2/internal/terminal"
	clixpkg "github.com/crossplane/cli/v2/internal/xpkg"
	xprender "github.com/crossplane/cli/v2/pkg/render"
)

// Packages is how a simulation fetches packages. Functions and providers go
// through one set of ImageConfigs, so --image-configs rewrites both.
type Packages struct {
	ICs []pkgv1beta1.ImageConfig
	// Client is set by Run.
	Client runtimexpkg.Client

	// Proj and DepMgr are set for a project.
	Proj   *v1alpha1.Project
	DepMgr *dependency.Manager
}

// planOptions sets up provider diff servers and the XRPlanner, and returns
// the processor options that plan each composite resource's composed
// resources. Namespaced resources without a namespace plan in ns, the
// kubeconfig's namespace. pkgs is the project's, or without a project has
// only ICs and Client. Run stops c.servers when it is set. Planning
// shares the engine's clients' REST mapper and CRD cache, so a run discovers
// the cluster once and fetches each CRD at most once.
func (c *Runner) planOptions(sigCtx context.Context, k *kong.Context, logger logging.Logger, sp terminal.SpinnerPrinter, restCfg *rest.Config, clients *client.Clients, ns string, pkgs *Packages) ([]dp.ProcessorOption, error) {
	rmapper, crds := clients.Core.Mapper, clients.K8sClients.Schema
	kubeClient, err := NewKubeClient(restCfg, rmapper)
	if err != nil {
		return nil, err
	}

	var router Router
	if c.Hooks != nil && c.Hooks.Router != nil {
		router = c.Hooks.Router
	} else {
		c.servers = diffserver.NewManager(pkgs.Client, logger, diffserver.WithSessionID(c.SessionID))
		router = c.servers
	}

	var ensure EnsureFunc
	if c.servers != nil {
		var upfront []diffserver.Input
		switch providerSource(c.Providers, pkgs.Proj != nil) {
		case providersFlag:
			upfront, err = LoadProviderInputs(c.Providers)
			if err != nil {
				return nil, errors.Wrapf(err, "cannot load provider manifests from %q", c.Providers)
			}
		case providersProject:
			images, err := project.LoadProviderDependencies(pkgs.DepMgr, pkgs.Proj)
			if err != nil {
				return nil, errors.Wrap(err, "cannot load the project's provider dependencies")
			}
			upfront = diffserver.Images(images)
		case providersPerXR:
			cache := NewImageCache()
			ensure = func(ctx context.Context, rs []*un.Unstructured) error {
				imgs := RelevantProviderImages(ctx, kubeClient, rmapper, crds, rs, len(pkgs.ICs) > 0, cache, k.Stderr)
				return EnsureServers(ctx, sp, k.Stderr, c.servers, diffserver.Images(imgs))
			}
		}
		if ensure == nil {
			if err := EnsureServers(sigCtx, sp, k.Stderr, c.servers, upfront); err != nil {
				return nil, err
			}
		}
	}

	c.keep = ProviderManaged(sigCtx, rmapper, crds)
	c.xrPlanner = NewXRPlanner(NewPlanner(kubeClient, rmapper, crds, ns, router, c.Timeout), c.keep, ensure)
	return []dp.ProcessorOption{dp.WithAfterXRDiff(c.xrPlanner.AfterXRDiff), dp.WithKeepEqualDiffs(c.keep)}, nil
}

// source is where a simulation's provider diff servers come from.
type source int

const (
	// providersFlag starts the --providers manifests up front.
	providersFlag source = iota
	// providersProject starts the project's provider dependencies up front.
	providersProject
	// providersPerXR starts the providers each composite resource needs as
	// it is simulated.
	providersPerXR
)

// providerSource picks where provider diff servers come from: --providers
// when set, else the project's provider dependencies when there is a
// project, else per composite resource.
func providerSource(providers string, project bool) source {
	switch {
	case providers != "":
		return providersFlag
	case project:
		return providersProject
	default:
		return providersPerXR
	}
}

// noteNoServers prints NoteNoDiffServers to stderr once, for -o
// diff, which has no notes; the other formats carry it in their notes.
func (c *Runner) noteNoServers(k *kong.Context, notes []string) {
	if c.noServersNoted || c.Output != string(renderer.OutputFormatDiff) || !slices.Contains(notes, NoteNoDiffServers) {
		return
	}
	c.noServersNoted = true
	_, _ = fmt.Fprintln(k.Stderr, NoteNoDiffServers)
}

// restConfig returns the cluster to simulate against and the namespace for
// namespaced resources that set none: the hooks' cluster and "default" when
// set, otherwise the kubeconfig's cluster and namespace. Unlike kubectl's
// -n, simulate's -n filters discovered composite resources, so it doesn't
// override this namespace, except for --resource-file inputs, which it
// defaults but doesn't filter.
func (c *Flags) restConfig() (*rest.Config, string, error) {
	if c.Hooks != nil && c.Hooks.RESTConfig != nil {
		return c.Hooks.RESTConfig, "default", nil
	}
	cfg, clientconfig, err := kube.RESTConfig(c.Context, c.Impersonation)
	if err != nil {
		return nil, "", err
	}
	ns, _, err := clientconfig.Namespace()
	if err != nil {
		return nil, "", errors.Wrap(err, "failed to get namespace from kubeconfig")
	}
	return cfg, ns, nil
}

// changedFunctions returns the cluster names of the embedded functions whose
// local build differs from the cluster's Function of the same name. A
// Function is unchanged only when it exists, its package is from the same
// repository, and it pins the local index digest; anything else, including a
// tag-only package, counts as changed.
func changedFunctions(ctx context.Context, rc k8client.ResourceClient, digests map[string]name.Digest) ([]string, error) {
	var changed []string
	for fnName, d := range digests {
		fn, err := rc.GetResource(ctx, pkgv1.FunctionGroupVersionKind, "", fnName)
		if kerrors.IsNotFound(err) {
			changed = append(changed, fnName)
			continue
		}
		if err != nil {
			return nil, errors.Wrapf(err, "cannot get Function %q to check whether embedded function changed", fnName)
		}
		pkg, _, _ := un.NestedString(fn.Object, "spec", "package")
		ref, err := name.NewDigest(pkg)
		if err != nil || ref.Context().Name() != d.Context().Name() || ref.DigestStr() != d.DigestStr() {
			changed = append(changed, fnName)
		}
	}
	slices.Sort(changed)
	return changed, nil
}

// diffCompositions returns the diff simulate runs for Compositions: their
// impact on the composite resources in scope, rendered to k's writers.
// Errors are wrapped with msg.
func (c *Runner) diffCompositions(k *kong.Context, logger logging.Logger, sp terminal.SpinnerPrinter, progress *dp.Progress, proc dp.CompDiffProcessor, comps []*un.Unstructured, msg string) func(context.Context) (outcome, error) {
	return func(ctx context.Context) (outcome, error) {
		var output *dt.CompDiffOutput
		var err error
		simulateWithProgress(sp, progress, func() {
			output, err = proc.DiffComposition(ctx, comps, c.sel.ns, c.sel.refs)
		})

		// Render the report even when there are errors (e.g. every
		// composition failed), so structured output stays valid. A render
		// failure is joined with the processing error, so neither is lost.
		var o outcome
		if output != nil {
			o, err = c.renderCompReport(k, logger, output, err)
		}
		return o, errors.Wrap(err, msg)
	}
}

// diffComposites returns the diff simulate runs for composite resources and
// claims, which Run has already checked against the cluster's XRDs: each
// rendered with the cluster's Compositions and functions, as in
// crossplane-diff's xr command. A claim is simulated as its XR, but the
// report names the input, so its result is listed under the claim's name
// (crossplane/cli#367).
func (c *Runner) diffComposites(k *kong.Context, logger logging.Logger, sp terminal.SpinnerPrinter, progress *dp.Progress, proc dp.DiffProcessor, xp *xpclient.Clients, xrs []*un.Unstructured) func(context.Context) (outcome, error) {
	return func(ctx context.Context) (outcome, error) {
		var report *dt.XRReport
		var err error
		simulateWithProgress(sp, progress, func() {
			report, err = proc.PerformDiff(ctx, xrs, xp.Composition.FindMatchingComposition)
		})

		// Render the report even when there are errors, so successful XRs
		// are shown and structured output stays valid. The renderer
		// includes the errors in structured output.
		var o outcome
		if report != nil {
			o, err = c.renderXRReport(k, logger, report, err)
		}
		return o, errors.Wrap(err, "cannot simulate composite resources")
	}
}

// SetFlags returns the names of the flags set on the command line, not
// those left at their defaults or set from the environment.
func SetFlags(k *kong.Context) map[string]bool {
	set := map[string]bool{}
	for _, p := range k.Path {
		if p.Flag != nil {
			set[p.Flag.Name] = true
		}
	}
	return set
}

// outcome is what a diff found that sets the exit status of a run without
// errors.
type outcome struct {
	// changed is whether the run changed anything, provider plans included.
	changed bool
	// failing is whether a composite or a resource it composes was failing
	// (Synced=False) before apply.
	failing bool
}

// processor is what simulate initializes and cleans up around a diff.
type processor interface {
	Initialize(ctx context.Context) error
	dp.Cleaner
}

// simulatingMsg is the progress line shown while composites render and their
// managed resources are planned against the diff servers - the long stretch
// between the last setup step and the plan output.
const simulatingMsg = "Simulating changes"

// simulateWithProgress runs fn inside a spinner session showing a
// "Simulating changes" line, updated with which composite of how many is
// being processed. The processing outcome is reported by the caller's own
// error handling; the spinner line itself always resolves, so the step style
// matches the setup steps above it.
func simulateWithProgress(sp terminal.SpinnerPrinter, progress *dp.Progress, fn func()) {
	// The wrapped function carries its error out via the closure.
	_ = sp.WrapAsyncWithSuccessSpinners(func(ch async.EventChannel) error {
		ch.SendNamedEvent(simulatingMsg, simulatingMsg, async.EventStatusStarted)
		progress.SetReporter(func(done, total int, detail string) {
			ch.SendNamedEvent(simulatingMsg, fmt.Sprintf("%s (%d/%d composites: %s)", simulatingMsg, done+1, total, detail), async.EventStatusUpdated)
		})
		defer progress.SetReporter(nil)

		fn()

		ch.SendNamedEvent(simulatingMsg, simulatingMsg, async.EventStatusSuccess)
		return nil
	})
}

// simulate initializes the processor, whose clients Run has initialized, and
// runs diff. A run without errors that finds changes or a failing resource
// returns a silent ExitError that exits 3, 4 or 7 (see DetermineExitCode); one
// that fails only schema validation returns one that exits 2.
// ctx must not be cancelled by its owner until simulate returns, so a
// cancellation reads as an interrupt.
func (c *Runner) simulate(ctx context.Context, logger logging.Logger, proc processor, diff func(context.Context) (outcome, error)) (err error) {
	// An interrupted run reports the interruption, not the cancelled calls it
	// caused. main exits 130 for it.
	defer func() { err = interruptedOr(ctx, err) }()

	// Covers paths that return before rendering; Cleanup is idempotent.
	defer dp.CleanupDetached(ctx, proc, logger)

	if err := proc.Initialize(ctx); err != nil {
		return errors.Wrap(err, "cannot initialize diff processor")
	}

	// Errors rank by severity: a tool error (1) over schema validation (2).
	// Without one, changes found (3) and a failing resource (4) are bits.
	o, err := diff(ctx)
	switch code := dp.DetermineExitCode(err, o.changed, o.failing); code {
	case dp.ExitCodeSuccess, dp.ExitCodeToolError, dp.ExitCodeInterrupted:
		return err
	case dp.ExitCodeSchemaValidation:
		return exitcode.ExitError{Err: err, Code: ExitCodeSchemaValidation}
	default:
		// Changes found and failing resources are results, not errors, so
		// nothing is printed.
		ec := 0
		if code&dp.ExitCodeDiffDetected != 0 {
			ec |= ExitCodeChanges
		}
		if code&dp.ExitCodeFailing != 0 {
			ec |= ExitCodeFailing
		}
		return exitcode.ExitError{Code: ec}
	}
}

// scope returns the namespace and composite resource refs DiffComposition
// limits its impact analysis to. Each --name selects one composite resource: a
// bare name is namespaced when --namespace is set and cluster scoped
// otherwise, and namespace/name carries its own namespace. The namespace moves
// into the refs, so it is not also returned.
func (c *CompositionFlags) scope() (string, []k8stypes.NamespacedName, error) {
	if len(c.Name) == 0 {
		return c.Namespace, nil, nil
	}
	refs := make([]k8stypes.NamespacedName, 0, len(c.Name))
	for _, v := range c.Name {
		if strings.TrimSpace(v) == "" {
			return "", nil, errors.New("--name must not be empty; pass a name or namespace/name")
		}
		if !strings.Contains(v, "/") {
			refs = append(refs, k8stypes.NamespacedName{Namespace: c.Namespace, Name: strings.TrimSpace(v)})
			continue
		}
		if c.Namespace != "" {
			return "", nil, errors.Errorf("--name %q includes a namespace, so it can't be combined with --namespace; drop --namespace or pass the bare name", v)
		}
		r, err := ref.Parse(v)
		if err != nil {
			return "", nil, errors.Wrapf(err, "invalid --name %q", v)
		}
		refs = append(refs, r)
	}
	return "", refs, nil
}

// processorOptions returns the diff processor options for this run. Both the
// XR and composition processors get the same options, so they share one advisory collector. fns are the project's
// functions, of which embedded are the locally built ones, and ics rewrite
// the other functions' images. m, when set, runs functions whose images only
// a dev control plane's local registry has from its storage.
func (c *Runner) processorOptions(advisories *dp.AdvisoryCollector, logger logging.Logger, creds []corev1.Secret, fns []pkgv1.Function, embedded map[string]name.Digest, ics []pkgv1beta1.ImageConfig, m dp.PackageMaterializer) []dp.ProcessorOption {
	c.SetDefaultCrossplaneDockerNetwork(fns)

	opts := []dp.ProcessorOption{
		dp.WithLogger(logger),
		dp.WithAdvisories(advisories),
		dp.WithMaxNestedDepth(c.MaxNestedDepth),
		dp.WithEventualState(c.EventualState),
		dp.WithAnalyzeOn(dp.AnalyzeOn(c.sel.AnalyzeOn)),
		dp.WithDryRunOn(dp.DryRunOn(c.DryRunOn)),
		dp.WithApplier(plan.ApplierFlags{FieldManager: c.FieldManager, ServerSide: c.ServerSide}),
		dp.WithIgnorePaths(c.IgnorePaths),
		dp.WithIncludeManual(c.sel.IncludePinned),
		dp.WithMaxRenderIterations(c.MaxIterations),
	}

	if len(fns) > 0 || len(ics) > 0 || m != nil {
		opts = append(opts, dp.WithFunctionProviderFactory(functionProviderFactory(fns, embedded, ics, m)))
	}

	if len(creds) > 0 {
		opts = append(opts, dp.WithFunctionCredentials(creds))
	}
	if c.MaxRecvMessageSize > 0 {
		opts = append(opts, dp.WithMaxRecvMessageSize(c.MaxRecvMessageSize))
	}
	if c.CrossplaneVersion != "" {
		opts = append(opts, dp.WithCrossplaneVersion(c.CrossplaneVersion))
	}
	if c.CrossplaneImage != "" {
		opts = append(opts, dp.WithCrossplaneImage(c.CrossplaneImage))
	}
	if c.CrossplaneBinary != "" {
		opts = append(opts, dp.WithCrossplaneRenderBinary(c.CrossplaneBinary))
	}
	if c.CrossplaneDockerNetwork != "" {
		opts = append(opts, dp.WithCrossplaneDockerNetwork(c.CrossplaneDockerNetwork))
	}

	return opts
}

// functionProviderFactory returns the functions a render runs: the project's
// functions in place of the cluster's of the same name, with every image
// except the embedded functions' rewritten by ics. Embedded functions run
// from the images loaded into the Docker daemon, so they keep their package.
// m, when set, replaces the package of the cluster's functions whose images
// only a dev control plane's local registry has, before ics apply to the
// original packages of the rest.
func functionProviderFactory(fns []pkgv1.Function, embedded map[string]name.Digest, ics []pkgv1beta1.ImageConfig, m dp.PackageMaterializer) func(xpclient.FunctionClient, logging.Logger) dp.FunctionProvider {
	var deps, own []pkgv1.Function
	for _, fn := range fns {
		if _, ok := embedded[fn.GetName()]; ok {
			own = append(own, fn)
			continue
		}
		deps = append(deps, fn)
	}

	return func(fnClient xpclient.FunctionClient, logger logging.Logger) dp.FunctionProvider {
		p := dp.NewCachedFunctionProvider(fnClient, logger)
		if m != nil {
			p = dp.NewMaterializingFunctionProvider(p, m, logger)
		}
		if len(deps) > 0 {
			p = dp.NewProjectFunctionProvider(p, deps, logger)
		}
		if len(ics) > 0 {
			p = dp.NewImageConfigFunctionProvider(p, ics, logger)
		}
		if len(own) > 0 {
			p = dp.NewProjectFunctionProvider(p, own, logger)
		}
		return p
	}
}

// diffOptions returns the renderer options the command's flags select,
// writing to k's stdout and stderr. The processors return reports; the command
// renders them with these options. Diffs are colorized only when a person
// reads them: on a terminal, or as if on one under the test hooks.
func (c *Runner) diffOptions(k *kong.Context) renderer.DiffOptions {
	opts := renderer.DefaultDiffOptions()
	opts.UseColors = !c.NoColor && (c.Hooks != nil && c.Hooks.Terminal || isTerminal(k.Stdout))
	opts.Compact = c.Compact
	opts.FullMessages = c.FullMessages
	opts.WrapWidth = WrapWidth(c.terminalWidth)
	opts.Stdout = k.Stdout
	opts.Stderr = k.Stderr
	return opts
}

// providerPlans returns the provider plans the run collected, or nil when
// planning was skipped.
func (c *Runner) providerPlans() *ProviderPlans {
	if c.xrPlanner == nil {
		return nil
	}
	return c.xrPlanner.ProviderPlans()
}

// planNotes returns the notes that replace the result's own, or nil to keep
// them. planned is true when planning ran; routed counts the plans a diff
// server served, and considered the resources the planner was asked to route.
func planNotes(skipPlan, planned bool, routed, considered int) []string {
	switch {
	case skipPlan:
		return []string{NoteProviderPlanSkipped}
	case planned && considered > 0 && routed == 0:
		return []string{NoteNoDiffServers}
	}
	return nil
}

func (c *Runner) notes() []string {
	if c.xrPlanner == nil {
		return planNotes(c.SkipPlan, false, 0, 0)
	}
	return planNotes(c.SkipPlan, true, c.xrPlanner.Routed(), c.xrPlanner.Considered())
}

// renderXRReport writes an xr run's report in the format -o selects, as
// renderReport does.
func (c *Runner) renderXRReport(k *kong.Context, logger logging.Logger, r *dt.XRReport, runErr error) (outcome, error) {
	plans := c.providerPlans()
	res := FromXRReport(r, plans, c.keep)
	return c.renderReport(k, logger, runErr, res, nil, r.HasChanges(), dt.XRDryRunWarnings(r.Groups), func(opts renderer.DiffOptions) error {
		return renderXRDiff(logger, opts, r, plans, res)
	})
}

// renderXRDiff writes r, the xr run res came from, as the human diff, with
// res's health.
func renderXRDiff(logger logging.Logger, opts renderer.DiffOptions, r *dt.XRReport, plans *ProviderPlans, res Result) error {
	// The Health: line counts the plans, as summary.health does.
	opts.Health = res.run
	// Annotated even without plans, so a Secret's values are redacted.
	r = AnnotateXRReport(r, plans)
	return renderer.NewDiffRenderer(logger, opts).RenderDiffs(r.Groups, r.Errors, r.Warnings)
}

// renderCompReport writes a composition run's report in the format -o
// selects, as renderReport does.
func (c *Runner) renderCompReport(k *kong.Context, logger logging.Logger, o *dt.CompDiffOutput, runErr error) (outcome, error) {
	plans := c.providerPlans()
	var hints []string
	if c.hintNewCompositions {
		hints = newCompositionNotes(o)
	}
	res := FromCompReport(o, plans, c.keep)
	return c.renderReport(k, logger, runErr, res, hints, o.HasChanges(), dt.CompDryRunWarnings(o), func(opts renderer.DiffOptions) error {
		opts.MinimizeComposition = c.sel.MinimizeComposition
		return renderCompDiff(logger, opts, o, plans, res)
	})
}

// renderCompDiff writes o, the composition run res came from, as the human
// diff, with res's health.
func renderCompDiff(logger logging.Logger, opts renderer.DiffOptions, o *dt.CompDiffOutput, plans *ProviderPlans, res Result) error {
	// The inner renderer sees only identity-less groups, whose composites
	// are not the run's, so it gets no health.
	inner := renderer.NewDiffRenderer(logger, opts)
	// The Health: line counts the plans, as summary.health does.
	opts.Health = res.run
	// Annotated even without plans, so a Secret's values are redacted.
	o = AnnotateCompReport(o, plans)
	return renderer.NewDefaultCompDiffRenderer(logger, inner, opts).RenderCompDiff(o)
}

// renderReport writes a run's report in the format -o selects: renderDiff's
// human diff for diff, and res otherwise, followed by warnings. It returns
// the run's outcome: whether it changed anything, provider plans included,
// and whether anything was failing; and runErr with any render failure
// joined to it, so neither is lost. changed is whether the report itself
// has changes. hints are notes appended after the result's own; -o diff,
// which has no notes, prints them to stderr.
func (c *Runner) renderReport(k *kong.Context, logger logging.Logger, runErr error, res Result, hints []string, changed bool, warnings []dt.OutputWarning, renderDiff func(renderer.DiffOptions) error) (outcome, error) {
	opts := c.diffOptions(k)
	plans := c.providerPlans()
	if plans != nil {
		opts.Replaced = ReplacedBy(plans)
	}
	n := c.notes()
	if n != nil {
		res.Notes = n
	}
	c.noteNoServers(k, n)
	res.Notes = append(res.Notes, hints...)
	if c.Output == string(renderer.OutputFormatDiff) {
		for _, h := range hints {
			_, _ = fmt.Fprintln(k.Stderr, h)
		}
	}
	o := outcome{changed: changed || (plans != nil && res.Summary.Changes() > 0), failing: res.Failing()}

	var err error
	if c.Output == string(renderer.OutputFormatDiff) {
		err = renderDiff(opts)
	} else {
		err = c.renderPlan(k, res, warnings, opts.WrapWidth)
	}
	if err != nil {
		logger.Debug("Failed to render diffs", "error", err)
		return o, withRenderError(runErr, errors.Wrap(err, "failed to render diffs"))
	}
	return o, runErr
}

// renderPlan writes res to stdout in the plan, json or yaml format, then
// writes derived, the warnings derived from the report, to stderr, as the
// engine's renderers do. The run's other warnings went to stderr when they
// were raised. width is the total line width full messages wrap to, as
// WrapWidth returns.
func (c *Runner) renderPlan(k *kong.Context, res Result, derived []dt.OutputWarning, width int) error {
	r, err := NewRenderer(c.Output, c.FullMessages, width)
	if err != nil {
		return err
	}
	if err := r.Render(k.Stdout, res); err != nil {
		return err
	}
	for _, w := range derived {
		if _, err := fmt.Fprintln(k.Stderr, w.FormatWarning()); err != nil {
			return errors.Wrap(err, "cannot write warning to stderr")
		}
	}
	return nil
}

// withRenderError adds a render failure to a run's error. A joined run error is flattened first, so
// the result reads as one list, the way it did when the processor rendered and joined it itself.
func withRenderError(err, renderErr error) error {
	var errs []error

	switch e := err.(type) { //nolint:errorlint // Flattens only the top-level join, not wrapped errors.
	case nil:
	case interface{ Unwrap() []error }:
		errs = e.Unwrap()
	default:
		errs = []error{err}
	}

	return errors.Join(append(errs, renderErr)...)
}

// isTerminal reports whether w is a terminal, so diffs are colorized only
// when a person reads them.
func isTerminal(w io.Writer) bool {
	f, ok := w.(*os.File)
	return ok && term.IsTerminal(f.Fd())
}

// Runner runs a simulation: the flags it was configured by, and what planning
// sets up along the way.
type Runner struct {
	*Flags

	// xrPlanner and servers are set by planOptions; nil with --skip-plan
	// (servers also when Hooks.Router is set).
	xrPlanner *XRPlanner
	// keep is the equal-diff filter the engine and xrPlanner share.
	keep    func(*un.Unstructured) bool
	servers *diffserver.Manager
	// noServersNoted is set once the "no diff servers" line is printed.
	noServersNoted bool
	// sel is Inputs.Selection, which run copies in; zero without one.
	sel CompositionFlags
	// hintNewCompositions is set for project simulate without
	// --resource-file, to note each new Composition nothing would render.
	hintNewCompositions bool

	// terminalWidth reports stdout's width and whether it is a terminal, as
	// style.TerminalWidth does; nil is not a terminal.
	terminalWidth func() (int, bool)
}

// NewRunner returns a Runner configured by f.
func NewRunner(f *Flags) *Runner {
	return &Runner{Flags: f, terminalWidth: style.TerminalWidth}
}

// Run previews in against the cluster: a project's Compositions, with its
// functions built locally, Composition files, with the cluster's functions,
// or composite resource or claim files, with the cluster's Compositions and
// functions.
func (c *Runner) Run(sigCtx context.Context, k *kong.Context, logger logging.Logger, sp terminal.SpinnerPrinter, in *Inputs) error {
	if in.Selection != nil {
		c.sel = *in.Selection
	}
	project := in.Build != nil
	c.hintNewCompositions = hintsNewCompositions(in)
	warnIgnoredFlags(k.Stderr, SetFlags(k), c.Output, c.SkipPlan, project, in.Composites != nil)

	if err := docker.Check(sigCtx); err != nil {
		return errors.Wrap(err, "cannot connect to Docker, which simulate needs to run functions")
	}

	var creds []corev1.Secret
	if c.FunctionCredentials != "" {
		var err error
		creds, err = xprender.LoadCredentials(afero.NewOsFs(), c.FunctionCredentials)
		if err != nil {
			return errors.Wrapf(err, "cannot load function credentials from %q", c.FunctionCredentials)
		}
	}

	// Load the kubeconfig before the slow function build, so a bad context
	// fails fast.
	restCfg, ns, err := c.restConfig()
	if err != nil {
		return err
	}

	msg := "cannot simulate Compositions"
	if project {
		msg = "cannot simulate project"
	}
	built, err := c.build(sigCtx, in)
	if err != nil {
		return err
	}
	comps, fns, digests, pkgs := built.Compositions, built.Functions, built.Digests, built.Packages

	clients, err := client.New(restCfg, logger)
	if err != nil {
		return err
	}

	changed, err := changedFunctions(sigCtx, clients.K8sClients.Resource, digests)
	if err != nil {
		return err
	}

	// Functions whose images only the cluster's local registry has, e.g. the
	// embedded functions a `crossplane project run` control plane runs, run
	// from its storage. A project run builds its own functions instead.
	var materializer dp.PackageMaterializer
	if !project && c.LocalRegistry != LocalRegistryOff {
		materializer = localRegistryMaterializer(sigCtx, clients.K8sClients.Resource, logger)
	}

	// Both processors share one advisory collector; summarize the advisory
	// families it withheld from streaming once the run is done.
	advisories := dp.NewAdvisoryCollector(k.Stderr)
	defer advisories.Summarize()

	progress := dp.NewProgress()
	opts := append(c.processorOptions(advisories, logger, creds, fns, digests, pkgs.ICs, materializer), dp.WithChangedFunctions(changed...), dp.WithXRTimeout(c.Timeout), dp.WithProgress(progress))

	// xrPlanner and servers are for rendering the plans; they stay nil with
	// --skip-plan, and servers also when hooks.Router supplies the router.
	if !c.SkipPlan {
		planOpts, err := c.planOptions(sigCtx, k, logger, sp, restCfg, clients, ns, pkgs)
		// Stop even on error: upfront Ensure may have started servers.
		if c.servers != nil {
			defer StopServers(sigCtx, k.Stderr, c.servers)
		}
		if err != nil {
			return err
		}
		opts = append(opts, planOpts...)
	}
	xrProc := dp.NewDiffProcessor(clients.K8sClients, clients.XpClients, opts...)
	// Initializing the clients caches the cluster's XRDs, which the inputs
	// are checked against (and --resource-file inputs assigned by) before
	// the Composition processor is built with them.
	if err := clients.Initialize(sigCtx, logger); err != nil {
		return interruptedOr(sigCtx, errors.Wrap(err, "cannot initialize clients"))
	}
	if in.Composites != nil {
		if err := checkComposites(sigCtx, clients.XpClients.Definition, FlagInput, ns, in.Composites); err != nil {
			return interruptedOr(sigCtx, err)
		}
		return c.simulate(sigCtx, logger, xrProc, c.diffComposites(k, logger, sp, progress, xrProc, &clients.XpClients, in.Composites))
	}
	supplied, err := assignInputs(sigCtx, clients.XpClients.Definition, inputNamespace(c.sel, ns), comps, in.ResourceFile)
	if err != nil {
		return interruptedOr(sigCtx, err)
	}
	// The lenient Defaulter leaves a Composition as supplied if it cannot find the Composition CRD,
	// which is the behavior from before Compositions were defaulted.
	compDefaulter := dp.NewDefaulter(clients.K8sClients.Schema, clients.XpClients.Definition, dp.LenientDefaulting)
	proc := dp.NewCompDiffProcessor(xrProc, clients.XpClients.Composition, clients.XpClients.Definition, append(opts, dp.WithSuppliedComposites(supplied), dp.WithCompositionDefaulter(compDefaulter))...)
	return c.simulate(sigCtx, logger, proc, c.diffCompositions(k, logger, sp, progress, proc, comps, msg))
}

// interruptedOr returns dp.ErrInterrupted when ctx was cancelled, so an
// interrupt during simulate or the steps before it reports the interruption,
// not the cancelled calls it caused; otherwise it returns err.
func interruptedOr(ctx context.Context, err error) error {
	if dp.Interrupted(ctx) {
		return dp.ErrInterrupted
	}
	return err
}

// inputNamespace is the namespace a --resource-file input that sets none
// gets: --namespace when set, else the kubeconfig context's ctxNS.
func inputNamespace(sel CompositionFlags, ctxNS string) string {
	return cmp.Or(sel.Namespace, ctxNS)
}

// build builds in's project, or for file inputs (Compositions or composite
// resources) takes imageConfigs only from --image-configs.
func (c *Flags) build(ctx context.Context, in *Inputs) (*Built, error) {
	if in.Build != nil {
		return in.Build(ctx)
	}
	ics, err := c.flagImageConfigs()
	if err != nil {
		return nil, err
	}
	pkgs := &Packages{ICs: ics}
	// Only planning fetches packages, so --skip-plan needs no cache.
	if !c.SkipPlan {
		if pkgs.Client, err = clixpkg.NewClient(clixpkg.WithCacheDir(afero.NewOsFs(), cmp.Or(c.CacheDir, dependency.DefaultCacheDir())), clixpkg.WithImageConfigs(ics)); err != nil {
			return nil, errors.Wrap(err, "cannot create xpkg client")
		}
	}
	return &Built{Compositions: in.Compositions, Packages: pkgs}, nil
}

// flagImageConfigs returns the ImageConfigs from --image-configs, or none.
// Unlike ImageConfigs it never falls back to a project file in the current
// directory: a command that takes files rather than a project uses only what
// the user passed.
func (c *Flags) flagImageConfigs() ([]pkgv1beta1.ImageConfig, error) {
	if c.ImageConfigs == "" {
		return nil, nil
	}
	return ImageConfigs(c.ImageConfigs, "")
}

// warnIgnoredFlags prints a warning to stderr for each flag set on the
// command line that does nothing in this run: --skip-plan runs no diff
// servers, so --providers and --session-id do nothing with it, and
// --cache-dir caches nothing with --skip-plan unless the run builds a project,
// --field-manager and --server-side only say how input composite
// resources and claims are applied, so do nothing in a run without them, and
// --full-messages changes nothing in json or yaml output, which always
// carries messages in full.
func warnIgnoredFlags(stderr io.Writer, set map[string]bool, output string, skipPlan, project, composites bool) {
	for _, f := range []string{"providers", "session-id"} {
		if skipPlan && set[f] {
			_, _ = fmt.Fprintf(stderr, "Warning: ignoring --%s; --skip-plan runs no diff servers.\n", f)
		}
	}
	if !project && skipPlan && set["cache-dir"] {
		_, _ = fmt.Fprintln(stderr, "Warning: ignoring --cache-dir; with --skip-plan and no project file there is nothing to cache.")
	}
	for _, f := range []string{"field-manager", "server-side"} {
		if !composites && set[f] {
			_, _ = fmt.Fprintf(stderr, "Warning: ignoring --%s; it only says how input composite resources and claims are applied, and this run takes none.\n", f)
		}
	}
	if project && set["local-registry"] {
		_, _ = fmt.Fprintln(stderr, "Warning: ignoring --local-registry; a project build loads its own functions.")
	}
	WarnIgnoredFullMessages(stderr, set, output)
}

// WrapWidth returns the total line width --full-messages wraps health
// messages to: the width terminalWidth reports when stdout is a terminal, or
// 0, which wraps them at health.DefaultWrapWidth, when it is not or its width
// can't be read. A nil terminalWidth is not a terminal.
func WrapWidth(terminalWidth func() (int, bool)) int {
	if terminalWidth == nil {
		return 0
	}
	w, ok := terminalWidth()
	if !ok || w <= 0 {
		return 0
	}
	return w
}

// WarnIgnoredFullMessages prints a warning to stderr if --full-messages was
// set on the command line with json or yaml output, which always carries
// messages in full.
func WarnIgnoredFullMessages(stderr io.Writer, set map[string]bool, output string) {
	if set["full-messages"] && (output == plan.FormatJSON || output == plan.FormatYAML) {
		_, _ = fmt.Fprintf(stderr, "Warning: ignoring --full-messages; -o %s always prints messages in full.\n", output)
	}
}

// hintsNewCompositions reports whether a run of in notes each new
// Composition nothing would render: only project simulate, and only without
// --resource-file, which renders them.
func hintsNewCompositions(in *Inputs) bool {
	return in.Build != nil && len(in.ResourceFile) == 0
}

// Built is a built project: what Inputs.Build returns.
type Built struct {
	// Compositions are the project's Compositions.
	Compositions []*un.Unstructured
	// Functions are the project's functions.
	Functions []pkgv1.Function
	// Digests are the locally built functions' digests, by cluster name.
	Digests map[string]name.Digest
	// Packages is how the project's packages are fetched.
	Packages *Packages
}

// Inputs are what a simulate command simulates.
type Inputs struct {
	// Build builds the project. Run calls it after loading the kubeconfig,
	// so a bad context fails before the slow build.
	// Build is nil for a command that takes Compositions or composite
	// resources instead.
	Build func(ctx context.Context) (*Built, error)

	// Compositions are the Compositions to simulate, with the cluster's
	// functions, when Build is nil.
	Compositions []*un.Unstructured

	// Composites are the composite resources or claims to simulate, with the
	// cluster's Compositions and functions, when Build is nil. When set,
	// Compositions is unused.
	Composites []*un.Unstructured

	// ResourceFile are the composite resources or claims to render against
	// the project's Compositions, alongside the composites each one
	// discovers, when Build is set (project simulate --resource-file).
	ResourceFile []*un.Unstructured

	// Selection limits the run to the composite resources it selects. A
	// command without CompositionFlags leaves it nil, which selects them all.
	Selection *CompositionFlags
}
