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

package printer

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/crossplane/cli/v2/pkg/resource"
)

func TestNewCustomColumnsPrinter(t *testing.T) {
	cases := map[string]struct {
		reason string
		spec   string
		err    error
	}{
		"SingleColumn": {
			reason: "Should accept a single HEADER:JSONPATH column.",
			spec:   "KIND:.kind",
		},
		"MultipleColumnsRelaxedPaths": {
			reason: "Should accept multiple columns with all the relaxed JSONPath formats kubectl accepts.",
			spec:   "KIND:kind,NAME:{.metadata.name},CREATED:{metadata.creationTimestamp},SYNCED:.status.conditions[?(@.type==\"Synced\")].status",
		},
		"AgeFunc": {
			reason: "Should accept an expression wrapped in age(), with the relaxed JSONPath formats inside.",
			spec:   "AGE:age(.metadata.creationTimestamp),ALSO:age(metadata.creationTimestamp)",
		},
		"EmptyAgeFunc": {
			reason: "Should reject an age() without a JSONPath expression inside.",
			spec:   "AGE:age()",
			err:    cmpopts.AnyError,
		},
		"UnclosedAgeFunc": {
			reason: "Should reject an age( without a closing parenthesis, it is not a valid JSONPath either.",
			spec:   "AGE:age(.metadata.creationTimestamp",
			err:    cmpopts.AnyError,
		},
		"EmptySpec": {
			reason: "Should reject an empty spec.",
			spec:   "",
			err:    cmpopts.AnyError,
		},
		"MissingPath": {
			reason: "Should reject a column without a JSONPath expression.",
			spec:   "KIND",
			err:    cmpopts.AnyError,
		},
		"MissingHeader": {
			reason: "Should reject a column without a header.",
			spec:   ":.kind",
			err:    cmpopts.AnyError,
		},
		"InvalidPath": {
			reason: "Should reject a column with an invalid JSONPath expression.",
			spec:   "KIND:{.kind",
			err:    cmpopts.AnyError,
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := NewCustomColumnsPrinter(tc.spec)
			if diff := cmp.Diff(tc.err, err, cmpopts.EquateErrors()); diff != "" {
				t.Errorf("%s\nNewCustomColumnsPrinter(%q): -want err, +got err:\n%s", tc.reason, tc.spec, diff)
			}
		})
	}
}

func TestCustomColumnsPrinterPrint(t *testing.T) {
	type args struct {
		spec     string
		resource *resource.Resource
	}

	type want struct {
		output string
		err    error
	}

	cases := map[string]struct {
		reason string
		args   args
		want   want
	}{
		"ResourceWithChildren": {
			reason: "Should evaluate every column's JSONPath against each resource in the tree, printing <none> when there is no match.",
			args: args{
				// NOTE: as kubectl, dots in a map key must be escaped, even
				// in the bracket notation.
				spec:     `KIND:.kind,SYNCED:.status.conditions[?(@.type=="Synced")].status,RESOURCE:.metadata.annotations['crossplane\.io/composition-resource-name']`,
				resource: GetComplexResource(),
			},
			want: want{
				// Note: Use spaces instead of tabs for indentation
				output: `
NAME                                                   KIND             SYNCED    RESOURCE
ObjectStorage/test-resource (default)                  ObjectStorage    True      <none>
└─ XObjectStorage/test-resource-hash                   XObjectStorage   True      <none>
   ├─ Bucket/test-resource-bucket-hash                 Bucket           True      one
   │  ├─ User/test-resource-child-1-bucket-hash        User             True      two
   │  ├─ User/test-resource-child-mid-bucket-hash      User             False     three
   │  └─ User/test-resource-child-2-bucket-hash        User             True      four
   │     └─ User/test-resource-child-2-1-bucket-hash   User             True      
   └─ User/test-resource-user-hash                     User             Unknown   <none>
`,
				err: nil,
			},
		},
		"PackageWithChildren": {
			reason: "Should evaluate the columns against packages too, they are plain resources to this printer.",
			args: args{
				spec:     "PACKAGE:.spec.package",
				resource: GetComplexPackage(),
			},
			want: want{
				// Note: Use spaces instead of tabs for indentation
				output: `
NAME                                                                            PACKAGE
Configuration/platform-ref-aws                                                  xpkg.crossplane.io/crossplane/platform-ref-aws:v0.9.0
├─ ConfigurationRevision/platform-ref-aws-9ad7b5db2899                          <none>
└─ Configuration/crossplane-configuration-aws-network                           xpkg.crossplane.io/crossplane/configuration-aws-network:v0.7.0
   ├─ ConfigurationRevision/crossplane-configuration-aws-network-97be9100cfe1   <none>
   └─ Provider/crossplane-provider-aws-ec2                                      xpkg.crossplane.io/crossplane/provider-aws-ec2:v0.47.0
      ├─ ProviderRevision/crossplane-provider-aws-ec2-9ad7b5db2899              <none>
      └─ Provider/crossplane-provider-aws-something                             xpkg.crossplane.io/crossplane/provider-aws-something:v0.47.0
`,
				err: nil,
			},
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			p, err := NewCustomColumnsPrinter(tc.args.spec)
			if err != nil {
				t.Fatalf("NewCustomColumnsPrinter(%q): %v", tc.args.spec, err)
			}

			var buf bytes.Buffer

			err = p.Print(&buf, tc.args.resource)
			got := buf.String()

			if diff := cmp.Diff(tc.want.err, err, cmpopts.EquateErrors()); diff != "" {
				t.Errorf("%s\nPrint(): -want err, +got err:\n%s", tc.reason, diff)
			}

			if diff := cmp.Diff(strings.TrimSpace(tc.want.output), strings.TrimSpace(got)); diff != "" {
				t.Errorf("%s\nPrint(): -want, +got:\n%s", tc.reason, diff)
			}
		})
	}
}

