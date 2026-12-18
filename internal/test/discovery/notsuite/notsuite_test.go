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

package notsuite

import (
	"errors"
	"testing"

	"github.com/google/go-cmp/cmp"
	extv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"

	"github.com/crossplane/cli/v2/pkg/load"
)

func testClassifier() Classifier {
	return New([]*extv1.CustomResourceDefinition{{
		Spec: extv1.CustomResourceDefinitionSpec{
			Group: "test.crossplane.io",
			Names: extv1.CustomResourceDefinitionNames{Kind: "CompositionTest"},
			Versions: []extv1.CustomResourceDefinitionVersion{
				{Name: "v1alpha1"},
				{Name: "v1"},
			},
		},
	}, {
		Spec: extv1.CustomResourceDefinitionSpec{
			Group:    "test.crossplane.io",
			Names:    extv1.CustomResourceDefinitionNames{Kind: "OperationTest"},
			Versions: []extv1.CustomResourceDefinitionVersion{{Name: "v1alpha1"}},
		},
	}})
}

func TestCompare(t *testing.T) {
	valid := map[string]bool{"CompositionTest": true}

	cases := map[string]struct {
		reason string
		value  string
		want   fieldMatch
	}{
		"Empty":     {reason: "A missing field matches nothing.", value: "", want: matchNone},
		"Exact":     {reason: "A valid value is an exact match.", value: "CompositionTest", want: matchExact},
		"CaseOnly":  {reason: "A valid value with another case is a match of the case only.", value: "compositiontest", want: matchCase},
		"Typo":      {reason: "A typo matches nothing.", value: "CompositionTests", want: matchNone},
		"OtherKind": {reason: "Another kind matches nothing.", value: "Deployment", want: matchNone},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			if got := compare(tc.value, valid); got != tc.want {
				t.Errorf("\n%s\ncompare(%q): want %v, got %v", tc.reason, tc.value, tc.want, got)
			}
		})
	}
}

func TestClassifierCheck(t *testing.T) {
	type args struct {
		apiVersion string
		kind       string
	}

	type want struct {
		possible bool
		reasons  []string
	}

	cases := map[string]struct {
		reason string
		args   args
		want   want
	}{
		"NothingMatches": {
			reason: "A document of another type is not a test suite.",
			args:   args{apiVersion: "apps/v1", kind: "Deployment"},
			want:   want{reasons: []string{"not a test suite"}},
		},
		"NoApiVersionAndKind": {
			reason: "A document with neither says what is missing, one reason for each.",
			want:   want{reasons: []string{"missing apiVersion", "missing kind"}},
		},
		"NoKind": {
			reason: "A document of another type with no kind says it.",
			args:   args{apiVersion: "apps/v1"},
			want:   want{reasons: []string{"missing kind"}},
		},
		"OnlyKindMatches": {
			reason: "A valid kind with a wrong group is possibly a test suite.",
			args:   args{apiVersion: "tests.example.org/v1alpha1", kind: "CompositionTest"},
			want: want{possible: true, reasons: []string{
				"wrong apiVersion: tests.example.org/v1alpha1",
				`possible test suite: kind is "CompositionTest"`,
			}},
		},
		"OnlyApiVersionMatches": {
			reason: "A valid apiVersion with a typo in the kind is possibly a test suite.",
			args:   args{apiVersion: "test.crossplane.io/v1alpha1", kind: "COmpositionTest"},
			want: want{possible: true, reasons: []string{
				"wrong kind: COmpositionTest",
				`possible test suite: apiVersion is "test.crossplane.io/v1alpha1"`,
				`possible test suite: kind is "COmpositionTest"`,
			}},
		},
		"KindWithoutApiVersion": {
			reason: "A valid kind with no apiVersion is possibly a test suite, and says that the apiVersion is missing.",
			args:   args{kind: "OperationTest"},
			want: want{possible: true, reasons: []string{
				"missing apiVersion",
				`possible test suite: kind is "OperationTest"`,
			}},
		},
		"UnknownVersionOfTheGroup": {
			reason: "A document of the group with a version that no CRD has is possibly a test suite, as it is when it cannot be parsed.",
			args:   args{apiVersion: "test.crossplane.io/v1beta1", kind: "CompositionTset"},
			want: want{possible: true, reasons: []string{
				"wrong apiVersion: test.crossplane.io/v1beta1",
				"wrong kind: CompositionTset",
				`possible test suite: apiVersion is "test.crossplane.io/v1beta1"`,
			}},
		},
		"UnknownVersionOfTheGroupNoKind": {
			reason: "A document of the group with an unknown version and no kind says that the kind is missing.",
			args:   args{apiVersion: "test.crossplane.io/v1beta1"},
			want: want{possible: true, reasons: []string{
				"wrong apiVersion: test.crossplane.io/v1beta1",
				"missing kind",
				`possible test suite: apiVersion is "test.crossplane.io/v1beta1"`,
			}},
		},
		"VersionOfAnotherKind": {
			reason: "A version of the group that no CRD has is wrong, since each group is valid with its versions only.",
			args:   args{apiVersion: "test.crossplane.io/v2", kind: "OperationTest"},
			want: want{possible: true, reasons: []string{
				"wrong apiVersion: test.crossplane.io/v2",
				`possible test suite: apiVersion is "test.crossplane.io/v2"`,
				`possible test suite: kind is "OperationTest"`,
			}},
		},
	}

	m := testClassifier()

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			possible, reasons := m.check(tc.args.apiVersion, tc.args.kind)
			if possible != tc.want.possible {
				t.Errorf("\n%s\ncheck(%q, %q): want possible %v, got %v", tc.reason, tc.args.apiVersion, tc.args.kind, tc.want.possible, possible)
			}

			if diff := cmp.Diff(tc.want.reasons, reasons); diff != "" {
				t.Errorf("\n%s\ncheck(%q, %q): -want reasons, +got reasons:\n%s", tc.reason, tc.args.apiVersion, tc.args.kind, diff)
			}
		})
	}
}

