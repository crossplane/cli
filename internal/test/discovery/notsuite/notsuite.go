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

// Package notsuite says what a document that is not a test suite is. A test suite
// never comes here: it is validated, and this is for everything else that a
// directory of tests holds. A document is unknown, because there is nothing to lint
// in it, or a warning, because it looks like a test suite with a mistake in it, and
// would otherwise go unchecked.
package notsuite

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	extv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"

	"github.com/crossplane/crossplane-runtime/v2/pkg/errors"

	"github.com/crossplane/cli/v2/pkg/load"
)

// A Classification says what a document that is not a test suite is.
type Classification struct {
	// Warning is true for a document that looks like a test suite, with a mistake in
	// it. Otherwise it is unknown.
	Warning bool

	// Reasons say why. A reason is a label and, when there is one, the detail, which
	// is the error of the parser or of the decoder as it is.
	Reasons []string
}

// A Classifier knows what the CRDs say about the test suites: the apiVersions and
// kinds they can have. It tells what is almost one, and what the mistake is.
type Classifier struct {
	// groups are the groups of the CRDs.
	groups map[string]bool

	// apiVersions are the valid apiVersions: each group with each of its versions.
	apiVersions map[string]bool

	// kinds are the valid kinds.
	kinds map[string]bool
}

// New returns a Classifier for the test suites that the CRDs define.
func New(crds []*extv1.CustomResourceDefinition) Classifier {
	c := Classifier{groups: map[string]bool{}, apiVersions: map[string]bool{}, kinds: map[string]bool{}}

	for _, crd := range crds {
		c.groups[crd.Spec.Group] = true
		c.kinds[crd.Spec.Names.Kind] = true

		for _, v := range crd.Spec.Versions {
			c.apiVersions[crd.Spec.Group+"/"+v.Name] = true
		}
	}

	return c
}

// Manifest classifies a manifest that is not a test suite, by its apiVersion and kind.
func (c Classifier) Manifest(apiVersion, kind string) Classification {
	return c.manifest(apiVersion, kind, false)
}

// manifest is Manifest, for a document whose apiVersion may be there and not a string,
// which the caller says, as the apiVersion is then empty.
func (c Classifier) manifest(apiVersion, kind string, apiVersionNotString bool) Classification {
	possible, reasons := c.check(apiVersion, kind, apiVersionNotString)

	return Classification{Warning: possible, Reasons: reasons}
}

// Skipped classifies a document that is not a manifest, or that cannot be parsed or
// decoded: unknown, with the reasons, or a warning if it looks like a test suite.
func (c Classifier) Skipped(s load.Skipped) Classification {
	switch s.Reason {
	case load.SkipInvalidYAML:
		if reasons := c.declared(s, "invalid YAML"); reasons != nil {
			return Classification{Warning: true, Reasons: reasons}
		}

		return unknown(fmt.Sprintf("invalid YAML: %s", errorOf(s)))
	case load.SkipUndecodable:
		// What it declares is what was retained: a field that is not a string, such as
		// kind: 5, is not, but the other may be.
		if reasons := c.declared(s, "invalid manifest"); reasons != nil {
			return Classification{Warning: true, Reasons: reasons}
		}

		return unknown(fmt.Sprintf("invalid manifest: %s", errorOf(s)))
	case load.SkipUnreadable:
		var noFiles *load.NoYAMLFilesError
		if errors.As(s.Err, &noFiles) {
			if noFiles.SubdirectoriesSkipped {
				return unknown("no YAML files found", "subdirectories are searched only with --recursive")
			}

			return unknown("no YAML files found")
		}

		return Classification{Warning: true, Reasons: []string{fmt.Sprintf("cannot read: %v", s.Err)}}
	case load.SkipNotMapping:
		return unknown("not a Kubernetes manifest: a list or a single value")
	case load.SkipNotManifest, load.SkipEmpty:
	}

	// A mapping with no kind may have an apiVersion, which is not missing if it is not
	// a string, such as apiVersion: 5.
	return c.manifest(s.APIVersion, "", s.APIVersionNotString)
}

func unknown(reasons ...string) Classification {
	return Classification{Reasons: reasons}
}

// A fieldMatch says how the value of apiVersion or kind compares with the valid ones.
type fieldMatch int

const (
	// matchNone is a field that is missing, or has another value.
	matchNone fieldMatch = iota

	// matchCase is a value that is a valid one, except for the case.
	matchCase

	// matchGroup is an apiVersion of the group of a CRD, with a version it does not have.
	matchGroup

	// matchExact is a valid value.
	matchExact
)

func compare(value string, valid map[string]bool) fieldMatch {
	if value == "" {
		return matchNone
	}

	if valid[value] {
		return matchExact
	}

	for v := range valid {
		if strings.EqualFold(v, value) {
			return matchCase
		}
	}

	return matchNone
}

