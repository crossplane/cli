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

// Package options has the options of the crossplane test commands.
package options

// Sort is the order of the testsuites in the output of crossplane test lint.
type Sort string

const (
	// SortStatus groups the testsuites by status.
	SortStatus Sort = "status"
	// SortDiscovery lists them in the order they were discovered.
	SortDiscovery Sort = "discovery"
)

// Format is the format of the output.
type Format string

const (
	// FormatText is human-readable text.
	FormatText Format = "text"
	// FormatJSON is JSON.
	FormatJSON Format = "json"
	// FormatYAML is YAML.
	FormatYAML Format = "yaml"
)

// Options are the options of a crossplane test command.
type Options struct {
	Recursive       bool   // walk the subdirectories of directory targets
	Format          Format // empty is text
	ErrorOnWarnings bool   // fail on warnings
	ErrorOnUnknown  bool   // fail on unknown files
	Quiet           bool   // hide unknown files and notices (text output only)
	Sort            Sort   // order of the text and structured output of lint
}
