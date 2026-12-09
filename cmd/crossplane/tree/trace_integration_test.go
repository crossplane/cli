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

package tree

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alecthomas/kong"
	"github.com/google/go-cmp/cmp"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	un "k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/yaml"

	"github.com/crossplane/crossplane-runtime/v2/pkg/logging"

	pkgv1 "github.com/crossplane/crossplane/apis/v2/pkg/v1"

	"github.com/crossplane/cli/v2/internal/config"
	"github.com/crossplane/cli/v2/internal/testutils/integration"
)

func TestMain(m *testing.M) {
	integration.ReapOrphanedEnvtest(func(format string, args ...any) { fmt.Fprintf(os.Stderr, format+"\n", args...) })
	os.Exit(m.Run())
}

// TestTraceIntegration traces resources read from a real API server: a claim through its XR to the resources the
// XR composes, a cluster-scoped XR no claim binds, and a Configuration with its revisions and dependencies. Each
// case is a trace command line and what it prints, or the error it returns.
func TestTraceIntegration(t *testing.T) {
	cluster := integration.Start(t, integration.Setup{
		CRDDirs:    []string{"testdata/integration/crds"},
		SetupFiles: []string{"testdata/integration/setup.yaml", "testdata/integration/packages.yaml"},
		CrossplaneManagedResources: []integration.HierarchicalOwnershipRelation{
			integration.Composes("testdata/integration/xr.yaml",
				"testdata/integration/composed-ready.yaml",
				"testdata/integration/composed-failing.yaml"),
			integration.Composes("testdata/integration/xr-standalone.yaml",
				"testdata/integration/composed-standalone.yaml"),
		},
		XRDAPIVersion: integration.XRDV1,
	})

	// Revisions sort by creationTimestamp, which has one-second resolution, so the current revision is created a
	// second after the inactive one to make their order stable.
	time.Sleep(time.Second)
	createFromFile(t, cluster, "testdata/integration/packages-current-revision.yaml")
	setPackageStatus(t, cluster, "testdata/integration/packages.yaml", "testdata/integration/packages-current-revision.yaml")

	// trace loads its kubeconfig the way kubectl does.
	cluster.UseKubeconfig(t)

	// The resources trace finds, as parseTree reads them from its json or yaml output. No controller runs under
	// envtest, so the claim and XRs have no conditions.
	failing := &node{
		Kind: "NopResource", Name: "test-claim-xr-failing",
		Synced: "False ReconcileError: cannot observe external resource",
	}
	ready := &node{Kind: "NopResource", Name: "test-claim-xr-ready", Synced: "True ReconcileSuccess", Ready: "True Available"}
	claimTree := &node{Kind: "NopClaim", Name: "test-claim", Namespace: "test-namespace", Children: []*node{
		{Kind: "XNop", Name: "test-claim-xr", Children: []*node{failing, ready}},
	}}

	healthy := "True HealthyPackageRevision"
	installed := "True ActivePackageRevision"
	pkg := func(kind, name, image string, children ...*node) *node {
		return &node{Kind: kind, Name: name, Package: image, Installed: installed, Healthy: healthy, Children: children}
	}
	rev := func(kind, name, image, state string) *node {
		return &node{Kind: kind, Name: name, Package: image, Healthy: healthy, State: state}
	}
	configuration := func(children ...*node) *node {
		return pkg("Configuration", "platform", "xpkg.example.org/acme/platform:v1.0.0", children...)
	}
	platformInactive := rev("ConfigurationRevision", "platform-1111", "xpkg.example.org/acme/platform:v0.9.0", "Inactive")
	platformActive := rev("ConfigurationRevision", "platform-2222", "xpkg.example.org/acme/platform:v1.0.0", "Active")
	provider := func(children ...*node) *node {
		p := pkg("Provider", "provider-nop", "xpkg.example.org/acme/provider-nop:v0.5.0",
			append([]*node{rev("ProviderRevision", "provider-nop-aaaa", "xpkg.example.org/acme/provider-nop:v0.5.0", "Active")}, children...)...)
		p.Healthy = "False UnhealthyPackageRevision: runtime is not ready"

		return p
	}
	function := func(children ...*node) *node {
		return pkg("Function", "function-dummy", "xpkg.example.org/acme/function-dummy:v0.3.0",
			append(children, rev("FunctionRevision", "function-dummy-bbbb", "xpkg.example.org/acme/function-dummy:v0.3.0", "Active"))...)
	}

	type want struct {
		// stdout is the whole output, compared with trimLines. Only the cases that check a printer's wiring to
		// stdout set it.
		stdout string
		// tree is the json or yaml output, as parseTree reads it.
		tree *node
		// err is a substring of the error Run returns.
		err string
	}

	cases := map[string]struct {
		reason string
		args   []string
		want   want
	}{
		"Default": {
			reason: "The default printer should draw the claim, its XR and the XR's composed resources as a tree on stdout.",
			args:   []string{"nopclaim", "test-claim", "--namespace=test-namespace"},
			//nolint:dupword // Columns of the table repeat values.
			want: want{stdout: `
NAME                                      SYNCED   READY   STATUS
NopClaim/test-claim (test-namespace)      -        -
└─ XNop/test-claim-xr                     -        -
   ├─ NopResource/test-claim-xr-failing   False    -       ReconcileError: cannot observe external resource
   └─ NopResource/test-claim-xr-ready     True     True    Available
`},
		},
		"Wide": {
			reason: "The wide printer should add each composed resource's composition resource name.",
			args:   []string{"nopclaim", "test-claim", "--namespace=test-namespace", "-o", "wide"},
			//nolint:dupword // Columns of the table repeat values.
			want: want{stdout: `
NAME                                      RESOURCE   SYNCED   READY   STATUS
NopClaim/test-claim (test-namespace)                 -        -
└─ XNop/test-claim-xr                                -        -
   ├─ NopResource/test-claim-xr-failing   failing    False    -       ReconcileError: cannot observe external resource
   └─ NopResource/test-claim-xr-ready     ready      True     True    Available
`},
		},
		"CustomColumns": {
			reason: "The custom-columns printer should evaluate each column's JSONPath against every resource in the tree.",
			args:   []string{"nopclaim", "test-claim", "--namespace=test-namespace", "-o", `custom-columns=KIND:.kind,SYNCED:.status.conditions[?(@.type=="Synced")].status`},
			want: want{stdout: `
NAME                                      KIND          SYNCED
NopClaim/test-claim (test-namespace)      NopClaim      <none>
└─ XNop/test-claim-xr                     XNop          <none>
   ├─ NopResource/test-claim-xr-failing   NopResource   False
   └─ NopResource/test-claim-xr-ready     NopResource   True
`},
		},
		"Dot": {
			reason: "The dot printer should draw a node per resource, numbered breadth first, and an edge from each to its parent.",
			args:   []string{"nopclaim", "test-claim", "--namespace=test-namespace", "-o", "dot"},
			want: want{stdout: `graph  {
	
	n1[label="Name: NopClaim/test-claim\nApiVersion: trace.example.org/v1alpha1\nNamespace: test-namespace\nReady: \nSynced: \n",penwidth="2"];
	n2[label="Name: XNop/test-claim-xr\nApiVersion: trace.example.org/v1alpha1\nReady: \nSynced: \n",penwidth="2"];
	n3[label="Name: NopResource/test-claim-xr-failing\nApiVersion: nop.example.org/v1alpha1\nReady: \nSynced: False\n",penwidth="2"];
	n4[label="Name: NopResource/test-claim-xr-ready\nApiVersion: nop.example.org/v1alpha1\nReady: True\nSynced: True\n",penwidth="2"];
	n1--n2;
	n2--n3;
	n2--n4;
	
}`},
		},
		"YAML": {
			reason: "The yaml printer should print the claim's tree.",
			args:   []string{"nopclaim", "test-claim", "--namespace=test-namespace", "-o", "yaml"},
			want:   want{tree: claimTree},
		},
		"JSON": {
			reason: "The json printer should print the claim, its XR and the XR's composed resources with their conditions.",
			args:   []string{"nopclaim", "test-claim", "--namespace=test-namespace", "-o", "json"},
			want:   want{tree: claimTree},
		},
		"ConcurrencyOne": {
			reason: "Loading the tree one resource at a time should find the same tree, in the same order.",
			args:   []string{"nopclaim", "test-claim", "--namespace=test-namespace", "--concurrency=1", "-o", "json"},
			want:   want{tree: claimTree},
		},
		"TypeVersionGroupSlashName": {
			reason: "A TYPE.VERSION.GROUP/NAME resource argument should resolve to the claim.",
			args:   []string{"nopclaims.v1alpha1.trace.example.org/test-claim", "-n", "test-namespace", "-o", "json"},
			want:   want{tree: claimTree},
		},
		"KindSlashName": {
			reason: "A kind, rather than a plural, with the name after a slash should resolve to the claim.",
			args:   []string{"NopClaim/test-claim", "-n", "test-namespace", "-o", "json"},
			want:   want{tree: claimTree},
		},
		"PluralSeparateName": {
			reason: "A plural resource argument with a separate name argument should resolve to the claim.",
			args:   []string{"nopclaims", "test-claim", "-n", "test-namespace", "-o", "json"},
			want:   want{tree: claimTree},
		},
		"ShowConnectionSecrets": {
			reason: "With --show-connection-secrets the claim's and the XR's connection secrets should follow their other children.",
			args:   []string{"nopclaim", "test-claim", "--namespace=test-namespace", "--show-connection-secrets", "-o", "json"},
			want: want{tree: &node{Kind: "NopClaim", Name: "test-claim", Namespace: "test-namespace", Children: []*node{
				{Kind: "XNop", Name: "test-claim-xr", Children: []*node{
					failing, ready,
					{Kind: "Secret", Name: "test-claim-xr-conn", Namespace: "test-namespace"},
				}},
				{Kind: "Secret", Name: "test-claim-conn", Namespace: "test-namespace"},
			}}},
		},
		"ClusterScopedXR": {
			reason: "An XR no claim binds should be traced by name alone, with no namespace.",
			args:   []string{"xnop", "standalone-xr", "-o", "json"},
			want: want{tree: &node{Kind: "XNop", Name: "standalone-xr", Children: []*node{
				{Kind: "NopResource", Name: "standalone-xr-only", Synced: "True ReconcileSuccess", Ready: "True Available"},
			}}},
		},
		"ShowAncestors": {
			reason: "With --show-ancestors a composed resource should be traced from the top of its owner chain: the claim, then its XR, each with the path down as its only child.",
			args:   []string{"nopresources", "test-claim-xr-ready", "--show-ancestors", "-o", "json"},
			want: want{tree: &node{Kind: "NopClaim", Name: "test-claim", Namespace: "test-namespace", Children: []*node{
				{Kind: "XNop", Name: "test-claim-xr", Children: []*node{ready}},
			}}},
		},
		"ShowAncestorsAtTheTop": {
			reason: "With --show-ancestors a resource with no owners should print its tree unchanged.",
			args:   []string{"nopclaim", "test-claim", "--namespace=test-namespace", "--show-ancestors", "-o", "json"},
			want:   want{tree: claimTree},
		},
		"Nonexistent": {
			reason: "A resource that does not exist should be reported as such.",
			args:   []string{"nopclaim", "missing", "--namespace=test-namespace"},
			want: want{err: `cannot get requested resource: kind=NopClaim name=missing namespace=test-namespace ` +
				`(verify context, namespace, and that the resource exists): nopclaims.trace.example.org "missing" not found`},
		},
		"PackageDefaults": {
			reason: "By default a Configuration should show only its active revision, and each dependency once, with the dependency's active revision.",
			args:   []string{"configuration", "platform", "-o", "json"},
			want:   want{tree: configuration(platformActive, provider(), function())},
		},
		"PackageAllRevisionsAllDependencies": {
			reason: "With all revisions and all dependencies, the inactive revision, oldest first, and the Provider's own dependency on the Function should show too.",
			args:   []string{"configuration", "platform", "--show-package-revisions=all", "--show-package-dependencies=all", "-o", "json"},
			want:   want{tree: configuration(platformInactive, platformActive, provider(function()), function())},
		},
		"PackageNoRevisionsNoDependencies": {
			reason: "With no revisions and no dependencies, only the Configuration should show.",
			args:   []string{"configuration", "platform", "--show-package-revisions=none", "--show-package-dependencies=none", "-o", "json"},
			want:   want{tree: configuration()},
		},
		"PackageRuntimeConfigs": {
			reason: "With --show-package-runtime-configs the Function should show the runtime config it references before its revision.",
			args:   []string{"function", "function-dummy", "--show-package-runtime-configs", "-o", "json"},
			want:   want{tree: function(&node{Kind: "DeploymentRuntimeConfig", Name: "default"})},
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			stdout, err := runTrace(t, tc.args)

			if tc.want.err != "" {
				if err == nil || !strings.Contains(err.Error(), tc.want.err) {
					t.Fatalf("\n%s\nRun(): want error containing %q, got %v", tc.reason, tc.want.err, err)
				}

				return
			}

			if err != nil {
				t.Fatalf("\n%s\nRun(): %v", tc.reason, err)
			}

			if tc.want.tree != nil {
				if diff := cmp.Diff(tc.want.tree, parseTree(t, outputFormat(tc.args), stdout)); diff != "" {
					t.Errorf("\n%s\ntrace tree: -want, +got:\n%s", tc.reason, diff)
				}

				return
			}

			if diff := cmp.Diff(trimLines(tc.want.stdout), trimLines(stdout)); diff != "" {
				t.Errorf("\n%s\ntrace output: -want, +got:\n%s", tc.reason, diff)
			}
		})
	}
}