func TestCustomColumnsPrinterPrintList(t *testing.T) {
	p, err := NewCustomColumnsPrinter("KIND:.kind")
	if err != nil {
		t.Fatalf("NewCustomColumnsPrinter(): %v", err)
	}

	var buf bytes.Buffer

	err = p.PrintList(&buf, &resource.ResourceList{
		Items: []*resource.Resource{
			GetSimpleResource(),
			GetSimpleResource(),
		},
	})
	if err != nil {
		t.Fatalf("PrintList(): %v", err)
	}

	want := `
NAME                                             KIND
SimpleResource/simple-resource (default)         SimpleResource
└─ XSimpleResource/simple-resource-hash          XSimpleResource
   └─ Something/simple-resource-something-hash   Something
SimpleResource/simple-resource (default)         SimpleResource
└─ XSimpleResource/simple-resource-hash          XSimpleResource
   └─ Something/simple-resource-something-hash   Something
`

	if diff := cmp.Diff(strings.TrimSpace(want), strings.TrimSpace(buf.String())); diff != "" {
		t.Errorf("Should print the headers once and every tree in the list.\nPrintList(): -want, +got:\n%s", diff)
	}
}

func TestCustomColumnsPrinterAgeFunc(t *testing.T) {
	p, err := NewCustomColumnsPrinter("AGE:age(.metadata.creationTimestamp),RAW:age(.kind),NONE:age(.metadata.deletionTimestamp)")
	if err != nil {
		t.Fatalf("NewCustomColumnsPrinter(): %v", err)
	}

	p.now = func() time.Time { return time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC) }

	m := DummyManifest("Bucket", "test-bucket", func(u *unstructured.Unstructured) {
		u.Object["metadata"].(map[string]any)["creationTimestamp"] = "2026-12-07T12:00:00Z"
	})

	var buf bytes.Buffer

	if err := p.Print(&buf, &resource.Resource{Unstructured: m}); err != nil {
		t.Fatalf("Print(): %v", err)
	}

	want := `
NAME                 AGE   RAW      NONE
Bucket/test-bucket   2d    Bucket   <none>
`

	if diff := cmp.Diff(strings.TrimSpace(want), strings.TrimSpace(buf.String())); diff != "" {
		t.Errorf("Should render age() timestamps as elapsed time, leave non-timestamps untouched and print <none> on no match.\nPrint(): -want, +got:\n%s", diff)
	}
}
