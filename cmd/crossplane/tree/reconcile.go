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

package tree

import (
	"context"
	"time"

	"github.com/alecthomas/kong"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/crossplane/crossplane-runtime/v2/pkg/errors"
	"github.com/crossplane/crossplane-runtime/v2/pkg/logging"
	crossplanemeta "github.com/crossplane/crossplane-runtime/v2/pkg/meta"

	"github.com/crossplane/cli/v2/pkg/resource"

	_ "embed"
)

//go:embed help/reconcile.md
var helpReconcileDetail string

// ReconcileCmd triggers an immediate reconciliation of a Crossplane resource.
type ReconcileCmd struct {
	TreeFlags

	Cascade bool `help:"Recursively apply to the resource tree." name:"cascade"`
}

// Help returns help message for the reconcile command.
func (c *ReconcileCmd) Help() string {
	return helpReconcileDetail
}

// Run runs the reconcile command.
func (c *ReconcileCmd) Run(ctx context.Context, k *kong.Context, logger logging.Logger) error {
	logger = logger.WithValues("Resource", c.Resource, "Name", c.Name)

	t, err := c.getTarget(ctx, logger)
	if err != nil {
		return err
	}

	// Build the trees without related operations: they are attached as
	// children and must not be annotated.
	if c.Cascade {
		if err := c.buildResourceTrees(ctx, t.list, t.mapping, t.client, logger); err != nil {
			return err
		}
	}

	// Refuse to reconcile paused resources rather than silently resuming them.
	// Check the whole tree before patching anything so we never leave it
	// partially updated.
	if err := checkNotPaused(t.list.Items); err != nil {
		return err
	}

	if err := c.applyAnnotation(ctx, t.client, t.list.Items); err != nil {
		return err
	}

	return c.print(ctx, k, logger, t)
}

func (c *ReconcileCmd) applyAnnotation(ctx context.Context, client client.Client, resources []*resource.Resource) error {
	for i := range resources {
		requestedAt := time.Now().Format(time.RFC3339)
		if err := patchAnnotations(ctx, client, &resources[i].Unstructured, map[string]*string{
			crossplanemeta.AnnotationKeyReconcileRequestedAt: &requestedAt,
		}); err != nil {
			return err
		}

		if err := c.applyAnnotation(ctx, client, resources[i].Children); err != nil {
			return err
		}
	}

	return nil
}

// checkNotPaused returns an error for the first resource in the supplied trees
// that has reconciliation paused.
func checkNotPaused(resources []*resource.Resource) error {
	for _, r := range resources {
		u := &r.Unstructured
		if crossplanemeta.IsPaused(u) {
			return errors.Errorf(errFmtResourcePaused, u.GetKind(), u.GetName(), u.GetNamespace())
		}

		if err := checkNotPaused(r.Children); err != nil {
			return err
		}
	}

	return nil
}
