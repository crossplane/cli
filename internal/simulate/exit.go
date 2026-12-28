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

package simulate

import "github.com/crossplane/cli/v2/internal/exitcode"

// Exit statuses of the simulate commands.
const (
	// ExitCodeSchemaValidation means only schema validation failed.
	ExitCodeSchemaValidation = exitcode.ExitCodeInvalid
	// ExitCodeChanges is the status a simulate command exits with when the
	// simulation succeeded and found changes.
	ExitCodeChanges = exitcode.ExitCodeFound
	// ExitCodeFailing is the bit a simulate command's exit status carries
	// when the simulation succeeded and a resource was failing (Synced=False)
	// before apply. It composes with ExitCodeChanges: a run that finds
	// changes and a failing resource exits 7.
	ExitCodeFailing = 4
)
