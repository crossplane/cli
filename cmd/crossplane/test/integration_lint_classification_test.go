//go:build integration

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

package test_test

import (
	"testing"

	"github.com/crossplane/cli/v2/internal/testutils/integration/clitest"
	"github.com/crossplane/cli/v2/internal/testutils/integration/testharness"
)

// TestLintClassification is about what a document is when it is not a valid test
// suite: unknown, because there is nothing to lint, or a warning, because it looks
// like a test suite that has a mistake in it, which would go unchecked otherwise. A
// directory of tests can hold anything, and none of it stops the command.
func TestLintClassification(t *testing.T) {
	const (
		// The apiVersion and the kind of a test suite, to be used as the lines of a document.
		apiVersion = "apiVersion: test.crossplane.io/v1alpha1\n"
		kind       = "kind: CompositionTest\n"
	)

	apiLine := `possible test suite: apiVersion is "test.crossplane.io/v1alpha1"`

	cases := map[string]struct {
		reason string
		doc    string
		want   suite
	}{
		// Unknown: there is nothing to lint.
		"ManifestOfAnotherKind": {
			reason: "A manifest of Kubernetes is not a test suite, and is not validated as one.",
			doc:    testharness.Deployment,
			want:   notASuite("a.yaml", "Deployment", "workload"),
		},
		"ManifestOfCrossplane": {
			reason: "Nor is a manifest of Crossplane.",
			doc:    "apiVersion: apiextensions.crossplane.io/v1\nkind: Composition\nmetadata:\n  name: c\nspec:\n  mode: Pipeline\n  pipeline:\n  - step: s\n    functionRef:\n      name: f\n    input:\n      apiVersion: example.org/v1\n      kind: Input\n      metadata:\n        name: i\n",
			want:   notASuite("a.yaml", "Composition", "c"),
		},
		"NoKindAndNoAPIVersion": {
			reason: "A mapping that is not a manifest, such as a file of values, is unknown, and says what it lacks.",
			doc:    "region: us-west-2\nteam: devops\n",
			want:   unknown("a.yaml", "missing apiVersion", "missing kind"),
		},
		"AnotherAPIWithoutKind": {
			reason: "A mapping with an apiVersion of another API and no kind says that the kind is missing.",
			doc:    "apiVersion: apps/v1\nmetadata:\n  name: x\n",
			want:   unknown("a.yaml", "missing kind"),
		},
		"AnotherKindWithoutAPIVersion": {
			reason: "A mapping with a kind of another API and no apiVersion says that the apiVersion is missing.",
			doc:    "kind: Deployment\nmetadata:\n  name: x\n",
			want:   suite{Source: "a.yaml", Kind: "Deployment", Name: "x", Status: "unknown", Reasons: []string{"missing apiVersion"}},
		},
		"List": {
			reason: "A list is not a manifest.",
			doc:    "- a\n- b\n",
			want:   unknown("a.yaml", "not a Kubernetes manifest: a list or a single value"),
		},
		"Scalar": {
			reason: "A single value is not a manifest.",
			doc:    "just a string\n",
			want:   unknown("a.yaml", "not a Kubernetes manifest: a list or a single value"),
		},
		"EmptyMapping": {
			reason: "An empty mapping has nothing in it, as an empty file.",
			doc:    "{}\n",
			want:   unknown("a.yaml", "no content"),
		},
		"OnlyComments": {
			reason: "A file that has only comments has nothing in it.",
			doc:    "# nothing to see here\n# at all\n",
			want:   unknown("a.yaml", "no content"),
		},
		"HelmTemplate": {
			reason: "A template of Helm is not YAML: it is unknown, and does not stop the others.",
			doc:    "name: {{ .Release.Name }}\nreplicas: {{ .Values.replicas }}\n",
			want:   unknown("a.yaml", "invalid YAML"),
		},
		"BrokenYAMLThatOnlyMentionsTheGroup": {
			reason: "Broken YAML that mentions the group but declares no test suite is not a warning.",
			doc:    "# see test.crossplane.io\nimage: [unclosed\n",
			want:   unknown("a.yaml", "invalid YAML"),
		},
		"KindThatCannotBeDecoded": {
			reason: "A kind that is not a string cannot be decoded as a manifest.",
			doc:    "apiVersion: v1\nkind: 5\n",
			want:   unknown("a.yaml", "invalid manifest"),
		},

		// Warning: it looks like a test suite, with a mistake.
		"TypoInTheKind": {
			reason: "The apiVersion of a test suite and a typo in the kind is a warning that says what is wrong.",
			doc:    apiVersion + "kind: COmpositionTest\nmetadata:\n  name: typo\n",
			want: warning("a.yaml", "COmpositionTest", "typo",
				"wrong kind: COmpositionTest", apiLine, `possible test suite: kind is "COmpositionTest"`),
		},
		"KindInAnotherCase": {
			reason: "The kind of a test suite in another case is a mistake too, and the warning says the line.",
			doc:    apiVersion + "kind: compositiontest\nmetadata:\n  name: lower\n",
			want: warning("a.yaml", "compositiontest", "lower",
				"wrong kind: compositiontest", apiLine, `possible test suite: kind is "compositiontest"`),
		},
		"WrongGroup": {
			reason: "The kind of a test suite in another group is a warning, with the line of the kind.",
			doc:    "apiVersion: tests.example.org/v1alpha1\n" + kind + "metadata:\n  name: group\n",
			want: warning("a.yaml", "CompositionTest", "group",
				"wrong apiVersion: tests.example.org/v1alpha1", `possible test suite: kind is "CompositionTest"`),
		},
		"UnsupportedVersion": {
			reason: "A version of the group that is not served is a wrong apiVersion.",
			doc:    "apiVersion: test.crossplane.io/v2\n" + kind + "metadata:\n  name: version\n",
			want: warning("a.yaml", "CompositionTest", "version",
				"wrong apiVersion: test.crossplane.io/v2", `possible test suite: apiVersion is "test.crossplane.io/v2"`, `possible test suite: kind is "CompositionTest"`),
		},
		"APIVersionWithoutVersion": {
			reason: "An apiVersion that is only the group, with no slash, is a wrong apiVersion.",
			doc:    "apiVersion: test.crossplane.io\n" + kind + "metadata:\n  name: noslash\n",
			want: warning("a.yaml", "CompositionTest", "noslash",
				"wrong apiVersion: test.crossplane.io", `possible test suite: kind is "CompositionTest"`),
		},
		"KindWithoutAPIVersion": {
			reason: "The kind of a test suite and no apiVersion is a warning that says it is missing.",
			doc:    kind + "metadata:\n  name: noapi\n",
			want: warning("a.yaml", "CompositionTest", "noapi",
				"missing apiVersion", `possible test suite: kind is "CompositionTest"`),
		},
		"APIVersionWithoutKind": {
			reason: "The apiVersion of a test suite and no kind is a warning that says it is missing. It is not a manifest, so it has no name to show.",
			doc:    apiVersion + "metadata:\n  name: nokind\n",
			want: warning("a.yaml", "", "",
				"missing kind", apiLine),
		},
		"BrokenYAMLThatDeclaresATestSuite": {
			reason: "Broken YAML with the lines of a test suite is a warning, with the error of the parser and the lines.",
			doc:    apiVersion + kind + "spec: [unclosed\n",
			want: warning("a.yaml", "", "",
				"invalid YAML", apiLine, `possible test suite: kind is "CompositionTest"`),
		},
		"BrokenYAMLThatDeclaresOnlyTheKind": {
			reason: "One of the two lines is enough.",
			doc:    "kind: OperationTest\nspec: [unclosed\n",
			want: warning("a.yaml", "", "",
				"invalid YAML", `possible test suite: kind is "OperationTest"`),
		},
		"BrokenYAMLWithTheKeysInAnotherCase": {
			reason: "The keys are as in Kubernetes, in this case: Kind is not kind, so the document declares nothing.",
			doc:    "APIVERSION: test.crossplane.io/v1alpha1\nKind: CompositionTest\nspec: [unclosed\n",
			want:   unknown("a.yaml", "invalid YAML"),
		},
		"KindOfAReferenceInBrokenYAML": {
			reason: "An indented kind is a field of something else, such as a reference, and does not make a test suite.",
			doc:    "spec:\n  ref:\n    apiVersion: test.crossplane.io/v1alpha1\n    kind: CompositionTest\n  list: [unclosed\n",
			want:   unknown("a.yaml", "invalid YAML"),
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			testharness.Tree(t, map[string]string{"a.yaml": tc.doc})

			res, r := lintJSON(t, "a.yaml")

			// Neither kind fails the command by itself, but a file that has only these
			// has no test suite that was validated, and that does.
			clitest.AssertExit(t, tc.reason, res, 3, "could not lint all test suites: no test suite was validated")
			assertSuites(t, tc.reason, r, []suite{tc.want})
		})
	}
}
