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
	"context"
	"io"
	"strings"

	"github.com/alecthomas/kong"
	v1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/tools/clientcmd"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/crossplane/crossplane-runtime/v2/pkg/errors"
	"github.com/crossplane/crossplane-runtime/v2/pkg/logging"

	opsv1alpha1 "github.com/crossplane/crossplane/apis/v2/ops/v1alpha1"
	"github.com/crossplane/crossplane/apis/v2/pkg"

	"github.com/crossplane/cli/v2/cmd/crossplane/internal"
	"github.com/crossplane/cli/v2/cmd/crossplane/tree/internal/printer"
	"github.com/crossplane/cli/v2/internal/kube"
	"github.com/crossplane/cli/v2/pkg/resource"
	"github.com/crossplane/cli/v2/pkg/resource/ops"
	"github.com/crossplane/cli/v2/pkg/resource/xpkg"
	"github.com/crossplane/cli/v2/pkg/resource/xrm"
)

// Flags holds the flags and helpers shared by the commands that operate on
// a Crossplane resource and its tree of children. Commands embed it and
// implement their own Run.
type Flags struct {
	Resource string `arg:"" help:"Kind of the Crossplane resource, accepts the 'TYPE[.VERSION][.GROUP][/NAME]' format." predictor:"k8s_resource"`
	Name     string `arg:"" help:"Name of the Crossplane resource, if not passed as part of the resource."              optional:""              predictor:"k8s_resource_name"`

	// TODO(phisco): add support for all the usual kubectl flags; configFlags := genericclioptions.NewConfigFlags(true).AddFlags(...)
	Context                   string `default:""                                    help:"Kubernetes context."                                                                                                                              name:"context"                                                                 predictor:"context"              short:"c"`
	Namespace                 string `default:""                                    help:"Namespace of the resource."                                                                                                                       name:"namespace"                                                               predictor:"namespace"            short:"n"`
	Output                    string `default:""                                    help:"Output format. One of: default, wide, json, dot, yaml, custom-columns=<spec>, as kubectl. Defaults to the trace.output configuration file value." name:"output"                                                                  short:"o"`
	ShowAncestors             bool   `default:"false"                               help:"Show the resource's ancestors too, re-rooting the tree at its topmost owner."                                                                     name:"show-ancestors"`
	ShowConnectionSecrets     bool   `help:"Show connection secrets in the output." name:"show-connection-secrets"                                                                                                                          short:"s"`
	ShowOperations            string `default:"none"                                enum:"none,triggered,all"                                                                                                                               help:"Show operations related to each resource. One of: none, triggered, all." name:"show-operations"`
	ShowPackageDependencies   string `default:"unique"                              enum:"unique,all,none"                                                                                                                                  help:"Show package dependencies in the output. One of: unique, all, none."     name:"show-package-dependencies"`
	ShowPackageRevisions      string `default:"active"                              enum:"active,all,none"                                                                                                                                  help:"Show package revisions in the output. One of: active, all, none."        name:"show-package-revisions"`
	ShowPackageRuntimeConfigs bool   `default:"false"                               help:"Show package runtime configs in the output."                                                                                                      name:"show-package-runtime-configs"`
	Concurrency               int    `default:"5"                                   help:"load concurrency"                                                                                                                                 name:"concurrency"`
	Watch                     bool   `default:"false"                               help:"Watch for changes until resource deletion."                                                                                                       name:"watch"                                                                   short:"w"`

	Impersonation kube.ImpersonationFlags `embed:""`

	// Hooks is for tests; the CLI never sets it.
	Hooks *Hooks `kong:"-"`
}

// Hooks change how a command runs, so a test can run the real command.
// Fields left zero keep the CLI's behavior.
type Hooks struct {
	// Headless runs watch mode without reading the terminal and at a fixed
	// window size, since tests have no TTY.
	Headless bool
}

// target is the set of resources a command operates on, along with what it
// needs to build their trees and print them.
type target struct {
	client  client.WithWatch
	mapping *meta.RESTMapping
	rmapper meta.RESTMapper
	printer printer.Printer
	list    *resource.ResourceList
	// asList is true when no name was supplied and every resource of the kind
	// was listed.
	asList bool
	// requested is the resource that was asked for by name, if any. Building
	// the trees may re-root the list's items at their topmost ancestor; watch
	// mode keeps watching the resource that was actually requested.
	requested *resource.Resource
}