// runTrace parses args as the trace command's and runs it, returning what it prints.
func runTrace(t *testing.T, args []string) (string, error) {
	t.Helper()

	var c TraceCmd

	parser, err := kong.New(&c)
	if err != nil {
		t.Fatalf("kong.New(): %v", err)
	}

	kongCtx, err := parser.Parse(args)
	if err != nil {
		t.Fatalf("Parse(%v): %v", args, err)
	}

	var stdout bytes.Buffer
	kongCtx.Stdout = &stdout

	err = c.Run(t.Context(), kongCtx, logging.NewNopLogger(), &config.Config{})

	return stdout.String(), err
}

// node is a resource in a trace tree, with what trace reports of it, and its children's. Each condition is
// its status, then its reason and any message, as the default printer's columns and STATUS show them; a field the
// resource doesn't have is empty.
type node struct {
	Kind      string
	Name      string
	Namespace string
	Synced    string
	Ready     string
	Installed string
	Healthy   string
	// Package is a package's spec.package or a package revision's spec.image.
	Package string
	// State is a package revision's spec.desiredState.
	State    string
	Children []*node
}

// parseTree reads the tree trace printed in format, json with encoding/json so that YAML output fails it, and
// yaml with sigs.k8s.io/yaml. Children are left in the order trace printed them, which is deterministic and the
// text tree's: the XR client sorts each resource's children by apiVersion, kind and name, and the package client
// orders them runtime config, revisions oldest first, then dependencies in lock order.
func parseTree(t *testing.T, format, out string) *node {
	t.Helper()

	type printed struct {
		Object map[string]any `json:"object"`
		// Error is set when trace could not get the resource, which then keeps only the kind, name and namespace
		// it was looked up by, so it would otherwise match the node a test wants. A Go error marshals as {},
		// so only the key's presence says there was one.
		Error    json.RawMessage `json:"error"`
		Children []*printed      `json:"children"`
	}

	unmarshal := map[string]func([]byte, any) error{"json": json.Unmarshal, "yaml": func(b []byte, v any) error { return yaml.Unmarshal(b, v) }}[format]
	if unmarshal == nil {
		t.Fatalf("parseTree: unknown format %q", format)
	}

	var p printed
	if err := unmarshal([]byte(out), &p); err != nil {
		t.Fatalf("cannot unmarshal the %s output of trace: %v", format, err)
	}

	var toNode func(p *printed) *node
	toNode = func(p *printed) *node {
		o := &un.Unstructured{Object: p.Object}
		n := &node{Kind: o.GetKind(), Name: o.GetName(), Namespace: o.GetNamespace()}

		if len(p.Error) > 0 {
			t.Errorf("trace could not get %s %s: error %s", n.Kind, n.Name, p.Error)
		}

		conds, _, _ := un.NestedSlice(o.Object, "status", "conditions")
		for _, c := range conds {
			c, _ := c.(map[string]any)
			v := fmt.Sprintf("%v %v", c["status"], c["reason"])
			if m, ok := c["message"].(string); ok && m != "" {
				v += ": " + m
			}

			switch c["type"] {
			case "Synced":
				n.Synced = v
			case "Ready":
				n.Ready = v
			case "Installed":
				n.Installed = v
			case "Healthy":
				n.Healthy = v
			}
		}

		n.Package, _, _ = un.NestedString(o.Object, "spec", "package")
		if img, _, _ := un.NestedString(o.Object, "spec", "image"); img != "" {
			n.Package = img
		}

		n.State, _, _ = un.NestedString(o.Object, "spec", "desiredState")

		for _, c := range p.Children {
			n.Children = append(n.Children, toNode(c))
		}

		return n
	}

	return toNode(&p)
}

