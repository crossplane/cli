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

import "testing"

func TestDeclaredIn(t *testing.T) {
	type args struct {
		raw string
	}
	type want struct {
		apiVersion string
		kind       string
	}

	cases := map[string]struct {
		reason string
		args   args
		want   want
	}{
		"Both": {
			reason: "The values of the two lines.",
			args:   args{raw: "apiVersion: test.crossplane.io/v1alpha1\nkind: CompositionTest\nspec: [\n"},
			want:   want{apiVersion: "test.crossplane.io/v1alpha1", kind: "CompositionTest"},
		},
		"None": {
			reason: "A document that declares neither has neither.",
			args:   args{raw: "key: [unclosed\n"},
			want:   want{},
		},
		"OnlyKind": {
			reason: "A document may declare only one of them.",
			args:   args{raw: "kind: CompositionTest\nspec: [\n"},
			want:   want{kind: "CompositionTest"},
		},
		"Quotes": {
			reason: "The quotes are not part of the value.",
			args:   args{raw: "apiVersion: \"v1\"\nkind: 'ConfigMap'\n"},
			want:   want{apiVersion: "v1", kind: "ConfigMap"},
		},
		"Comment": {
			reason: "A comment after the value is not part of it.",
			args:   args{raw: "kind: CompositionTest # a test suite\n"},
			want:   want{kind: "CompositionTest"},
		},
		"HashInQuotes": {
			reason: "A hash inside quotes is part of the value, not a comment.",
			args:   args{raw: "kind: \"CompositionTest#typo\"\napiVersion: 'test.crossplane.io#v1'\nspec: [\n"},
			want:   want{apiVersion: "test.crossplane.io#v1", kind: "CompositionTest#typo"},
		},
		"HashInPlain": {
			reason: "A hash that is not after a space is part of a plain value.",
			args:   args{raw: "kind: CompositionTest#typo\n"},
			want:   want{kind: "CompositionTest#typo"},
		},
		"OnlyAComment": {
			reason: "A comment after the key is not a value.",
			args:   args{raw: "kind: # CompositionTest\n"},
			want:   want{},
		},
		"WrongCaseKey": {
			reason: "A key is case sensitive, as in Kubernetes: Kind is not kind.",
			args:   args{raw: "APIVERSION: test.crossplane.io/v1alpha1\nKind: CompositionTest\n"},
			want:   want{},
		},
		"Indented": {
			reason: "An indented line is a field of something else, such as the kind of a reference, not what the document declares.",
			args:   args{raw: "spec:\n  compositeTypeRef:\n    apiVersion: example.org/v1\n    kind: XExample\n"},
			want:   want{},
		},
		"First": {
			reason: "The first line of each is the one that counts.",
			args:   args{raw: "kind: A\nkind: B\napiVersion: v1\napiVersion: v2\n"},
			want:   want{apiVersion: "v1", kind: "A"},
		},
		"FirstEmpty": {
			reason: "An empty first declaration stays the one that counts: a later one does not replace it.",
			args:   args{raw: "kind: # empty\nkind: CompositionTest\napiVersion: # empty\napiVersion: v1\nspec: [\n"},
			want:   want{},
		},
		"NoValue": {
			reason: "A key with no value declares nothing.",
			args:   args{raw: "kind:\napiVersion:   \n"},
			want:   want{},
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			apiVersion, kind := declaredIn([]byte(tc.args.raw))
			if apiVersion != tc.want.apiVersion || kind != tc.want.kind {
				t.Errorf("%s\ndeclaredIn(...): want %q and %q, got %q and %q", tc.reason, tc.want.apiVersion, tc.want.kind, apiVersion, kind)
			}
		})
	}
}
