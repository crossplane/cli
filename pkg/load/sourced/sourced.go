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

// Package sourced provides a manifest together with the file it was loaded from.
package sourced

import "k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

// A Resource is a manifest with the file it was loaded from. The Resources that
// load.DecodeDocuments returns always have an Unstructured.
type Resource struct {
	*unstructured.Unstructured

	// Source is the file the manifest was loaded from, as the user gave it (or
	// as it was found in a directory they gave), or "-" for the standard input.
	Source string
}
