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

// Package tree contains commands that operate on a Crossplane resource
// and its tree of children: trace, suspend, resume and reconcile.
package tree

import (
	"context"

	"github.com/alecthomas/kong"

	"github.com/crossplane/crossplane-runtime/v2/pkg/logging"

	"github.com/crossplane/cli/v2/internal/config"

	_ "embed"
)

//go:embed help/trace.md
var helpDetail string

const (
	errGetResource            = "cannot get requested resource"
	errFmtGetResource         = "cannot get requested resource: kind=%s name=%s namespace=%s (verify context, namespace, and that the resource exists)"
	errFmtGetResourceTree     = "cannot get resource tree: kind=%s name=%s namespace=%s (verify context, namespace, and that the resource exists)"
	errCliOutput              = "cannot print output"
	errKubeConfig             = "failed to get kubeconfig"
	errKubeNamespace          = "failed to get namespace from kubeconfig"
	errInitKubeClient         = "cannot init kubeclient"
	errGetDiscoveryClient     = "cannot get discovery client"
	errGetMapping             = "cannot get mapping for resource"
	errInitPrinter            = "cannot init new printer"
	errGetOperations          = "cannot get related operations"
	errNameDoubled            = "name provided twice, must be provided separately 'TYPE[.VERSION][.GROUP] [NAME]' or in the 'TYPE[.VERSION][.GROUP][/NAME]' format"
	errInvalidResource        = "invalid resource, must be provided in the 'TYPE[.VERSION][.GROUP][/NAME]' format"
	errInvalidResourceAndName = "invalid resource and name"
	errFmtResourcePaused      = "cannot reconcile paused resource: kind=%s name=%s namespace=%s (resume it first with 'crossplane resource resume')"
	errFmtUpdateResource      = "cannot update resource: kind=%s name=%s namespace=%s (resources processed before it may already have been updated; rerun the command to retry)"
)

// TraceCmd builds the trace tree for a Crossplane resource.
type TraceCmd struct {
	Flags
}

// Help returns help message for the trace command.
func (c *TraceCmd) Help() string {
	return helpDetail
}

// Run runs the trace command.
func (c *TraceCmd) Run(ctx context.Context, k *kong.Context, logger logging.Logger, cfg *config.Config) error {
	logger = logger.WithValues("Resource", c.Resource, "Name", c.Name)

	// Resolve the output format: the --output flag wins, then the
	// trace.output value from the CLI configuration file, then the default
	// format.
	if c.Output == "" {
		c.Output = cfg.Trace.Output
	}

	t, err := c.getTarget(ctx, logger)
	if err != nil {
		return err
	}

	if err := c.getResourceTrees(ctx, t.list, t.mapping, t.client, t.rmapper, logger); err != nil {
		return err
	}

	return c.print(ctx, k, logger, t)
}
