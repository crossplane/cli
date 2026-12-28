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

// Package printer contains the definition of the Printer interface and the
// implementation of all the available printers implementing it.
package printer

import (
	"io"
	"strings"

	"github.com/pkg/errors"

	xpv2 "github.com/crossplane/crossplane/apis/v2/core/v2"
	opsv1alpha1 "github.com/crossplane/crossplane/apis/v2/ops/v1alpha1"

	"github.com/crossplane/cli/v2/pkg/resource"
)

const (
	errFmtUnknownPrinterType  = "unknown printer output type: %s, must be one of: default, wide, json, dot, yaml, custom-columns=<spec>"
	errFmtCustomColumnsNoSpec = "invalid custom columns output type: %s, must be in the custom-columns=HEADER:JSONPATH[,HEADER:JSONPATH...] format"
)

// Type represents the type of printer.
type Type string

// Implemented PrinterTypes.
const (
	TypeDefault Type = "default"
	TypeWide    Type = "wide"
	TypeJSON    Type = "json"
	TypeDot     Type = "dot"
	TypeYAML    Type = "yaml"

	// TypeCustomColumns is only the prefix of the output type: it must be
	// followed by '=' and a comma-separated list of HEADER:JSONPATH columns,
	// as kubectl's custom-columns output.
	TypeCustomColumns Type = "custom-columns"
)

// Printer implements the interface which is used by all printers in this package.
type Printer interface {
	Print(w io.Writer, r *resource.Resource) error
	PrintList(w io.Writer, r *resource.ResourceList) error
}

// New creates a new printer based on the specified type.
func New(typeStr string) (Printer, error) {
	var p Printer

	if strings.HasPrefix(typeStr, string(TypeCustomColumns)) {
		spec, found := strings.CutPrefix(typeStr, string(TypeCustomColumns)+"=")
		if !found {
			return nil, errors.Errorf(errFmtCustomColumnsNoSpec, typeStr)
		}

		return NewCustomColumnsPrinter(spec)
	}

	switch Type(typeStr) {
	case TypeCustomColumns:
		// Unreachable, the custom-columns prefix is handled above; here only
		// to make the switch exhaustive.
		return nil, errors.Errorf(errFmtCustomColumnsNoSpec, typeStr)
	case TypeDefault:
		p = &DefaultPrinter{}
	case TypeWide:
		p = &DefaultPrinter{
			wide: true,
		}
	case TypeJSON:
		p = &JSONPrinter{}
	case TypeDot:
		p = &DotPrinter{}
	case TypeYAML:
		p = &YAMLPrinter{}
	default:
		return nil, errors.Errorf(errFmtUnknownPrinterType, typeStr)
	}

	return p, nil
}

// readyConditionType returns the condition type shown in the READY column
// for the given resource. Operations don't have a Ready condition; the
// condition representing their lifecycle is shown instead.
func readyConditionType(r *resource.Resource) xpv2.ConditionType {
	switch r.Unstructured.GroupVersionKind().GroupKind() {
	case opsv1alpha1.OperationGroupVersionKind.GroupKind():
		return opsv1alpha1.TypeSucceeded
	case opsv1alpha1.WatchOperationGroupVersionKind.GroupKind():
		return opsv1alpha1.TypeWatching
	case opsv1alpha1.CronOperationGroupVersionKind.GroupKind():
		return opsv1alpha1.TypeScheduling
	}

	return xpv2.TypeReady
}
