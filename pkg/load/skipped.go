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

package load

import (
	"sigs.k8s.io/yaml"

	"github.com/crossplane/crossplane-runtime/v2/pkg/errors"
)

// A SkipReason says why DecodeDocument, or DecodeDocuments, did not turn a
// document into a manifest.
type SkipReason int

const (
	// SkipEmpty is a document with no content: it is empty, or has only comments.
	SkipEmpty SkipReason = iota

	// SkipNotManifest is a document that has no kind, such as a CI workflow, if it
	// is valid YAML and can be converted to JSON.
	SkipNotManifest

	// SkipInvalidYAML is a document that cannot be parsed as YAML, or converted to
	// JSON as the decoder does, with or without a kind. A Helm template cannot.
	SkipInvalidYAML

	// SkipUndecodable is a document that has a kind but cannot be decoded as a
	// manifest.
	SkipUndecodable

	// SkipUnreadable is a source that could not be read, or has nothing to read:
	// the document with an Err of a loader created with ReportUnreadable.
	SkipUnreadable
)

// Skipped is a document that DecodeDocument, or DecodeDocuments, did not turn
// into a manifest.
type Skipped struct {
	// Document is the document that was skipped, with its source and line.
	Document Document

	// Reason is why it was skipped.
	Reason SkipReason

	// Err is the underlying error, for SkipInvalidYAML, SkipUndecodable and
	// SkipUnreadable, and nil otherwise. Document identifies the source, which
	// SkipUnreadable errors may also include in their message. For
	// SkipUndecodable it can include a dump of the document.
	Err error
}

// newSkipped returns the Skipped for a document that the decoder failed on,
// classifying it: the reason it is skipped, and the underlying error if the
// reason has one. The decoder decides what a manifest is, so a document that it
// decodes is never classified: this only tells the failures apart, from the
// document and not from the error of the decoder.
func newSkipped(d Document, decodeErr error) *Skipped {
	// The decoder converts the YAML to JSON, so a document that cannot be
	// converted is invalid for it too, as a Helm template is: {{ .Values.x }} is
	// YAML with a mapping as a key.
	var content any
	if err := yaml.Unmarshal(d.Raw, &content); err != nil {
		return &Skipped{Document: d, Reason: SkipInvalidYAML, Err: errors.Cause(err)}
	}

	fields, isMapping := content.(map[string]any)

	switch _, hasKind := fields["kind"]; {
	case isMapping && len(fields) == 0:
		return &Skipped{Document: d, Reason: SkipEmpty}
	case !isMapping || !hasKind:
		return &Skipped{Document: d, Reason: SkipNotManifest}
	}

	return &Skipped{Document: d, Reason: SkipUndecodable, Err: decodeErr}
}
