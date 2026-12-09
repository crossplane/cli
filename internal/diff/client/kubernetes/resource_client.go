package kubernetes

import (
	"context"

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	un "k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"

	"github.com/crossplane/crossplane-runtime/v2/pkg/errors"
	"github.com/crossplane/crossplane-runtime/v2/pkg/logging"

	"github.com/crossplane/cli/v2/internal/diff/client/core"
	"github.com/crossplane/cli/v2/internal/objref"
)

// ResourceClient handles basic CRUD operations for Kubernetes resources.
type ResourceClient interface {
	// GetResource retrieves a resource by its GVK, namespace, and name
	GetResource(ctx context.Context, gvk schema.GroupVersionKind, namespace, name string) (*un.Unstructured, error)

	// ListResources lists resources matching the given GVK and namespace
	ListResources(ctx context.Context, gvk schema.GroupVersionKind, namespace string) ([]*un.Unstructured, error)

	// GetResourcesByLabel returns resources matching labels in the given namespace
	GetResourcesByLabel(ctx context.Context, gvk schema.GroupVersionKind, namespace string, sel metav1.LabelSelector) ([]*un.Unstructured, error)

	// GetGVKsForGroupKind retrieves all GroupVersionKinds for a given group and kind
	GetGVKsForGroupKind(ctx context.Context, group, kind string) ([]schema.GroupVersionKind, error)

	// IsNamespacedResource determines if a given GVK represents a namespaced resource
	IsNamespacedResource(ctx context.Context, gvk schema.GroupVersionKind) (bool, error)
}

// DefaultResourceClient implements the ResourceClient interface.
type DefaultResourceClient struct {
	dynamicClient dynamic.Interface
	mapper        meta.RESTMapper
	converter     TypeConverter
	logger        logging.Logger
}

// NewResourceClient creates a new DefaultResourceClient instance.
func NewResourceClient(clients *core.Clients, converter TypeConverter, logger logging.Logger) ResourceClient {
	return &DefaultResourceClient{
		dynamicClient: clients.Dynamic,
		mapper:        clients.Mapper,
		converter:     converter,
		logger:        logger,
	}
}

// GetResource retrieves a resource from the cluster based on its GVK, namespace, and name.
func (c *DefaultResourceClient) GetResource(ctx context.Context, gvk schema.GroupVersionKind, namespace, name string) (*un.Unstructured, error) {
	resourceID := objref.RefOf(gvk.GroupVersion().String(), gvk.Kind, namespace, name).APIVersionKindName()
	c.logger.Debug("Getting resource from cluster", "resource", resourceID)

	// Convert GVK to GVR
	gvr, err := c.converter.GVKToGVR(ctx, gvk)
	if err != nil {
		c.logger.Debug("Failed to convert GVK to GVR", "gvk", gvk.String(), "error", err)
		return nil, errors.Wrapf(err, "cannot get resource %s/%s of kind %s", namespace, name, gvk.Kind)
	}

	// Get the resource
	res, err := c.dynamicClient.Resource(gvr).Namespace(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		c.logger.Debug("Failed to get resource", "resource", resourceID, "error", err)
		return nil, errors.Wrapf(err, "cannot get resource %s/%s of kind %s", namespace, name, gvk.Kind)
	}

	c.logger.Debug("Retrieved resource",
		"resource", resourceID,
		"uid", res.GetUID(),
		"resourceVersion", res.GetResourceVersion())

	return res, nil
}

// GetResourcesByLabel returns resources matching labels in the given namespace.
func (c *DefaultResourceClient) GetResourcesByLabel(ctx context.Context, gvk schema.GroupVersionKind, namespace string, sel metav1.LabelSelector) ([]*un.Unstructured, error) {
	c.logger.Debug("Getting resources by label",
		"namespace", namespace,
		"gvk", gvk.String(),
		"selector", sel.MatchLabels)

	// Convert GVK to GVR
	gvr, err := c.converter.GVKToGVR(ctx, gvk)
	if err != nil {
		c.logger.Debug("Failed to convert GVK to GVR", "gvk", gvk.String(), "error", err)
		return nil, errors.Wrapf(err, "cannot list resources for '%s' matching labels", gvk.String())
	}

	// Create list options with label selector
	opts := metav1.ListOptions{}
	if len(sel.MatchLabels) > 0 {
		opts.LabelSelector = metav1.FormatLabelSelector(&sel)
	}

	// Perform the list operation
	list, err := c.dynamicClient.Resource(gvr).Namespace(namespace).List(ctx, opts)
	if err != nil {
		c.logger.Debug("Failed to list resources", "gvk", gvk.String(), "namespace", namespace, "labelSelector", opts.LabelSelector, "error", err)
		return nil, errors.Wrapf(err, "cannot list resources for '%s/%s' matching '%s'", namespace, gvk.String(), opts.LabelSelector)
	}

	// Convert the list items to a slice of pointers
	resources := make([]*un.Unstructured, 0, len(list.Items))
	for i := range list.Items {
		resources = append(resources, &list.Items[i])
	}

	c.logger.Debug("Resources found by label", "count", len(resources), "gvk", gvk.String())

	return resources, nil
}

// ListResources lists resources matching the given GVK and namespace.
func (c *DefaultResourceClient) ListResources(ctx context.Context, gvk schema.GroupVersionKind, namespace string) ([]*un.Unstructured, error) {
	c.logger.Debug("Listing resources", "gvk", gvk.String(), "namespace", namespace)

	// Convert GVK to GVR
	gvr, err := c.converter.GVKToGVR(ctx, gvk)
	if err != nil {
		c.logger.Debug("Failed to convert GVK to GVR", "gvk", gvk.String(), "error", err)
		return nil, errors.Wrapf(err, "cannot list resources for '%s'", gvk.String())
	}

	// Perform the list operation
	list, err := c.dynamicClient.Resource(gvr).Namespace(namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		c.logger.Debug("Failed to list resources", "gvk", gvk.String(), "namespace", namespace, "error", err)
		return nil, errors.Wrapf(err, "cannot list resources for '%s'", gvk.String())
	}

	// Convert from items to slice of pointers
	resources := make([]*un.Unstructured, 0, len(list.Items))
	for i := range list.Items {
		resources = append(resources, &list.Items[i])
	}

	c.logger.Debug("Listed resources", "gvk", gvk.String(), "namespace", namespace, "count", len(resources))

	return resources, nil
}

// GetGVKsForGroupKind returns all available GroupVersionKinds for a given group and kind.
// It uses the run's cached RESTMapper, so a kind the server starts serving mid-run is not seen.
func (c *DefaultResourceClient) GetGVKsForGroupKind(_ context.Context, group, kind string) ([]schema.GroupVersionKind, error) {
	mappings, err := c.mapper.RESTMappings(schema.GroupKind{Group: group, Kind: kind})
	if err != nil {
		return nil, errors.Wrapf(err, "cannot find versions of %s in group %q", kind, group)
	}

	gvks := make([]schema.GroupVersionKind, 0, len(mappings))
	for _, m := range mappings {
		gvks = append(gvks, m.GroupVersionKind)
	}

	return gvks, nil
}

// IsNamespacedResource determines if a given GVK represents a namespaced resource.
func (c *DefaultResourceClient) IsNamespacedResource(_ context.Context, gvk schema.GroupVersionKind) (bool, error) {
	mapping, err := c.mapper.RESTMapping(gvk.GroupKind(), gvk.Version)
	if err != nil {
		return false, errors.Wrapf(err, "cannot find resource scope for %s", gvk.String())
	}

	return mapping.Scope.Name() == meta.RESTScopeNameNamespace, nil
}
