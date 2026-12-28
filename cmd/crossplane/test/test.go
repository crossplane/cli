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

// Package test contains commands for working with Crossplane test suite files.
package test

// Cmd contains test subcommands.
type Cmd struct {
	Lint LintCmd `cmd:"" help:"Statically validate one or more Crossplane test suite files."`
}

// The subcommand types are exported so host CLIs embedding the commands can
// compose them individually, e.g. to wrap one with additional behavior.