// getTarget resolves the requested resource and fetches it, or every resource
// of its kind if no name was supplied. It does not build the resource trees.
func (c *Flags) getTarget(ctx context.Context, logger logging.Logger) (*target, error) {
	// The flag has no static default so trace can fall back to the
	// trace.output value from the CLI configuration file; an output left
	// empty means the default format.
	output := c.Output
	if output == "" {
		output = string(printer.TypeDefault)
	}

	p, err := printer.New(output)
	if err != nil {
		return nil, errors.Wrap(err, errInitPrinter)
	}

	logger.Debug("Built printer", "output", output)

	clientconfig, client, rmapper, err := c.setupKubeClient(logger)
	if err != nil {
		return nil, err
	}

	res, name, err := c.getResourceAndName()
	if err != nil {
		return nil, errors.Wrap(err, errInvalidResourceAndName)
	}

	mapping, err := internal.MappingFor(rmapper, res)
	if err != nil {
		return nil, errors.Wrap(err, errGetMapping)
	}

	// Get Resource object. Contains k8s resource and all its children, also as Resource.
	rootRef := &v1.ObjectReference{
		Kind:       mapping.GroupVersionKind.Kind,
		APIVersion: mapping.GroupVersionKind.GroupVersion().String(),
		Name:       name,
	}
	if mapping.Scope.Name() == meta.RESTScopeNameNamespace {
		namespace := c.Namespace
		if namespace == "" {
			namespace, _, err = clientconfig.Namespace()
			if err != nil {
				return nil, errors.Wrap(err, errKubeNamespace)
			}
		}

		logger.Debug("Requested resource is namespaced", "namespace", namespace)
		rootRef.Namespace = namespace
	}

	// If no name is provided, we should print a list of resources.
	asList := name == ""

	logger.Debug("Getting resource tree", "rootRef", rootRef.String())
	var resourceList *resource.ResourceList
	if asList {
		// If no name is provided, we list all resources of the kind.
		logger.Debug("No name provided, listing all resources of the kind")
		resourceList = resource.ListResources(ctx, client, rootRef)
	} else {
		// If a name is provided, we get the specific resource.
		logger.Debug("Name provided, getting specific resource", "name", name)
		res := resource.GetResource(ctx, client, rootRef)
		resourceList = &resource.ResourceList{
			Items: []*resource.Resource{res},
			Error: res.Error,
		}
	}

	// We should just surface any error getting the root resource immediately.
	nameDisplay := name
	if nameDisplay == "" {
		nameDisplay = "<all>"
	}
	if resourceList.Error != nil {
		return nil, errors.Wrapf(resourceList.Error, errFmtGetResource, mapping.GroupVersionKind.Kind, nameDisplay, rootRef.Namespace)
	}

	t := &target{client: client, mapping: mapping, rmapper: rmapper, printer: p, list: resourceList, asList: asList}
	if !asList && len(resourceList.Items) > 0 {
		t.requested = resourceList.Items[0]
	}

	return t, nil
}

// print prints the target's resources, or watches the resource tree if watch
// mode was requested for a single resource.
func (c *Flags) print(ctx context.Context, k *kong.Context, logger logging.Logger, t *target) error {
	if c.Watch && t.requested != nil {
		return c.watchResourceTree(ctx, k, logger, t.client, t.requested, t.mapping, t.rmapper, t.printer)
	}

	return printResources(k.Stdout, t.printer, t.list, t.asList, c.Watch)
}

func (c *Flags) setupKubeClient(logger logging.Logger) (clientcmd.ClientConfig, client.WithWatch, meta.RESTMapper, error) {
	clientconfig := clientcmd.NewNonInteractiveDeferredLoadingClientConfig(
		clientcmd.NewDefaultClientConfigLoadingRules(),
		&clientcmd.ConfigOverrides{CurrentContext: c.Context},
	)

	kubeconfig, err := clientconfig.ClientConfig()
	if err != nil {
		return nil, nil, nil, errors.Wrap(err, errKubeConfig)
	}

	c.Impersonation.Apply(kubeconfig)

	// NOTE(phisco): We used to get them set as part of
	// https://github.com/kubernetes-sigs/controller-runtime/blob/2e9781e9fc6054387cf0901c70db56f0b0a63083/pkg/client/config/config.go#L96,
	// this new approach doesn't set them, so we need to set them here to avoid
	// being utterly slow.
	// TODO(phisco): make this configurable.
	if kubeconfig.QPS == 0 {
		kubeconfig.QPS = 20
	}

	if kubeconfig.Burst == 0 {
		kubeconfig.Burst = 30
	}

	logger.Debug("Found kubeconfig")

	cl, err := client.NewWithWatch(kubeconfig, client.Options{
		Scheme: scheme.Scheme,
	})
	if err != nil {
		return nil, nil, nil, errors.Wrap(err, errInitKubeClient)
	}

	// add package and operations schemes
	_ = pkg.AddToScheme(cl.Scheme())
	_ = opsv1alpha1.AddToScheme(cl.Scheme())

	// TODO(phisco): properly handle flags and switch to file backed cache
	// 	(restmapper.NewDeferredDiscoveryRESTMapper), as cli-runtime
	// 	pkg/resource Builder does.
	rmapper, err := kube.NewCachedRESTMapper(kubeconfig)
	if err != nil {
		return nil, nil, nil, errors.Wrap(err, errGetDiscoveryClient)
	}

	return clientconfig, cl, rmapper, nil
}

func (c *Flags) getResourceAndName() (string, string, error) {
	// If no resource was provided, error out (should never happen as it's
	// required by Kong)
	if c.Resource == "" {
		return "", "", errors.New(errInvalidResource)
	}

	// Split the resource into its components
	splittedResource := strings.Split(c.Resource, "/")
	length := len(splittedResource)

	if length == 1 {
		// Resource has only kind and the name is separately provided
		return splittedResource[0], c.Name, nil
	}

	if length == 2 {
		// If a name is separately provided, error out
		if c.Name != "" {
			return "", "", errors.New(errNameDoubled)
		}

		// Resource includes both kind and name
		return splittedResource[0], splittedResource[1], nil
	}

	// Handle the case when resource format is invalid
	return "", "", errors.New(errInvalidResource)
}

