/*
Copyright 2023 The Crossplane Authors.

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
	"fmt"
	"slices"
	"strings"

	"github.com/crossplane/cli/v2/internal/objref"
	"github.com/crossplane/cli/v2/pkg/resource"
	"github.com/crossplane/cli/v2/pkg/symbols"
)

// walkResourceTree traverses the resource tree depth-first, calling visit for
// each resource with its tree-drawn NAME column: the tree lines, followed by
// Kind/name and the namespace, if any.
func walkResourceTree(root *resource.Resource, visit func(r *resource.Resource, name string) error) error {
	type queueItem struct {
		resource *resource.Resource
		depth    int
		isLast   bool
		prefix   string
		// related is true if an ancestor of this resource is not part of
		// the tree, but only related to it, e.g. an operation watching it.
		related bool
	}

	// Initialize LIFO queue with root element to traverse the tree depth-first,
	// enqueuing children in reverse order so that they are dequeued in the
	// right order w.r.t. the way they are defined by the resources.
	queue := []*queueItem{{resource: root}}

	for len(queue) > 0 {
		var item *queueItem

		l := len(queue)
		item, queue = queue[l-1], queue[:l-1] // Pop the last element

		// Build the name of the current node, prepending the required prefix to
		// show the tree structure
		name := strings.Builder{}

		// Resources that are not part of the tree, but only related to it,
		// e.g. an operation watching the parent resource, get an arrow
		// pointing at the resource they relate to instead of a tree line.
		// Their own children are real children, e.g. an Operation created
		// by a WatchOperation, so they get regular tree lines.
		line := symbols.TreeLineDash
		if item.resource.Relation != "" && !item.related {
			line = symbols.TreeLineArrow
		}

		childPrefix := item.prefix // Inherited prefix for all the children of the current node
		switch {
		case item.depth == 0:
			// We don't need a prefix for the root, nor a custom
			// prefix for its children
		case item.isLast:
			name.WriteString(item.prefix + symbols.TreeCorner + line + " ")

			childPrefix += "   "
		default:
			name.WriteString(item.prefix + symbols.TreeBranch + line + " ")

			childPrefix += symbols.TreePipe
		}

		name.WriteString(objref.FromUnstructured(&item.resource.Unstructured).KindName())

		// Append the namespace if it's not empty
		if item.resource.Unstructured.GetNamespace() != "" {
			fmt.Fprintf(&name, " (%s)", item.resource.Unstructured.GetNamespace())
		}

		if err := visit(item.resource, name.String()); err != nil {
			return err
		}

		// Enqueue the children of the current node in reverse order to ensure
		// that they are dequeued from the LIFO queue in the same order w.r.t.
		// the way they are defined by the resources.
		for idx, child := range slices.Backward(item.resource.Children) {
			isLast := idx == len(item.resource.Children)-1
			related := item.related || item.resource.Relation != ""
			queue = append(queue, &queueItem{resource: child, depth: item.depth + 1, isLast: isLast, prefix: childPrefix, related: related})
		}
	}

	return nil
}
