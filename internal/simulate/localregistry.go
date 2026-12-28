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
	"context"

	"k8s.io/apimachinery/pkg/runtime"

	"github.com/crossplane/crossplane-runtime/v2/pkg/logging"

	pkgv1beta1 "github.com/crossplane/crossplane/apis/v2/pkg/v1beta1"

	k8client "github.com/crossplane/cli/v2/internal/diff/client/kubernetes"
	dp "github.com/crossplane/cli/v2/internal/diff/diffprocessor"
	"github.com/crossplane/cli/v2/internal/project"
)

// localRegistryMaterializer returns a materializer that runs functions whose
// images only a `crossplane project run` control plane's local registry has,
// e.g. a project's embedded functions, from its storage: the cluster's
// ImageConfigs say which packages those are and which registry container
// holds them. It returns nil, materializing nothing, when the cluster has no
// ImageConfigs or they cannot be read, e.g. on clusters without the CRD or
// the RBAC to list them; the normal pull path still applies then.
func localRegistryMaterializer(ctx context.Context, rc k8client.ResourceClient, logger logging.Logger) dp.PackageMaterializer {
	us, err := rc.ListResources(ctx, pkgv1beta1.ImageConfigGroupVersionKind, "")
	if err != nil {
		logger.Debug("Cannot list the cluster's ImageConfigs, not materializing any function images from a local registry", "error", err)
		return nil
	}

	ics := make([]pkgv1beta1.ImageConfig, 0, len(us))
	for _, u := range us {
		ic := pkgv1beta1.ImageConfig{}
		if err := runtime.DefaultUnstructuredConverter.FromUnstructured(u.Object, &ic); err != nil {
			logger.Debug("Cannot parse an ImageConfig, skipping it", "name", u.GetName(), "error", err)
			continue
		}
		// Only rewriting ImageConfigs can point at a local registry.
		if ic.Spec.RewriteImage == nil {
			continue
		}
		ics = append(ics, ic)
	}

	if len(ics) == 0 {
		return nil
	}

	return project.NewLocalRegistryMaterializer(ics, logger)
}
