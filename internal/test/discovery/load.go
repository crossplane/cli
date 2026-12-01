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

package discovery

import (
	"fmt"
	"strings"

	"github.com/spf13/afero"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	testv1alpha1 "github.com/crossplane/cli/v2/apis/test/v1alpha1"
	"github.com/crossplane/cli/v2/internal/filesystem"
)

// load reads the file at path and classifies it by its apiVersion and kind.
func load(fs afero.Fs, path string) Finding {
	tm, data, err := filesystem.ReadTypeMeta(fs, path)
	if err != nil {
		return newFinding(path, FindingWarning, err.Error())
	}

	status, msg := classifyGVK(&tm)

	switch status {
	case FindingWarning:
		return newFinding(path, status, msg)
	case FindingLoaded:
		f := newFinding(path, status)
		f.Data = data

		return f
	case FindingUnknown:
	}

	return newFinding(path, status)
}

// classifyGVK classifies a file by its TypeMeta. The message says what is wrong
// with a warning.
func classifyGVK(tm *metav1.TypeMeta) (FindingStatus, string) {
	if tm.APIVersion == "" || tm.Kind == "" {
		return FindingUnknown, ""
	}

	isTestKind := tm.Kind == testv1alpha1.CompositionTestKind || tm.Kind == testv1alpha1.OperationTestKind

	group, _, _ := strings.Cut(tm.APIVersion, "/")
	if group != testv1alpha1.Group {
		// A test kind in another group is likely a typo.
		if isTestKind {
			return FindingWarning, fmt.Sprintf("kind=%q matches a Crossplane test type but apiVersion group %q is not %q — check your apiVersion", tm.Kind, group, testv1alpha1.Group)
		}

		return FindingUnknown, ""
	}

	if isTestKind && tm.APIVersion == testv1alpha1.Group+"/"+testv1alpha1.Version {
		return FindingLoaded, ""
	}

	// In the test group, but the version or kind is off: likely a typo.
	return FindingWarning, fmt.Sprintf("apiVersion=%q, kind=%q is not a known Crossplane test type", tm.APIVersion, tm.Kind)
}