// outputFormat returns the value of the -o flag in args.
func outputFormat(args []string) string {
	if i := slices.Index(args, "-o"); i >= 0 && i+1 < len(args) {
		return args[i+1]
	}

	return "default"
}

// createFromFile creates the resources in path.
func createFromFile(t *testing.T, cluster *integration.Cluster, path string) {
	t.Helper()

	objs, err := integration.ReadResourcesFromFile(path)
	if err != nil {
		t.Fatal(err)
	}

	for _, o := range objs {
		if err := cluster.Client.Create(cluster.Context, o); err != nil {
			t.Fatalf("cannot create %s %s: %v", o.GetKind(), o.GetName(), err)
		}
	}
}

// setPackageStatus writes the status each package and package revision in paths declares, which the API server
// drops on create, and gives each revision a controller reference to the package its parent package label names,
// as the package manager would.
func setPackageStatus(t *testing.T, cluster *integration.Cluster, paths ...string) {
	t.Helper()

	for _, path := range paths {
		objs, err := integration.ReadResourcesFromFile(path)
		if err != nil {
			t.Fatal(err)
		}

		for _, want := range objs {
			status, ok := want.Object["status"]
			if !ok {
				continue
			}

			got := &un.Unstructured{}
			got.SetGroupVersionKind(want.GroupVersionKind())

			if err := cluster.Client.Get(cluster.Context, client.ObjectKeyFromObject(want), got); err != nil {
				t.Fatalf("cannot get %s %s: %v", want.GetKind(), want.GetName(), err)
			}

			if parent := want.GetLabels()[pkgv1.LabelParentPackage]; parent != "" {
				owner := &un.Unstructured{}
				owner.SetAPIVersion(want.GetAPIVersion())
				owner.SetKind(strings.TrimSuffix(want.GetKind(), "Revision"))

				if err := cluster.Client.Get(cluster.Context, client.ObjectKey{Name: parent}, owner); err != nil {
					t.Fatalf("cannot get the package of %s %s: %v", want.GetKind(), want.GetName(), err)
				}

				got.SetOwnerReferences([]metav1.OwnerReference{*metav1.NewControllerRef(owner, owner.GroupVersionKind())})

				if err := cluster.Client.Update(cluster.Context, got); err != nil {
					t.Fatalf("cannot set the owner of %s %s: %v", want.GetKind(), want.GetName(), err)
				}
			}

			got.Object["status"] = status
			if err := cluster.Client.Status().Update(cluster.Context, got); err != nil {
				t.Fatalf("cannot set the status of %s %s: %v", want.GetKind(), want.GetName(), err)
			}
		}
	}
}

