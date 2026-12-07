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

// Package simulate contains the resource simulate command: preview what
// applying managed resources would do, to the cluster and to the cloud
// behind it, by asking the providers' own diff servers.
package simulate

import (
	"cmp"
	"context"
	"fmt"
	"time"

	"github.com/alecthomas/kong"
	"github.com/spf13/afero"
	"k8s.io/apimachinery/pkg/api/meta"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/crossplane/crossplane-runtime/v2/pkg/errors"
	"github.com/crossplane/crossplane-runtime/v2/pkg/logging"

	"github.com/crossplane/cli/v2/internal/dependency"
	dcore "github.com/crossplane/cli/v2/internal/diff/client/core"
	k8 "github.com/crossplane/cli/v2/internal/diff/client/kubernetes"
	"github.com/crossplane/cli/v2/internal/diffserver"
	"github.com/crossplane/cli/v2/internal/docker"
	"github.com/crossplane/cli/v2/internal/exitcode"
	"github.com/crossplane/cli/v2/internal/kube"
	"github.com/crossplane/cli/v2/internal/plan"
	isimulate "github.com/crossplane/cli/v2/internal/simulate"
	"github.com/crossplane/cli/v2/internal/style"
	"github.com/crossplane/cli/v2/internal/terminal"
	clixpkg "github.com/crossplane/cli/v2/internal/xpkg"
	"github.com/crossplane/cli/v2/pkg/load"

	_ "embed"
)

//go:embed help/simulate.md
var helpDetail string

//go:embed help/simulate_examples.md
var helpExamples string

// Cmd previews what applying managed resources would do.
type Cmd struct {
	Filename string `help:"File or directory of managed resources to simulate. Takes a comma-separated list of paths. - reads standard input." predictor:"yaml_file_or_directory" required:"" short:"f"`

	Providers    string        `help:"YAML file or directory of Provider manifests to run as diff servers, instead of discovering them from the cluster."                                                                                                                            name:"providers"                                                                optional:""                                     predictor:"yaml_file_or_directory" type:"path"`
	ImageConfigs string        `help:"YAML file of ImageConfig manifests that rewrite package paths for pulls. Defaults to the project's imageConfigs when a project file is present."                                                                                               name:"image-configs"                                                            optional:""                                     predictor:"yaml_file"              type:"existingfile"`
	ProjectFile  string        `help:"Project file to read imageConfigs from. Defaults to ${project_file} when present."                                                                                                                                                             name:"project-file"                                                             optional:""`
	SessionID    string        `help:"Session ID to apply as the simulate.crossplane.io/session label on diff server containers. Defaults to a random per-process ID. A supplied ID isn't leased, so if the run exits without cleaning up, later runs don't reclaim its containers." placeholder:"ID"`
	Context      string        `default:""                                                                                                                                                                                                                                           help:"Kubernetes context to simulate against. Defaults to the current context." name:"context"                                  predictor:"context"                short:"c"`
	CacheDir     string        `env:"CROSSPLANE_XPKG_CACHE"                                                                                                                                                                                                                          help:"Directory for cached xpkg package contents (providers)."                  name:"cache-dir"                                predictor:"directory"`
	Timeout      time.Duration `default:"2m"                                                                                                                                                                                                                                         help:"Max time to plan one managed resource."`
	Output       string        `default:"plan"                                                                                                                                                                                                                                       enum:"plan,json,yaml"                                                           help:"Output format. One of: plan, json, yaml." name:"output"                      short:"o"`
	FullMessages bool          `help:"Print health condition messages in full in plan output, wrapped to the terminal width (up to 120; 100 off a terminal), rather than cut to one line."`

	FieldManager string `help:"Field manager that applies the input managed resources, as kubectl apply's --field-manager. Inferred from their managedFields and last-applied-configuration annotation when unset."`
	ServerSide   *bool  `help:"Apply the input managed resources server-side, as kubectl apply's --server-side. Inferred from managedFields and last-applied-configuration annotation when unset."`

	Impersonation kube.ImpersonationFlags `embed:""`

	// terminalWidth reports stdout's width and whether it is a terminal, as
	// style.TerminalWidth does. Run sets it to style.TerminalWidth when nil;
	// nil is not a terminal.
	terminalWidth func() (int, bool)
}

// Help returns the help message for the simulate command.
func (c *Cmd) Help() string {
	return helpDetail + "\n" + helpExamples
}

