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

package discovery

// FindingStatus is what a Finding says about a path.
type FindingStatus int

// Statuses of findings.
const (
	// FindingLoaded is a testsuite file, with its content in Data.
	FindingLoaded FindingStatus = iota
	// FindingUnknown is a valid YAML file that is not a testsuite, or a directory
	// with no YAML file.
	FindingUnknown
	// FindingWarning is a path that cannot be used, or looks like a testsuite
	// with a mistake in its apiVersion or kind. The messages say why.
	FindingWarning
)

// A Finding is what Discover found at a path.
type Finding struct {
	Path     string
	Status   FindingStatus
	Data     []byte   // the content of a loaded file
	Messages []string // why the path is a warning or unknown
}

// newFinding creates the Finding of a path.
func newFinding(path string, status FindingStatus, messages ...string) Finding {
	return Finding{Path: path, Status: status, Messages: messages}
}

// DiscoverResult is what Discover found, in the order it found it.
type DiscoverResult struct {
	Findings []Finding
}

// add records a finding.
func (r *DiscoverResult) add(f Finding) {
	r.Findings = append(r.Findings, f)
}
