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

// Package options has the options of the crossplane test commands: what a user
// can ask for with a flag, as a value that the packages of the commands share, so
// that they do not depend on the commands.
package options

import "github.com/crossplane/cli/v2/pkg/validate/output"

// Options are the options of a crossplane test command.
type Options struct {
	// Recursive searches the subdirectories of the directories that are targets.
	Recursive bool

	// Format is the encoding of the output, the one of crossplane resource
	// validate. The empty format is text.
	Format output.Format

	// ErrorOnWarnings makes a warning fail the command. It does not by default.
	ErrorOnWarnings bool

	// ErrorOnUnknown makes an unknown document fail the command. It does not by default.
	ErrorOnUnknown bool
}
