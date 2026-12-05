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

package dependency

import (
	"cmp"
	"context"
	"path/filepath"

	"github.com/spf13/afero"

	"github.com/crossplane/crossplane-runtime/v2/pkg/errors"
	"github.com/crossplane/crossplane-runtime/v2/pkg/logging"

	"github.com/crossplane/cli/v2/apis/dev/v1alpha1"
	"github.com/crossplane/cli/v2/cmd/crossplane/common"
	"github.com/crossplane/cli/v2/internal/config"
	"github.com/crossplane/cli/v2/internal/dependency"
	"github.com/crossplane/cli/v2/internal/project/projectfile"
	"github.com/crossplane/cli/v2/internal/schemas/generator"
	"github.com/crossplane/cli/v2/internal/terminal"
	clixpkg "github.com/crossplane/cli/v2/internal/xpkg"

	_ "embed"
)

//go:embed help/add.md
var addHelp string

// AddCmd adds a dependency to the current project.
type AddCmd struct {
	common.GitFlags

	CacheDir string `env:"CROSSPLANE_XPKG_CACHE" help:"Directory for cached xpkg package contents."                                                                               name:"cache-dir"`
	Package  string `arg:""                      help:"Package to add (xpkg OCI reference, k8s:<version>, crossplane:<version>, git repository URL, HTTP(S) URL, or local path)."`

	ProjectFile     string   `help:"Path to the project file or package metadata file (crossplane.yaml). Autodetected if not set."                                           optional:""             predictor:"yaml_file" short:"f" type:"path"`
	SchemasDir      string   `help:"Directory for generated schemas, relative to the project file. Overrides the project's schemas path (default: schemas)."                 name:"schemas-dir"`
	SchemaLanguages []string `help:"Comma-separated schema languages to generate (go, json, kcl, python, rust). Overrides the project's schemas.languages; defaults to all." name:"schema-languages"`

	// Flags for specific dependency types.
	APIOnly bool   `help:"Mark an xpkg dependency as API-only (not a runtime dependency)." name:"api-only"`
	GitRef  string `help:"Git ref for CRD dependencies (branch, tag, or commit SHA)."      name:"git-ref"`
	GitPath string `help:"Path to CRDs in the git repository."                             name:"git-path"`
}

// Help returns help for the add command.
func (c *AddCmd) Help() string {
	return addHelp
}

// Run executes the add command.
func (c *AddCmd) Run(logger logging.Logger, sp terminal.SpinnerPrinter, cfg *config.Config) error {
	ctx := context.Background()

	// Resolved here too: local dependency paths are made relative to the project directory.
	projFile, err := projectfile.Resolve(c.ProjectFile)
	if err != nil {
		return err
	}
	proj, store, projFS, err := loadProject(projFile, Overrides{
		SchemasDir:      c.SchemasDir,
		SchemaLanguages: c.SchemaLanguages,
	})
	if err != nil {
		return err
	}

	client, err := clixpkg.NewClient(clixpkg.WithCacheDir(afero.NewOsFs(), cmp.Or(c.CacheDir, dependency.DefaultCacheDir())), clixpkg.WithImageConfigs(proj.Spec.ImageConfigs))
	if err != nil {
		return errors.Wrap(err, "cannot create xpkg client")
	}

	gitOpts := c.ManagerOptions()
	opts := make([]dependency.ManagerOption, 0, 3+len(gitOpts))
	opts = append(opts,
		dependency.WithStore(store),
		dependency.WithSchemaGenerators(generator.Filter(
			generator.AllLanguages(
				generator.WithGoModelAccessors(cfg.Features.GenerateGoModelAccessors),
				generator.WithGoRuntimeObjects(cfg.Features.GenerateGoRuntimeObjects),
				generator.WithGoRequiredObjectFields(cfg.Features.GenerateGoRequiredObjectFields),
			),
			proj.Spec.Schemas.GetLanguages(),
		)),
		dependency.WithXpkgClient(client),
	)
	opts = append(opts, gitOpts...)

	m := dependency.NewManager(proj, projFS, opts...)

	dep, err := c.buildDependency(filepath.Dir(projFile))
	if err != nil {
		return err
	}

	desc := dependency.GetSourceDescription(dep)
	logger.Debug("Adding dependency", "dependency", desc)
	return sp.WrapWithSuccessSpinner("Adding "+desc, func() error {
		return m.AddDependency(ctx, &dep)
	})
}

// buildDependency parses the package argument and applies the --api-only flag.
func (c *AddCmd) buildDependency(projDir string) (v1alpha1.Dependency, error) {
	dep, err := dependency.ParseSource(c.Package, c.GitRef, c.GitPath, projDir)
	if err != nil {
		return v1alpha1.Dependency{}, err
	}
	if c.APIOnly {
		if dep.Xpkg == nil {
			return v1alpha1.Dependency{}, errors.New("--api-only is only valid for xpkg dependencies")
		}
		dep.Xpkg.APIOnly = true
	}
	return dep, nil
}