// Run runs the simulate command. ctx is the signal-bound command context from
// main: cancellation on SIGINT/SIGTERM unwinds in-flight plans so the
// deferred diff server cleanup runs.
func (c *Cmd) Run(ctx context.Context, k *kong.Context, logger logging.Logger, sp terminal.SpinnerPrinter) error {
	if c.terminalWidth == nil {
		c.terminalWidth = style.TerminalWidth
	}
	loader, err := load.NewLoader(c.Filename)
	if err != nil {
		return errors.Wrapf(err, "cannot load resources from %q", c.Filename)
	}
	resources, err := loader.Load()
	if err != nil {
		return errors.Wrapf(err, "cannot load resources from %q", c.Filename)
	}
	if len(resources) == 0 {
		return errors.Errorf("no resources found in %q", c.Filename)
	}

	renderer, err := c.renderer(k)
	if err != nil {
		return err
	}

	var inputs []diffserver.Input
	if c.Providers != "" {
		if inputs, err = isimulate.LoadProviderInputs(c.Providers); err != nil {
			return errors.Wrapf(err, "cannot load provider manifests from %q", c.Providers)
		}
	}
	// Only a provider whose package image runs as a container needs Docker;
	// a Development provider's server is already running. Discovery from the
	// cluster always yields the former.
	if c.Providers == "" || isimulate.NeedsDocker(inputs) {
		if err := docker.Check(ctx); err != nil {
			return errors.Wrap(err, "cannot connect to Docker, which simulate needs to run provider diff servers")
		}
	}

	kubeClient, rmapper, crds, defaultNamespace, err := c.setupKubeClient(logger)
	if err != nil {
		return err
	}

	imageConfigs, err := isimulate.ImageConfigs(c.ImageConfigs, c.ProjectFile)
	if err != nil {
		return err
	}

	if c.Providers == "" {
		// With local ImageConfigs the rewrites apply to original package
		// references, so discovery must hand those out; without them the
		// cluster's resolved reference is the exact artifact it runs.
		images := isimulate.RelevantProviderImages(ctx, kubeClient, rmapper, crds, resources, len(imageConfigs) > 0, isimulate.NewImageCache(), k.Stderr)
		inputs = diffserver.Images(images)
	}
	pkgClient, err := clixpkg.NewClient(
		clixpkg.WithCacheDir(afero.NewOsFs(), cmp.Or(c.CacheDir, dependency.DefaultCacheDir())),
		clixpkg.WithImageConfigs(imageConfigs),
	)
	if err != nil {
		return errors.Wrap(err, "cannot create package client")
	}

	if len(inputs) == 0 {
		_, _ = fmt.Fprintln(k.Stderr, "No providers found to run as diff servers; all results will be approximate.")
	}
	mgr := diffserver.NewManager(pkgClient, logger, diffserver.WithSessionID(c.SessionID))
	defer isimulate.StopServers(ctx, k.Stderr, mgr)
	if err := isimulate.EnsureServers(ctx, sp, k.Stderr, mgr, inputs); err != nil {
		return err
	}

	plans := make([]*plan.ResourcePlan, 0, len(resources))
	planner := isimulate.NewPlanner(kubeClient, rmapper, crds, defaultNamespace, mgr, c.Timeout,
		isimulate.WithApplierFlags(plan.ApplierFlags{FieldManager: c.FieldManager, ServerSide: c.ServerSide}, k.Stderr))
	for _, desired := range resources {
		plans = append(plans, planner.Plan(ctx, desired))
	}

	return report(k, renderer, plans)
}

// renderer builds the renderer for --output and --full-messages, and warns on
// k.Stderr when --full-messages is set but has no effect.
func (c *Cmd) renderer(k *kong.Context) (plan.Renderer, error) {
	r, err := plan.NewRenderer(c.Output, c.FullMessages, isimulate.WrapWidth(c.terminalWidth))
	if err != nil {
		return nil, err
	}
	isimulate.WarnIgnoredFullMessages(k.Stderr, isimulate.SetFlags(k), c.Output)
	return r, nil
}

// report renders plans to k.Stdout and returns the run's exit status.
func report(k *kong.Context, r plan.Renderer, plans []*plan.ResourcePlan) error {
	if err := r.Render(k.Stdout, plans); err != nil {
		return err
	}
	return exitStatus(plans)
}

// exitStatus ranks the plans' outcome: an error, which exits 1, when any
// plan errored; otherwise a silent exitcode.ExitError whose code adds 4 when
// a resource was failing before apply to 3 when a plan would change
// anything, so 3, 4 or 7; otherwise nil.
func exitStatus(plans []*plan.ResourcePlan) error {
	s := plan.Summarize(plans)
	if s.Errored > 0 {
		return errors.Errorf("cannot plan %d of %d resources; see their errors in the output", s.Errored, len(plans))
	}
	code := 0
	if s.Changes() > 0 {
		code |= isimulate.ExitCodeChanges
	}
	if plan.HealthRun(plans).Failing {
		code |= isimulate.ExitCodeFailing
	}
	if code == 0 {
		return nil
	}
	return exitcode.ExitError{Code: code}
}

// setupKubeClient builds the client stack resource simulate plans with: the
// diff engine's core clients, whose REST mapper the kube client shares, and
// its SchemaClient as the run's one CRD cache. The diff engine's clients are
// reused whole so the run keeps a single client stack and CRD cache, rather
// than a second mapper and CRD getter beside them.
func (c *Cmd) setupKubeClient(logger logging.Logger) (client.Client, meta.RESTMapper, isimulate.CRDs, string, error) {
	kubeconfig, clientconfig, err := kube.RESTConfig(c.Context, c.Impersonation)
	if err != nil {
		return nil, nil, nil, "", err
	}

	logger.Debug("Found kubeconfig")

	core, err := dcore.NewClients(kubeconfig)
	if err != nil {
		return nil, nil, nil, "", errors.Wrap(err, "cannot create Kubernetes clients")
	}
	crds := k8.NewSchemaClient(core, k8.NewTypeConverter(core, logger), logger)

	cl, err := isimulate.NewKubeClient(kubeconfig, core.Mapper)
	if err != nil {
		return nil, nil, nil, "", err
	}

	namespace, _, err := clientconfig.Namespace()
	if err != nil {
		return nil, nil, nil, "", errors.Wrap(err, "failed to get namespace from kubeconfig")
	}

	return cl, core.Mapper, crds, namespace, nil
}