func TestClassifierDeclared(t *testing.T) {
	parseErr := errors.New("did not find expected node content")

	cases := map[string]struct {
		reason string
		skip   load.Skipped
		want   []string
	}{
		"DeclaresBoth": {
			reason: "YAML that cannot be parsed and declares a test suite says so, with the error of the parser first.",
			skip:   load.Skipped{Err: parseErr, APIVersion: "test.crossplane.io/v1alpha1", Kind: "CompositionTest"},
			want: []string{
				"invalid YAML: did not find expected node content",
				`possible test suite: apiVersion is "test.crossplane.io/v1alpha1"`,
				`possible test suite: kind is "CompositionTest"`,
			},
		},
		"DeclaresKindOnly": {
			reason: "One of the two is enough.",
			skip:   load.Skipped{Err: parseErr, Kind: "OperationTest"},
			want: []string{
				"invalid YAML: did not find expected node content",
				`possible test suite: kind is "OperationTest"`,
			},
		},
		"KindInAnyCase": {
			reason: "The value is compared in any case, as a mistake in the case should not hide a test suite.",
			skip:   load.Skipped{Err: parseErr, Kind: "compositiontest"},
			want: []string{
				"invalid YAML: did not find expected node content",
				`possible test suite: kind is "compositiontest"`,
			},
		},
		"GroupOnlyIsNotEnough": {
			reason: "A document that only mentions the group is not a test suite, and is not a warning.",
			skip:   load.Skipped{Err: parseErr, APIVersion: "other.example.org/v1"},
			want:   nil,
		},
		"DeclaresNothing": {
			reason: "YAML that cannot be parsed and declares nothing, such as a Helm template, is not a test suite.",
			skip:   load.Skipped{Err: parseErr},
			want:   nil,
		},
	}

	m := testClassifier()

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			if diff := cmp.Diff(tc.want, m.declared(tc.skip, "invalid YAML")); diff != "" {
				t.Errorf("\n%s\ndeclared(...): -want, +got:\n%s", tc.reason, diff)
			}
		})
	}
}

