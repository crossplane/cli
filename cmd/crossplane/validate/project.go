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

package validate

import (
	"context"
	"os"
	"path/filepath"
	"strings"

	regv1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/spf13/afero"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/util/yaml"

	"github.com/crossplane/crossplane-runtime/v2/pkg/errors"
	runtimexpkg "github.com/crossplane/crossplane-runtime/v2/pkg/xpkg"

	"github.com/crossplane/cli/v2/apis/dev/v1alpha1"
	"github.com/crossplane/cli/v2/internal/project/projectfile"
	clixpkg "github.com/crossplane/cli/v2/internal/xpkg"
	"github.com/crossplane/cli/v2/pkg/load"
	"github.com/crossplane/cli/v2/pkg/project"
)

// loadProjectExtensions loads additional schema sources from the project or
// package metadata file: the dependencies added with `crossplane dependency
// add`. It returns nothing when no project file is configured or detected,
// so validate keeps working outside projects exactly as before.
func (c *Cmd) loadProjectExtensions(ctx context.Context) ([]*unstructured.Unstructured, error) {
	path, err := c.resolveProjectFile()
	if err != nil || path == "" {
		return nil, err
	}

	projFS := afero.NewBasePathFs(afero.NewOsFs(), filepath.Dir(path))
	fileName := filepath.Base(path)

	isProject, err := projectfile.IsProjectFile(projFS, fileName)
	if err != nil {
		return nil, errors.Wrapf(err, "cannot detect file type of %q", path)
	}

	if !isProject {
		// A crossplane.yaml holding Configuration package metadata: load it
		// as a regular extension. PrepExtensions resolves the dependencies
		// it declares, transitively.
		loader, err := load.NewLoader(path)
		if err != nil {
			return nil, errors.Wrapf(err, "cannot load package metadata from %q", path)
		}
		exts, err := loader.Load()
		return exts, errors.Wrapf(err, "cannot load package metadata from %q", path)
	}

	proj, err := projectfile.Parse(projFS, fileName)
	if err != nil {
		return nil, errors.Wrapf(err, "cannot parse project file %q", path)
	}

	return c.projectExtensions(ctx, proj, projFS)
}

// resolveProjectFile returns the project or package metadata file whose
// dependencies validate should honor. An explicit --project-file wins;
// otherwise it probes for crossplane-project.yaml and then crossplane.yaml
// in the working directory, and returns "" when neither exists.
func (c *Cmd) resolveProjectFile() (string, error) {
	if c.ProjectFile != "" {
		return filepath.Abs(c.ProjectFile)
	}

	for _, name := range []string{clixpkg.ProjectFile, runtimexpkg.MetaFile} {
		abs, err := filepath.Abs(name)
		if err != nil {
			return "", errors.Wrapf(err, "cannot determine path for %q", name)
		}
		if _, err := os.Stat(abs); err == nil {
			return abs, nil
		}
	}

	return "", nil
}

// projectExtensions converts the project's dependencies to validation schema
// sources. Xpkg dependencies become package extension objects so their
// schemas are fetched and cached by the validate cache like any other
// package reference; crd and crossplane dependencies contribute their CRD
// manifests directly.
func (c *Cmd) projectExtensions(ctx context.Context, proj *v1alpha1.Project, projFS afero.Fs) ([]*unstructured.Unstructured, error) {
	exts := make([]*unstructured.Unstructured, 0, len(proj.Spec.Dependencies))
	needSchemas := false

	for _, dep := range proj.Spec.Dependencies {
		if dep.Xpkg != nil {
			exts = append(exts, xpkgExtension(*dep.Xpkg))
			continue
		}
		needSchemas = true
	}

	if !needSchemas {
		return exts, nil
	}

	set, err := project.DependencySchemas(ctx, proj, project.DependencySchemasOptions{
		GitUsername:        c.GitUsername,
		GitToken:           c.GitToken,
		GitProxy:           c.GitProxy,
		GitInsecureHostKey: c.GitInsecureHostKey,
		ProjFS:             projFS,
	})
	if err != nil {
		return nil, errors.Wrap(err, "cannot fetch project dependency schemas")
	}

	for _, crdFS := range set.CRDs {
		loaded, err := loadExtensionsFromFS(crdFS)
		if err != nil {
			return nil, err
		}
		exts = append(exts, loaded...)
	}

	// set.OpenAPIs (k8s dependencies) are not used: built-in Kubernetes
	// resources are validated against the compiled-in scheme instead of
	// CRD schemas.
	return exts, nil
}

// xpkgExtension converts an xpkg dependency from the project file to the
// package extension object PrepExtensions understands.
func xpkgExtension(dep v1alpha1.XpkgDependency) *unstructured.Unstructured {
	kind := dep.Kind
	if kind == "" {
		// Older or hand-written project files may omit the package kind.
		// Treat the package as a Configuration: its metadata is fetched
		// anyway to resolve transitive dependencies, which works for any
		// package kind that declares dependsOn.
		kind = "Configuration"
	}

	image := dep.Package
	if dep.Version != "" {
		if _, err := regv1.NewHash(dep.Version); err == nil {
			image += "@" + dep.Version
		} else {
			// An exact tag or a semver constraint; the validate cache
			// resolves constraints to the latest matching tag.
			image += ":" + dep.Version
		}
	}

	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "pkg.crossplane.io/v1",
		"kind":       kind,
		"spec": map[string]any{
			"package": image,
		},
	}}
}

// loadExtensionsFromFS parses every YAML/JSON manifest in the filesystem
// into unstructured extensions.
func loadExtensionsFromFS(fsys afero.Fs) ([]*unstructured.Unstructured, error) {
	exts := make([]*unstructured.Unstructured, 0)

	err := afero.Walk(fsys, "", func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() {
			return nil
		}
		switch strings.ToLower(filepath.Ext(path)) {
		case ".yaml", ".yml", ".json":
		default:
			return nil
		}

		f, err := fsys.Open(path)
		if err != nil {
			return errors.Wrapf(err, "cannot open dependency schema %q", path)
		}
		defer f.Close() //nolint:errcheck // Only open for reading.

		stream, err := load.YamlStream(f)
		if err != nil {
			return errors.Wrapf(err, "cannot parse YAML stream from %q", path)
		}

		for _, doc := range stream {
			u := &unstructured.Unstructured{}
			if err := yaml.Unmarshal(doc, u); err != nil {
				return errors.Wrapf(err, "cannot parse resource from %q", path)
			}
			if len(u.Object) == 0 {
				continue
			}
			exts = append(exts, u)
		}

		return nil
	})

	return exts, err
}