// trimLines drops leading and trailing blank lines, and the padding tabwriter leaves at the end of a line.
func trimLines(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	for i, l := range lines {
		lines[i] = strings.TrimRight(l, " ")
	}

	return strings.Join(lines, "\n")
}

// syncBuffer is a bytes.Buffer safe to read while watch mode writes to it.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()

	return b.buf.String()
}

// TestTraceWatchIntegration runs trace -w on XRs in a real API server, through watchResourceTree and its producer.
// Each case watches its own XR until the tree renders, changes something, then waits for the redraw, or for the
// watch to end. Hooks.Headless keeps the program off the terminal, which go test doesn't have.
func TestTraceWatchIntegration(t *testing.T) {
	cluster := integration.Start(t, integration.Setup{
		CRDDirs:    []string{"testdata/integration/crds"},
		SetupFiles: []string{"testdata/integration/setup.yaml"},
		CrossplaneManagedResources: []integration.HierarchicalOwnershipRelation{
			integration.Composes("testdata/integration/xr-watch-composed.yaml",
				"testdata/integration/composed-watch-composed.yaml"),
			integration.Composes("testdata/integration/xr-watch-xr.yaml",
				"testdata/integration/composed-watch-xr.yaml"),
			integration.Composes("testdata/integration/xr-watch-deleted.yaml",
				"testdata/integration/composed-watch-deleted.yaml"),
			integration.Composes("testdata/integration/xr-watch-cancelled.yaml",
				"testdata/integration/composed-watch-cancelled.yaml"),
		},
		XRDAPIVersion: integration.XRDV1,
	})

	cluster.UseKubeconfig(t)

	type want struct {
		// output is what stdout should come to contain after the change.
		output []string
		// exit is whether Run should return nil after the change.
		exit bool
	}

	cases := map[string]struct {
		reason string
		xr     string
		change func(t *testing.T, xr *un.Unstructured, cancel context.CancelFunc)
		want   want
	}{
		"ComposedResourceChanged": {
			reason: "A change to a composed resource should be redrawn. No watch covers it, so the periodic refresh picks it up.",
			xr:     "watch-composed",
			change: func(t *testing.T, _ *un.Unstructured, _ context.CancelFunc) {
				t.Helper()

				child := &un.Unstructured{}
				child.SetAPIVersion("nop.example.org/v1alpha1")
				child.SetKind("NopResource")
				if err := cluster.Client.Get(cluster.Context, client.ObjectKey{Name: "watch-composed-only"}, child); err != nil {
					t.Fatalf("cannot get the composed resource: %v", err)
				}

				conds, _, _ := un.NestedSlice(child.Object, "status", "conditions")
				for i, cond := range conds {
					if cond, ok := cond.(map[string]any); ok && cond["type"] == "Ready" {
						cond["status"] = "False"
						cond["reason"] = "Unavailable"
						cond["message"] = "watch-redraw-check"
						conds[i] = cond
					}
				}

				if err := un.SetNestedSlice(child.Object, conds, "status", "conditions"); err != nil {
					t.Fatalf("cannot set the composed resource's conditions: %v", err)
				}

				// The NopResource CRD has no status subresource, so its status is updated with the rest of it.
				if err := cluster.Client.Update(cluster.Context, child); err != nil {
					t.Fatalf("cannot update the composed resource's status: %v", err)
				}
			},
			want: want{output: []string{"Unavailable: watch-redraw-check"}},
		},
		"XRChanged": {
			reason: "A change to the XR should be redrawn without ending the watch. The periodic refresh re-reads the XR too, so the output can't show whether the watch event or the refresh redrew it.",
			xr:     "watch-xr",
			change: func(t *testing.T, xr *un.Unstructured, _ context.CancelFunc) {
				t.Helper()

				if err := cluster.Client.Get(cluster.Context, client.ObjectKeyFromObject(xr), xr); err != nil {
					t.Fatalf("cannot get the XR: %v", err)
				}

				// The XR's CRD comes from its XRD, which gives it a status subresource.
				if err := un.SetNestedSlice(xr.Object, []any{map[string]any{
					"type": "Synced", "status": "False", "reason": "ReconcileError", "message": "xr-redraw-check",
					"lastTransitionTime": "2026-01-01T00:00:00Z",
				}}, "status", "conditions"); err != nil {
					t.Fatalf("cannot set the XR's conditions: %v", err)
				}

				if err := cluster.Client.Status().Update(cluster.Context, xr); err != nil {
					t.Fatalf("cannot update the XR's status: %v", err)
				}
			},
			want: want{output: []string{"ReconcileError: xr-redraw-check"}},
		},
		"XRDeleted": {
			reason: "Deleting the watched XR should end the watch without an error.",
			xr:     "watch-deleted",
			change: func(t *testing.T, xr *un.Unstructured, _ context.CancelFunc) {
				t.Helper()

				if err := cluster.Client.Delete(cluster.Context, xr); err != nil {
					t.Fatalf("cannot delete the XR: %v", err)
				}
			},
			want: want{exit: true},
		},
		"ContextCancelled": {
			reason: "Cancelling Run's context should end the watch without an error.",
			xr:     "watch-cancelled",
			change: func(_ *testing.T, _ *un.Unstructured, cancel context.CancelFunc) {
				cancel()
			},
			want: want{exit: true},
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			xr := &un.Unstructured{}
			xr.SetAPIVersion("trace.example.org/v1alpha1")
			xr.SetKind("XNop")
			xr.SetName(tc.xr)

			var c TraceCmd

			parser, err := kong.New(&c)
			if err != nil {
				t.Fatalf("kong.New(): %v", err)
			}

			kongCtx, err := parser.Parse([]string{"xnop", tc.xr, "-w"})
			if err != nil {
				t.Fatalf("Parse(): %v", err)
			}

			stdout := &syncBuffer{}
			kongCtx.Stdout = stdout
			c.Hooks = &Hooks{Headless: true}

			ctx, cancel := context.WithCancel(t.Context())
			done := make(chan error, 1)
			go func() { done <- c.Run(ctx, kongCtx, logging.NewNopLogger(), &config.Config{}) }()

			// Cancelling must end the watch on its own, so cleanup waits for that before deleting the XR, which
			// would end it too. Deleting the XR also keeps it from showing up in another case.
			exited := false
			t.Cleanup(func() {
				cancel()

				if !exited {
					select {
					case <-done:
					case <-time.After(30 * time.Second):
						t.Errorf("watch didn't end after its context was cancelled")
					}
				}

				// The subtest's t.Context() is done once cleanup runs; the cluster's is the parent test's.
				if err := cluster.Client.Delete(cluster.Context, xr.DeepCopy()); client.IgnoreNotFound(err) != nil {
					t.Errorf("cannot delete the XR: %v", err)
				}
			})

			// waitFor waits for stdout to contain each of want, failing if Run returns or the deadline passes first.
			waitFor := func(what string, want ...string) {
				t.Helper()

				deadline := time.After(30 * time.Second)
				for {
					out := stdout.String()
					if !slices.ContainsFunc(want, func(s string) bool { return !strings.Contains(out, s) }) {
						return
					}

					select {
					case err := <-done:
						exited = true
						t.Fatalf("\n%s\nRun returned before it could %s: %v\nstdout:\n%s", tc.reason, what, err, out)
					case <-deadline:
						t.Fatalf("\n%s\nwatch didn't %s in time; stdout:\n%s", tc.reason, what, out)
					case <-time.After(100 * time.Millisecond):
					}
				}
			}

			waitFor("render the tree", "XNop/"+tc.xr, "NopResource/"+tc.xr+"-only")

			tc.change(t, xr, cancel)

			if !tc.want.exit {
				waitFor("redraw the changed tree", tc.want.output...)
				return
			}

			select {
			case err := <-done:
				exited = true
				if err != nil {
					t.Errorf("\n%s\nRun(): %v", tc.reason, err)
				}
			case <-time.After(30 * time.Second):
				t.Errorf("\n%s\nwatch didn't end in time; stdout:\n%s", tc.reason, stdout.String())
			}
		})
	}
}