func TestClassifierSkipped(t *testing.T) {
	cases := map[string]struct {
		reason string
		skip   load.Skipped
		want   Classification
	}{
		"InvalidYAMLThatDeclaresASuite": {
			reason: "YAML that cannot be parsed and declares a test suite is a warning.",
			skip:   load.Skipped{Reason: load.SkipInvalidYAML, Err: errors.New("bad"), Kind: "CompositionTest"},
			want: Classification{Warning: true, Reasons: []string{
				"invalid YAML: bad",
				`possible test suite: kind is "CompositionTest"`,
			}},
		},
		"InvalidYAML": {
			reason: "YAML that cannot be parsed and declares nothing, such as a Helm template, is unknown.",
			skip:   load.Skipped{Reason: load.SkipInvalidYAML, Err: errors.New("bad")},
			want:   Classification{Reasons: []string{"invalid YAML: bad"}},
		},
		"UndecodableThatDeclaresASuite": {
			reason: "A manifest that cannot be decoded, with the apiVersion of a test suite, is a warning: a mistake in a test suite must not pass --error-on-warnings.",
			skip:   load.Skipped{Reason: load.SkipUndecodable, Err: errors.New("cannot decode"), APIVersion: "test.crossplane.io/v1alpha1"},
			want: Classification{Warning: true, Reasons: []string{
				"invalid manifest: cannot decode",
				`possible test suite: apiVersion is "test.crossplane.io/v1alpha1"`,
			}},
		},
		"UndecodableWithAnotherVersion": {
			reason: "A manifest that cannot be decoded, with the group of the test suites and another version, is a warning too: it is a mistake in a test suite, as in invalid YAML.",
			skip:   load.Skipped{Reason: load.SkipUndecodable, Err: errors.New("cannot decode"), APIVersion: "test.crossplane.io/v1beta1"},
			want: Classification{Warning: true, Reasons: []string{
				"invalid manifest: cannot decode",
				`possible test suite: apiVersion is "test.crossplane.io/v1beta1"`,
			}},
		},
		"Undecodable": {
			reason: "A manifest that cannot be decoded is unknown, with the error of the decoder.",
			skip:   load.Skipped{Reason: load.SkipUndecodable, Err: errors.New("cannot decode")},
			want:   Classification{Reasons: []string{"invalid manifest: cannot decode"}},
		},
		"NoYAMLFiles": {
			reason: "A directory with no YAML files is unknown.",
			skip:   load.Skipped{Reason: load.SkipUnreadable, Err: &load.NoYAMLFilesError{}},
			want:   Classification{Reasons: []string{"no YAML files found"}},
		},
		"NoYAMLFilesSubdirectories": {
			reason: "If its subdirectories were not searched, it says where the files may be.",
			skip:   load.Skipped{Reason: load.SkipUnreadable, Err: &load.NoYAMLFilesError{SubdirectoriesSkipped: true}},
			want:   Classification{Reasons: []string{"no YAML files found", "subdirectories are searched only with --recursive"}},
		},
		"Unreadable": {
			reason: "A source that cannot be read is a warning, with the error of the system: it may have had a test suite.",
			skip:   load.Skipped{Reason: load.SkipUnreadable, Err: errors.New("stat x: no such file or directory")},
			want:   Classification{Warning: true, Reasons: []string{"cannot read: stat x: no such file or directory"}},
		},
		"NotMapping": {
			reason: "A list or a single value is unknown.",
			skip:   load.Skipped{Reason: load.SkipNotMapping},
			want:   Classification{Reasons: []string{"not a Kubernetes manifest: a list or a single value"}},
		},
		"NoKindWithApiVersionOfASuite": {
			reason: "A mapping with no kind and the apiVersion of a test suite is a warning.",
			skip:   load.Skipped{Reason: load.SkipNotManifest, APIVersion: "test.crossplane.io/v1alpha1"},
			want: Classification{Warning: true, Reasons: []string{
				"missing kind",
				`possible test suite: apiVersion is "test.crossplane.io/v1alpha1"`,
			}},
		},
		"ApiVersionNotAString": {
			reason: "An apiVersion that is not a string is not missing: it says so.",
			skip:   load.Skipped{Reason: load.SkipNotManifest, Document: load.Document{Raw: []byte("apiVersion: 5\n")}},
			want:   Classification{Reasons: []string{"apiVersion is not a string", "missing kind"}},
		},
		"ApiVersionInAnotherCase": {
			reason: "A key of another case is another field: the apiVersion is missing.",
			skip:   load.Skipped{Reason: load.SkipNotManifest, Document: load.Document{Raw: []byte("apiversion: v1\n")}},
			want:   Classification{Reasons: []string{"missing apiVersion", "missing kind"}},
		},
		"NoKindAndNoApiVersion": {
			reason: "A mapping with neither is unknown, and says what is missing.",
			skip:   load.Skipped{Reason: load.SkipNotManifest},
			want:   Classification{Reasons: []string{"missing apiVersion", "missing kind"}},
		},
	}

	c := testClassifier()

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			if diff := cmp.Diff(tc.want, c.Skipped(tc.skip)); diff != "" {
				t.Errorf("\n%s\nSkipped(...): -want, +got:\n%s", tc.reason, diff)
			}
		})
	}
}

