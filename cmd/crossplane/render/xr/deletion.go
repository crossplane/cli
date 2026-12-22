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

package xr

import (
	"fmt"

	"k8s.io/utils/ptr"

	ucomposite "github.com/crossplane/crossplane-runtime/v2/pkg/resource/unstructured/composite"

	apiextensionsv1 "github.com/crossplane/crossplane/apis/v2/apiextensions/v1"
)

// ignoredDeletionPolicyWarning returns a warning if the XR was deleted and
// render ignores its deletion policy, because function-controlled deletion
// isn't enabled. It returns an empty string otherwise. Like Crossplane, it uses
// the policy recorded in the XR's status if there is one, and the Composition's
// otherwise. Legacy XRs have no deletion policy.
func ignoredDeletionPolicyWarning(xr *ucomposite.Unstructured, comp *apiextensionsv1.Composition, legacy, enabled bool) string {
	if enabled || legacy || xr.GetDeletionTimestamp() == nil {
		return ""
	}

	p := xr.GetDeletionPolicy()
	if p == "" {
		p = comp.Spec.DeletionPolicy
	}

	switch p {
	case apiextensionsv1.CompositionDeletionPolicyForeground, apiextensionsv1.CompositionDeletionPolicyPipeline:
		return fmt.Sprintf("warning: the deletionPolicy %s is ignored without --enable-function-controlled-deletion, so Crossplane deletes no composed resources", p)
	case apiextensionsv1.CompositionDeletionPolicyBackground:
		return ""
	default:
		return ""
	}
}

// legacyXRD returns true if the XRD defines legacy XRs. Like Crossplane, it
// treats a v1 XRD without a scope as LegacyCluster, which is the v1 default.
func legacyXRD(xrd *apiextensionsv1.CompositeResourceDefinition) bool {
	scope := ptr.Deref(xrd.Spec.Scope, "")
	if xrd.APIVersion == apiextensionsv1.SchemeGroupVersion.String() {
		scope = ptr.Deref(xrd.Spec.Scope, apiextensionsv1.CompositeResourceScopeLegacyCluster)
	}
	return scope == apiextensionsv1.CompositeResourceScopeLegacyCluster
}