// buildResourceTrees builds the resource tree of each resource in the list in
// place. It does not attach related operations.
func (c *Flags) buildResourceTrees(ctx context.Context, resourceList *resource.ResourceList, mapping *meta.RESTMapping, client client.Client, logger logging.Logger) error {
	for i := range resourceList.Items {
		root := resourceList.Items[i]
		itemKind, itemName, itemNamespace := root.Unstructured.GetKind(), root.Unstructured.GetName(), root.Unstructured.GetNamespace()
		root, err := c.getResourceTree(ctx, root, mapping, client, logger)
		if err != nil {
			logger.Debug(errGetResource, "error", err)
			return errors.Wrapf(err, errFmtGetResourceTree, itemKind, itemName, itemNamespace)
		}

		logger.Debug("Got resource tree", "root", root)

		resourceList.Items[i] = root
	}

	return nil
}

// getResourceTrees builds the resource tree of each resource in the list in
// place, re-rooting each tree at its topmost ancestor and attaching the
// related operations, if requested.
func (c *Flags) getResourceTrees(ctx context.Context, resourceList *resource.ResourceList, mapping *meta.RESTMapping, client client.Client, rmapper meta.RESTMapper, logger logging.Logger) error {
	if err := c.buildResourceTrees(ctx, resourceList, mapping, client, logger); err != nil {
		return err
	}

	isPackage := xpkg.IsPackageType(mapping.GroupVersionKind.GroupKind())

	// Re-root each tree at its topmost ancestor, if requested, before the
	// operations attach, so they attach to the ancestors too. Packages don't
	// compose, so there's nothing to climb on package trees.
	if c.ShowAncestors && !isPackage {
		for i := range resourceList.Items {
			resourceList.Items[i] = xrm.WithAncestors(ctx, client, rmapper, resourceList.Items[i])
		}
	}

	// Attach related operations, if requested. Operations target Crossplane
	// resources, not packages, so there's nothing to attach on package trees.
	// An empty list has nothing to attach to either.
	if len(resourceList.Items) > 0 && !isPackage {
		if err := c.enrichOperations(ctx, client, resourceList.Items...); err != nil {
			return errors.Wrap(err, errGetOperations)
		}
	}

	return nil
}

// enrichOperations attaches the operations related to each resource in the
// given trees, per the --show-operations flag.
func (c *Flags) enrichOperations(ctx context.Context, client client.Client, roots ...*resource.Resource) error {
	mode := ops.Mode(c.ShowOperations)
	if mode == ops.ModeNone {
		return nil
	}

	return ops.NewEnricher(client, mode).Enrich(ctx, roots...)
}

func (c *Flags) getResourceTree(ctx context.Context, root *resource.Resource, mapping *meta.RESTMapping, client client.Client, logger logging.Logger) (*resource.Resource, error) {
	var treeClient resource.TreeClient
	var err error
	switch {
	case xpkg.IsPackageType(mapping.GroupVersionKind.GroupKind()):
		logger.Debug("Requested resource is a Package")
		treeClient, err = xpkg.NewClient(client,
			xpkg.WithDependencyOutput(xpkg.DependencyOutput(c.ShowPackageDependencies)),
			xpkg.WithPackageRuntimeConfigs(c.ShowPackageRuntimeConfigs),
			xpkg.WithRevisionOutput(xpkg.RevisionOutput(c.ShowPackageRevisions)))
		if err != nil {
			return nil, errors.Wrap(err, errInitKubeClient)
		}
	default:
		logger.Debug("Requested resource is not a package, assumed to be an XR, XRC or MR")
		treeClient, err = xrm.NewClient(client,
			xrm.WithConnectionSecrets(c.ShowConnectionSecrets),
			xrm.WithConcurrency(c.Concurrency),
		)
		if err != nil {
			return nil, errors.Wrap(err, errInitKubeClient)
		}
	}
	logger.Debug("Built client")

	return treeClient.GetResourceTree(ctx, root)
}

// printResources prints the supplied resources to w. If asList is true all
// resources are printed as a list, otherwise only the first one is printed.
func printResources(w io.Writer, p printer.Printer, resourceList *resource.ResourceList, asList, watch bool) error {
	if asList {
		if err := p.PrintList(w, resourceList); err != nil {
			return errors.Wrap(err, errCliOutput)
		}
		// Warn if watch mode was requested with multiple resources
		if watch {
			if _, err := w.Write([]byte("error: you may only watch a single resource at a time\n")); err != nil {
				return errors.Wrap(err, errCliOutput)
			}
		}
		return nil
	}

	if len(resourceList.Items) == 0 {
		return nil
	}

	if err := p.Print(w, resourceList.Items[0]); err != nil {
		return errors.Wrap(err, errCliOutput)
	}

	return nil
}