func TestClassifierManifest(t *testing.T) {
	cases := map[string]struct {
		reason     string
		apiVersion string
		kind       string
		want       Classification
	}{
		"TypoInTheKind": {
			reason:     "A typo in the kind of a test suite is a warning, with the reasons.",
			apiVersion: "test.crossplane.io/v1alpha1",
			kind:       "COmpositionTest",
			want: Classification{Warning: true, Reasons: []string{
				"wrong kind: COmpositionTest",
				`possible test suite: apiVersion is "test.crossplane.io/v1alpha1"`,
				`possible test suite: kind is "COmpositionTest"`,
			}},
		},
		"Deployment": {
			reason:     "A Deployment is unknown.",
			apiVersion: "apps/v1",
			kind:       "Deployment",
			want:       Classification{Reasons: []string{"not a test suite"}},
		},
	}

	c := testClassifier()

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			if diff := cmp.Diff(tc.want, c.Manifest(tc.apiVersion, tc.kind)); diff != "" {
				t.Errorf("\n%s\nManifest(%q, %q): -want, +got:\n%s", tc.reason, tc.apiVersion, tc.kind, diff)
			}
		})
	}
}

func TestErrorOf(t *testing.T) {
	parse := errors.New("yaml: line 3: did not find expected node content")

	skipped := func(reason load.SkipReason, start int, err error) load.Skipped {
		return load.Skipped{Document: load.Document{StartLine: start}, Reason: reason, Err: err}
	}

	cases := map[string]struct {
		reason string
		skip   load.Skipped
		want   string
	}{
		"FirstDocument": {
			reason: "The first document starts at the line 1, so the line of the parser is the one of the file.",
			skip:   skipped(load.SkipInvalidYAML, 1, parse),
			want:   "yaml: line 3: did not find expected node content",
		},
		"LaterDocument": {
			reason: "The line of the parser counts from the start of the document, so it is made the one of the file.",
			skip:   skipped(load.SkipInvalidYAML, 14, parse),
			want:   "yaml: line 16: did not find expected node content",
		},
		"Wrapped": {
			reason: "The error of the parser can be wrapped by the converter, and the line is still found.",
			skip:   skipped(load.SkipInvalidYAML, 11, errors.New("error converting YAML to JSON: yaml: line 5: mapping values are not allowed")),
			want:   "error converting YAML to JSON: yaml: line 15: mapping values are not allowed",
		},
		"NoLine": {
			reason: "An error without a line is as it is.",
			skip:   skipped(load.SkipInvalidYAML, 14, errors.New("did not find expected node content")),
			want:   "did not find expected node content",
		},
		"NotTheParser": {
			reason: "The error of the decoder has no line of the parser, and is as it is, whatever it says.",
			skip:   skipped(load.SkipUndecodable, 14, errors.New("yaml: line 3: whatever")),
			want:   "yaml: line 3: whatever",
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			if diff := cmp.Diff(tc.want, errorOf(tc.skip)); diff != "" {
				t.Errorf("%s\nerrorOf(...): -want, +got:\n%s", tc.reason, diff)
			}
		})
	}
}