// check says what to say of a document that is not a test suite. It takes the
// apiVersion and the kind of the document, which are empty if it has none, and
// whether its apiVersion is there and not a string.
//
// It says whether the document is possibly a test suite, and why not or why:
//   - If neither the apiVersion nor the kind matches, it is not. The reasons say
//     what is missing (an apiVersion that is not a string is not missing), or that
//     it is not a test suite.
//   - If one of them matches, it is possibly one. A match is a valid value, a valid
//     value except for the case, or, for the apiVersion, a group of the API with
//     another version.
//   - The reasons of a possible test suite say what is missing or wrong in each
//     field, and quote the lines that match.
func (c Classifier) check(apiVersion, kind string, apiVersionNotString bool) (possible bool, reasons []string) {
	apiVersionMatch, kindMatch := compare(apiVersion, c.apiVersions), compare(kind, c.kinds)

	// A group of the API with a version it does not have is a mistake in a test suite,
	// as it is for a document that cannot be parsed (see declares).
	if declared, _ := c.declares(apiVersion, ""); declared && apiVersionMatch == matchNone {
		apiVersionMatch = matchGroup
	}

	if apiVersionMatch == matchNone && kindMatch == matchNone {
		switch {
		case apiVersionNotString:
			reasons = append(reasons, "apiVersion is not a string")
		case apiVersion == "":
			reasons = append(reasons, "missing apiVersion")
		}

		if kind == "" {
			reasons = append(reasons, "missing kind")
		}

		if reasons == nil {
			reasons = []string{"not a test suite"}
		}

		return false, reasons
	}

	if apiVersionMatch != matchExact {
		reasons = append(reasons, problem("apiVersion", apiVersion))
	}

	if kindMatch != matchExact {
		reasons = append(reasons, problem("kind", kind))
	}

	if apiVersionMatch != matchNone {
		reasons = append(reasons, possibleTestSuite("apiVersion", apiVersion))
	}

	if kindMatch != matchNone {
		reasons = append(reasons, possibleTestSuite("kind", kind))
	}

	return true, reasons
}

// problem says what is wrong with a field: it is missing, or it has a wrong value.
func problem(field, value string) string {
	if value == "" {
		return "missing " + field
	}

	return fmt.Sprintf("wrong %s: %s", field, value)
}

// possibleTestSuite says that a document may be a test suite, because of the value of
// a field.
func possibleTestSuite(field, value string) string {
	return fmt.Sprintf("possible test suite: %s is %q", field, value)
}

// declares says which of the apiVersion and the kind of a document are the ones of a
// test suite: an apiVersion in the group of a CRD, with any version, and a kind of a
// CRD, in any case. For a document that cannot be parsed, that is all there is.
func (c Classifier) declares(apiVersion, kind string) (apiVersionDeclared, kindDeclared bool) {
	if group, _, found := strings.Cut(apiVersion, "/"); found {
		for g := range c.groups {
			if strings.EqualFold(g, group) {
				apiVersionDeclared = true
			}
		}
	}

	for k := range c.kinds {
		if strings.EqualFold(k, kind) {
			kindDeclared = true
		}
	}

	return apiVersionDeclared, kindDeclared
}

// declared says what to say of a document that cannot be parsed or decoded but declares
// a test suite: the label and the error, and what it declares. It is nil when it declares
// neither: other broken YAML, such as a Helm template, is not a test suite.
func (c Classifier) declared(s load.Skipped, label string) []string {
	apiVersionDeclared, kindDeclared := c.declares(s.APIVersion, s.Kind)
	if !apiVersionDeclared && !kindDeclared {
		return nil
	}

	reasons := []string{fmt.Sprintf("%s: %s", label, errorOf(s))}

	if apiVersionDeclared {
		reasons = append(reasons, possibleTestSuite("apiVersion", s.APIVersion))
	}

	if kindDeclared {
		reasons = append(reasons, possibleTestSuite("kind", s.Kind))
	}

	return reasons
}

// parserLine is the line that the YAML parser says, as it writes it.
var parserLine = regexp.MustCompile(`yaml: line (\d+):`)

// errorOf returns why a document was skipped. The parser counts the lines from the
// start of the document it was given, which is the start of the file only for the
// first document of it, so the line in its error is made the one of the file, where
// the user looks. An error without a line is as it is.
func errorOf(s load.Skipped) string {
	if s.Err == nil {
		return ""
	}

	msg := s.Err.Error()

	if s.Reason != load.SkipInvalidYAML || s.Document.StartLine <= 1 {
		return msg
	}

	return parserLine.ReplaceAllStringFunc(msg, func(m string) string {
		n, err := strconv.Atoi(parserLine.FindStringSubmatch(m)[1])
		if err != nil {
			return m
		}

		return fmt.Sprintf("yaml: line %d:", n+s.Document.StartLine-1)
	})
}
