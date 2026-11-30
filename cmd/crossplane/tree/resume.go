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

	"github.com/crossplane/crossplane-runtime/v2/pkg/logging"
	crossplanemeta "github.com/crossplane/crossplane-runtime/v2/pkg/meta"

	"github.com/crossplane/cli/v2/pkg/resource"

	_ "embed"
)

//go:embed help/resume.md
var helpResumeDetail string

// ResumeCmd resumes reconciliation of a suspended Crossplane resource.
type ResumeCmd struct {
	TreeFlags

	Cascade bool `help:"Recursively apply to the resource tree." name:"cascade"`
}

// Help returns help message for the resume command.
func (c *ResumeCmd) Help() string {
	return helpResumeDetail
}

// Run runs the resume command.
func (c *ResumeCmd) Run(ctx context.Context, k *kong.Context, logger logging.Logger) error {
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

	if err := c.applyAnnotation(ctx, t.client, t.list.Items); err != nil {
		return err
	}

	return c.print(ctx, k, logger, t)
}

func (c *ResumeCmd) applyAnnotation(ctx context.Context, client client.Client, resources []*resource.Resource) error {
	for i := range resources {
		// Request an immediate reconcile so the resource does not wait for the
		// next poll interval after being unpaused.
		requestedAt := time.Now().Format(time.RFC3339)
		if err := patchAnnotations(ctx, client, &resources[i].Unstructured, map[string]*string{
			crossplanemeta.AnnotationKeyReconciliationPaused: nil,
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
