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

// Package discovery finds the testsuite files among the paths a user gives.
package discovery

import (
	"io/fs"
	"path/filepath"
	"strings"

	"github.com/spf13/afero"

	"github.com/crossplane/crossplane-runtime/v2/pkg/errors"

	"github.com/crossplane/cli/v2/internal/filesystem"
	"github.com/crossplane/cli/v2/internal/test/options"
)

// Discover returns a Finding for each YAML file of the targets, and for each
// directory that has none. Directories are walked into their subdirectories with
// opts.Recursive. Names that start with a dot are skipped, unless they are
// targets.
func Discover(fsys afero.Fs, targets []string, opts options.Options) (*DiscoverResult, error) {
	r := &DiscoverResult{}

	for _, path := range targets {
		info, err := fsys.Stat(path)
		if err != nil {
			return nil, errors.Wrapf(err, "cannot stat %q", path)
		}

		if !info.IsDir() {
			r.add(load(fsys, path))
			continue
		}

		discoverDir(fsys, r, path, opts.Recursive)
	}

	return r, nil
}

// discoverDir adds the findings of a directory to r.
func discoverDir(fsys afero.Fs, r *DiscoverResult, dir string, recursive bool) {
	entries, err := afero.ReadDir(fsys, dir)
	if err != nil {
		r.add(newFinding(dir, FindingWarning, errors.Wrap(err, "cannot read directory").Error()))

		return
	}

	entries = withoutHidden(entries)

	var yamls, subdirs []fs.FileInfo

	for _, e := range entries {
		switch {
		case e.IsDir():
			subdirs = append(subdirs, e)
		case filesystem.IsYAML(e.Name()):
			yamls = append(yamls, e)
		}
	}

	// A directory that only holds walked subdirectories is a container.
	if len(yamls) == 0 && (!recursive || len(subdirs) == 0) {
		r.add(newFinding(dir, FindingUnknown, "directory contains no YAML files"))
	}

	// ReadDir sorts by name.
	for _, e := range entries {
		path := filepath.Join(dir, e.Name())

		switch {
		case e.IsDir():
			if recursive {
				discoverDir(fsys, r, path, recursive)
			}
		case filesystem.IsYAML(e.Name()):
			r.add(load(fsys, path))
		}
	}
}

// withoutHidden returns the entries whose name does not start with a dot.
func withoutHidden(entries []fs.FileInfo) []fs.FileInfo {
	visible := make([]fs.FileInfo, 0, len(entries))

	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), ".") {
			visible = append(visible, e)
		}
	}

	return visible
}
