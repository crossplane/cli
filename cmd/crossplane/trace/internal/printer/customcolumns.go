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
	"fmt"
	"io"
	"regexp"
	"strings"
	"text/tabwriter"

	"k8s.io/client-go/util/jsonpath"

	"github.com/crossplane/crossplane-runtime/v2/pkg/errors"

	"github.com/crossplane/cli/v2/pkg/resource"
)

const (
	errEmptyCustomColumns   = "custom columns spec is empty, must be a comma-separated list of HEADER:JSONPATH columns"
	errFmtInvalidColumn     = "invalid custom column %q, must be in the HEADER:JSONPATH format"
	errFmtInvalidColumnPath = "invalid JSONPath expression %q for column %q"

	// columnValueNone is printed when a column's JSONPath matches nothing on
	// a resource, as kubectl's custom-columns printer does.
	columnValueNone = "<none>"
)

// CustomColumnsPrinter prints the resource tree with user-defined columns, in
// the style of kubectl's custom-columns output: each column is a
// HEADER:JSONPATH pair evaluated against every resource in the tree. The NAME
// column drawing the tree always comes first.
type CustomColumnsPrinter struct {
	columns []customColumn
}

var _ Printer = &CustomColumnsPrinter{}

type customColumn struct {
	header string
	path   *jsonpath.JSONPath
}

// NewCustomColumnsPrinter returns a printer rendering the resource tree with
// the columns defined by spec, a comma-separated list of HEADER:JSONPATH
// pairs, e.g. "AGE:.metadata.creationTimestamp". JSONPath expressions accept
// the same relaxed syntax as kubectl's custom-columns output.
func NewCustomColumnsPrinter(spec string) (*CustomColumnsPrinter, error) {
	if spec == "" {
		return nil, errors.New(errEmptyCustomColumns)
	}

	parts := strings.Split(spec, ",")
	columns := make([]customColumn, 0, len(parts))

	for _, part := range parts {
		header, expr, found := strings.Cut(part, ":")
		if !found || header == "" || expr == "" {
			return nil, errors.Errorf(errFmtInvalidColumn, part)
		}

		relaxed, err := relaxedJSONPathExpression(expr)
		if err != nil {
			return nil, errors.Wrapf(err, errFmtInvalidColumnPath, expr, header)
		}

		path := jsonpath.New(header).AllowMissingKeys(true)
		if err := path.Parse(relaxed); err != nil {
			return nil, errors.Wrapf(err, errFmtInvalidColumnPath, expr, header)
		}

		columns = append(columns, customColumn{header: header, path: path})
	}

	return &CustomColumnsPrinter{columns: columns}, nil
}

// Print implements the Printer interface by printing the resource tree with
// the user-defined columns.
func (p *CustomColumnsPrinter) Print(w io.Writer, root *resource.Resource) error {
	tw := getNewTabWriter(w)

	if err := p.printHeaders(tw); err != nil {
		return err
	}

	if err := p.printResourceTree(tw, root); err != nil {
		return err
	}

	return errors.Wrap(tw.Flush(), errFlushTabWriter)
}

// PrintList implements the Printer interface by printing the resource tree of
// a list of resources with the user-defined columns.
func (p *CustomColumnsPrinter) PrintList(w io.Writer, roots *resource.ResourceList) error {
	if roots == nil || len(roots.Items) == 0 {
		return errors.New("cannot print resource tree: resource list is empty")
	}

	tw := getNewTabWriter(w)

	if err := p.printHeaders(tw); err != nil {
		return err
	}

	for _, r := range roots.Items {
		if err := p.printResourceTree(tw, r); err != nil {
			return err
		}
	}

	return errors.Wrap(tw.Flush(), errFlushTabWriter)
}

func (p *CustomColumnsPrinter) printHeaders(tw *tabwriter.Writer) error {
	cols := make([]string, 0, len(p.columns)+1)
	cols = append(cols, "NAME")

	for _, c := range p.columns {
		cols = append(cols, c.header)
	}

	_, err := fmt.Fprintln(tw, strings.Join(cols, "\t"))

	return errors.Wrap(err, errWriteHeader)
}

func (p *CustomColumnsPrinter) printResourceTree(tw *tabwriter.Writer, root *resource.Resource) error {
	return walkResourceTree(root, func(r *resource.Resource, name string) error {
		cols := make([]string, 0, len(p.columns)+1)
		cols = append(cols, name)

		for _, c := range p.columns {
			cols = append(cols, c.value(r.Unstructured.Object))
		}

		_, err := fmt.Fprintln(tw, strings.Join(cols, "\t"))

		return errors.Wrap(err, errWriteRow)
	})
}

// value evaluates the column's JSONPath against the given object. Multiple
// matches are comma-separated and no match prints <none>, as kubectl's
// custom-columns printer does. An evaluation error is printed in the cell
// instead of failing the whole tree, so one odd resource doesn't hide the
// others.
func (c customColumn) value(obj map[string]any) string {
	results, err := c.path.FindResults(obj)
	if err != nil {
		return fmt.Sprintf("<error: %v>", err)
	}

	values := []string{}
	for _, result := range results {
		for _, v := range result {
			values = append(values, fmt.Sprintf("%v", v.Interface()))
		}
	}

	if len(values) == 0 {
		return columnValueNone
	}

	return strings.Join(values, ",")
}

// jsonRegexp matches the relaxed JSONPath expressions accepted by
// relaxedJSONPathExpression.
var jsonRegexp = regexp.MustCompile(`^\{\.?([^{}]+)\}$|^\.?([^{}]+)$`)

// relaxedJSONPathExpression attempts to be flexible with JSONPath
// expressions, accepting the same formats as kubectl's custom-columns
// output, from which this is ported:
//   - metadata.name (no leading '.' or curly braces '{...}')
//   - {metadata.name} (no leading '.')
//   - .metadata.name (no curly braces '{...}')
//   - {.metadata.name} (complete expression)
//
// And transforms them all into a valid jsonpath expression:
// {.metadata.name}.
func relaxedJSONPathExpression(pathExpression string) (string, error) {
	if len(pathExpression) == 0 {
		return pathExpression, nil
	}

	submatches := jsonRegexp.FindStringSubmatch(pathExpression)
	if submatches == nil {
		return "", errors.New("unexpected path string, expected a 'name1.name2' or '.name1.name2' or '{name1.name2}' or '{.name1.name2}'")
	}

	fieldSpec := submatches[1]
	if fieldSpec == "" {
		fieldSpec = submatches[2]
	}

	return fmt.Sprintf("{.%s}", fieldSpec), nil
}
