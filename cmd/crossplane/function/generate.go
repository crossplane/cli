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

package function

import (
	"context"
	"embed"
	"fmt"
	"io"
	"io/fs"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"text/template"

	"github.com/google/go-containerregistry/pkg/name"
	"github.com/spf13/afero"
	"golang.org/x/mod/modfile"
	"golang.org/x/mod/module"
	"k8s.io/apimachinery/pkg/util/validation"

	"github.com/crossplane/crossplane-runtime/v2/pkg/errors"
	"github.com/crossplane/crossplane-runtime/v2/pkg/xpkg"

	apiextv1 "github.com/crossplane/crossplane/apis/v2/apiextensions/v1"

	v1alpha1 "github.com/crossplane/cli/v2/apis/dev/v1alpha1"
	"github.com/crossplane/cli/v2/internal/config"
	"github.com/crossplane/cli/v2/internal/filesystem"
	"github.com/crossplane/cli/v2/internal/kcl"
	"github.com/crossplane/cli/v2/internal/project"
	"github.com/crossplane/cli/v2/internal/project/projectfile"
	"github.com/crossplane/cli/v2/internal/schemas/manager"
	"github.com/crossplane/cli/v2/internal/schemas/runner"
	"github.com/crossplane/cli/v2/internal/terminal"
)

//go:embed help/generate.md
var generateHelp string

var (
	//go:embed testdata/kcl/*
	kclTemplates embed.FS
	//go:embed all:testdata/python
	pythonTemplates embed.FS
	// The rust template contains a .gitignore, which embed skips without all.
	//go:embed all:testdata/rust
	rustTemplates embed.FS
	//go:embed testdata/go-templating/*
	goTemplatingTemplates embed.FS
	//go:embed testdata/go
	goTemplate embed.FS
)

type generateCmd struct {
	Name         string `arg:""                    help:"Name of the function to generate. Must be a valid DNS-1035 label."`
	PipelinePath string `arg:""                    help:"Path to a Composition YAML file to add a pipeline step to."        optional:""`
	Language     string `default:"go-templating"   enum:"go,go-templating,kcl,python,rust"                                  help:"Language to use for the function." short:"l"`
	ProjectFile  string `default:"${project_file}" help:"Path to project definition file."                                  short:"f"`

	projFS            afero.Fs
	functionsFS       afero.Fs
	schemasFS         afero.Fs
	proj              *v1alpha1.Project
	fsPath            string
	projectRepository string
	projectSource     string
}

func (c *generateCmd) Help() string {
	return generateHelp
}

// AfterApply sets up the project filesystem.
func (c *generateCmd) AfterApply() error {
	if errs := validation.IsDNS1035Label(c.Name); len(errs) > 0 {
		return errors.Errorf("invalid function name %q: %s", c.Name, strings.Join(errs, "; "))
	}

	projFilePath, err := filepath.Abs(c.ProjectFile)
	if err != nil {
		return err
	}
	projDirPath := filepath.Dir(projFilePath)
	c.projFS = afero.NewBasePathFs(afero.NewOsFs(), projDirPath)

	proj, err := projectfile.Parse(c.projFS, filepath.Base(c.ProjectFile))
	if err != nil {
		return err
	}
	c.proj = proj

	if err := validateLanguageAgainstSchemas(c.Language, proj.Spec.Schemas.GetLanguages()); err != nil {
		return err
	}

	c.functionsFS = afero.NewBasePathFs(c.projFS, proj.Spec.Paths.Functions)
	c.schemasFS = afero.NewBasePathFs(c.projFS, proj.Spec.Paths.Schemas)
	c.fsPath = path.Join(proj.Spec.Paths.Functions, c.Name)
	c.projectRepository = proj.Spec.Repository
	c.projectSource = proj.Spec.Source
	return nil
}

// validateLanguageAgainstSchemas refuses to generate a function in a language
// whose schemas the project doesn't generate. Such a function would have no
// models to import, which is surprising, so we fail up front rather than
// scaffolding a function that can't compile. An empty schemaLangs means the
// project generates all languages (matching generator.Filter), so any function
// language is fine.
func validateLanguageAgainstSchemas(functionLang string, schemaLangs []string) error {
	if len(schemaLangs) == 0 {
		return nil
	}
	required := functionSchemaLanguage(functionLang)
	if !slices.Contains(schemaLangs, required) {
		return errors.Errorf("cannot generate a %q function: the project only generates %v schemas; add %q to spec.schemas.languages or choose a different language", functionLang, schemaLangs, required)
	}
	return nil
}

// functionSchemaLanguage returns the schema language a generated function in
// the given function language consumes. Most function languages map to a
// like-named schema language; go-templating consumes the JSON schema.
func functionSchemaLanguage(functionLang string) string {
	if functionLang == "go-templating" {
		return v1alpha1.SchemaLanguageJSON
	}
	return functionLang
}

// Run generates a function scaffold.
func (c *generateCmd) Run(sp terminal.SpinnerPrinter, cfg *config.Config) error {
	if err := c.validatePaths(); err != nil {
		return err
	}

	ctx := context.Background()
	apisFS := afero.NewBasePathFs(c.projFS, c.proj.Spec.Paths.APIs)
	if c.proj.Spec.Paths.APIs == "/" {
		apisFS = c.projFS
	}
	schemaMgr := manager.New(
		c.schemasFS,
		project.SchemaGenerators(c.proj, cfg),
		runner.NewRealSchemaRunner(runner.WithImageConfig(c.proj.Spec.ImageConfigs)),
	)

	if err := sp.WrapWithSuccessSpinner("Generating schemas", func() error {
		_, err := schemaMgr.Generate(ctx, manager.NewFSSource(c.proj.Spec.Paths.APIs, apisFS))
		return err
	}); err != nil {
		return errors.Wrap(err, "failed to generate schemas")
	}

	type generatorFunc func(afero.Fs) error
	generators := map[string]generatorFunc{
		"go":            c.generateGoFiles,
		"go-templating": c.generateGoTemplatingFiles,
		"kcl":           c.generateKCLFiles,
		"python":        c.generatePythonFiles,
		"rust":          c.generateRustFiles,
	}

	generator, ok := generators[c.Language]
	if !ok {
		return errors.Errorf("unsupported language %q", c.Language)
	}

	memFS := afero.NewMemMapFs()
	if err := sp.WrapWithSuccessSpinner(fmt.Sprintf("Generating %s function", c.Language), func() error {
		return generator(memFS)
	}); err != nil {
		return errors.Wrap(err, "cannot generate function files")
	}

	if err := sp.WrapWithSuccessSpinner("Writing function files", func() error {
		if err := copyFiles(memFS, c.functionsFS, c.Name); err != nil {
			return errors.Wrap(err, "cannot write function files")
		}

		if needsModelsSymlink(c.Language) {
			symlinkPath := filepath.Join(c.proj.Spec.Paths.Functions, c.Name, "model")
			schemasPath := filepath.Join(c.proj.Spec.Paths.Schemas, c.Language)

			projFS, ok := c.projFS.(*afero.BasePathFs)
			if !ok {
				return errors.Errorf("unexpected filesystem type %T for project", c.projFS)
			}

			if err := filesystem.CreateSymlink(projFS, symlinkPath, projFS, schemasPath); err != nil {
				return errors.Wrapf(err, "cannot create models symlink")
			}
		}
		return nil
	}); err != nil {
		return err
	}

	if c.PipelinePath != "" {
		if err := sp.WrapWithSuccessSpinner("Adding pipeline step to composition", func() error {
			step := apiextv1.PipelineStep{Step: c.Name}
			if cfg.Features.EnablePipelineOCIReferences {
				// Reference the function by path. The project build
				// rewrites the path to the function's OCI reference.
				step.Function = project.EmbeddedFunctionPath(c.proj, c.Name)
			} else {
				repo, err := name.NewRepository(c.projectRepository + "_" + c.Name)
				if err != nil {
					return errors.Wrapf(err, "cannot build function reference from repository %q", c.projectRepository)
				}
				step.FunctionRef = &apiextv1.FunctionReference{Name: xpkg.ToDNSLabel(repo.RepositoryStr())}
			}
			return addStepToComposition(c.projFS, c.PipelinePath, step)
		}); err != nil {
			return errors.Wrap(err, "cannot add pipeline step to composition")
		}
	}

	return nil
}

func (c *generateCmd) validatePaths() error {
	if c.PipelinePath != "" {
		exists, err := afero.Exists(c.projFS, c.PipelinePath)
		if err != nil {
			return errors.Wrapf(err, "cannot check pipeline path %q", c.PipelinePath)
		}
		if !exists {
			return errors.Errorf("pipeline path %q does not exist", c.PipelinePath)
		}
	}

	exists, err := afero.DirExists(c.functionsFS, c.Name)
	if err != nil {
		return errors.Wrapf(err, "cannot check function directory %q", c.Name)
	}
	if exists {
		empty, err := afero.IsEmpty(c.functionsFS, c.Name)
		if err != nil {
			return errors.Wrapf(err, "cannot check function directory %q", c.Name)
		}
		if !empty {
			return errors.Errorf("function directory %q already exists and is not empty", c.Name)
		}
	}

	return nil
}

func needsModelsSymlink(language string) bool {
	return language == "kcl"
}

type kclTemplateData struct {
	ModName string
	Imports []kclImportStatement
}

type kclImportStatement struct {
	ImportPath string
	Alias      string
}

func (c *generateCmd) generateKCLFiles(fs afero.Fs) error {
	tmpls := template.Must(template.ParseFS(kclTemplates, "testdata/kcl/*"))

	foundFolders, _ := filesystem.FindNestedFoldersWithPattern(c.schemasFS, "kcl", "*.k")

	imports := kcl.FormatKclImportPaths(foundFolders)
	importStatements := make([]kclImportStatement, 0, len(imports))
	for alias, path := range imports {
		importStatements = append(importStatements, kclImportStatement{
			ImportPath: path,
			Alias:      alias,
		})
	}
	// Sort for deterministic output; imports is a map.
	slices.SortFunc(importStatements, func(a, b kclImportStatement) int {
		return strings.Compare(a.ImportPath, b.ImportPath)
	})

	tmplData := kclTemplateData{
		ModName: c.Name,
		Imports: importStatements,
	}

	return renderTemplates(fs, tmpls, tmplData)
}

// schemasInfo reports whether the project has generated models for a language
// and the path at which a function of this project depends on them, relative
// to the function's directory. A schemas directory that exists but is empty
// counts as no models.
func (c *generateCmd) schemasInfo(lang string) (bool, string, error) {
	hasSchemas, err := afero.DirExists(c.schemasFS, lang)
	if err != nil {
		return false, "", errors.Wrapf(err, "cannot inspect %s schemas directory", lang)
	}
	if hasSchemas {
		entries, err := afero.ReadDir(c.schemasFS, lang)
		if err != nil {
			return false, "", errors.Wrapf(err, "cannot read %s schemas directory", lang)
		}
		hasSchemas = len(entries) > 0
	}

	fnDir := filepath.Join("/", c.proj.Spec.Paths.Functions, c.Name)
	relRoot, err := filepath.Rel(fnDir, "/")
	if err != nil {
		return false, "", errors.Wrap(err, "cannot determine path to schemas directory")
	}

	return hasSchemas, filepath.ToSlash(filepath.Join(relRoot, c.proj.Spec.Paths.Schemas, lang)), nil
}

// renderTemplateTree renders the templates in root into targetFS, and the
// templates in root's sub directory into that directory of targetFS.
// template.ParseFS does not walk subdirectories, so a scaffold laid out on two
// levels is rendered in two passes.
func renderTemplateTree(targetFS afero.Fs, templates fs.FS, root, sub string, data any) error {
	tmpls := template.Must(template.ParseFS(templates, path.Join(root, "*.*")))
	if err := renderTemplates(targetFS, tmpls, data); err != nil {
		return err
	}

	if err := targetFS.Mkdir(sub, 0o755); err != nil {
		return errors.Wrapf(err, "cannot create %s directory", sub)
	}
	tmpls = template.Must(template.ParseFS(templates, path.Join(root, sub, "*.*")))
	return renderTemplates(afero.NewBasePathFs(targetFS, sub), tmpls, data)
}

type pythonTemplateData struct {
	HasSchemas  bool
	SchemasPath string
}

func (c *generateCmd) generatePythonFiles(targetFS afero.Fs) error {
	hasSchemas, schemasPath, err := c.schemasInfo("python")
	if err != nil {
		return err
	}

	data := pythonTemplateData{
		HasSchemas:  hasSchemas,
		SchemasPath: schemasPath,
	}
	return renderTemplateTree(targetFS, pythonTemplates, "testdata/python", "function", data)
}

type rustTemplateData struct {
	Name        string
	HasSchemas  bool
	SchemasPath string
}

func (c *generateCmd) generateRustFiles(targetFS afero.Fs) error {
	hasSchemas, schemasPath, err := c.schemasInfo("rust")
	if err != nil {
		return err
	}

	data := rustTemplateData{
		Name:        c.Name,
		HasSchemas:  hasSchemas,
		SchemasPath: schemasPath,
	}
	return renderTemplateTree(targetFS, rustTemplates, "testdata/rust", "src", data)
}

func (c *generateCmd) generateGoFiles(destFS afero.Fs) error {
	const (
		schemasModule  = "dev.crossplane.io/models"
		schemasVersion = "v0.0.0"
	)

	source := strings.TrimPrefix(c.projectSource, "https://")
	goModPath := path.Join(source, "functions", c.Name)
	if source == "" || module.CheckPath(goModPath) != nil {
		goModPath = c.projectRepository + "/" + c.Name
	}
	if module.CheckPath(goModPath) != nil {
		goModPath = "project.example.com/functions/" + c.Name
	}

	// Compute relative path from the function dir to schemas/go/.
	fnDir := filepath.Join("/", c.proj.Spec.Paths.Functions, c.Name)
	relRoot, err := filepath.Rel(fnDir, "/")
	if err != nil {
		return errors.Wrap(err, "cannot determine path to models directory")
	}

	schemasGoPath := filepath.Join(relRoot, c.proj.Spec.Paths.Schemas, "go")
	hasSchemas, err := afero.DirExists(c.schemasFS, "go")
	if err != nil {
		return errors.Wrap(err, "cannot inspect go schemas directory")
	}

	// Parse the template's module file, update its module path, and add the
	// schemas to the requirements if necessary.
	mf, err := goTemplate.Open("testdata/go/go.mod.tmpl")
	if err != nil {
		return errors.Wrap(err, "cannot open go.mod from template")
	}
	defer func() { _ = mf.Close() }()

	bs, err := io.ReadAll(mf)
	if err != nil {
		return errors.Wrap(err, "cannot read go.mod from template")
	}

	modFile, err := modfile.Parse("go.mod", bs, nil)
	if err != nil {
		return errors.Wrap(err, "cannot parse go.mod from template")
	}

	if err := modFile.AddModuleStmt(goModPath); err != nil {
		return errors.Wrap(err, "cannot update module path")
	}

	if hasSchemas {
		if err := modFile.AddRequire(schemasModule, schemasVersion); err != nil {
			return errors.Wrap(err, "cannot add models import to go.mod")
		}
		if err := modFile.AddReplace(schemasModule, schemasVersion, schemasGoPath, ""); err != nil {
			return errors.Wrap(err, "cannot add models replace to go.mod")
		}
	}

	// Write the go.mod into the destination FS.
	modBytes, err := modFile.Format()
	if err != nil {
		return errors.Wrap(err, "cannot format go.mod")
	}
	if err := afero.WriteFile(destFS, "go.mod", modBytes, 0o0644); err != nil {
		return errors.Wrap(err, "cannot write go.mod")
	}

	// Now, copy the rest of the files over.
	return fs.WalkDir(goTemplate, "testdata/go", func(path string, de fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if de.IsDir() {
			// The go template is flat - the only directory we get is the base
			// directory.
			return nil
		}

		fname := filepath.Base(path)

		if fname == "go.mod.tmpl" {
			// We already updated and wrote go.mod.
			return nil
		}
		if fname == "models.go" {
			// This file is a placeholder for renovate.
			return nil
		}

		bs, err := goTemplate.ReadFile(path)
		if err != nil {
			return errors.Wrapf(err, "cannot read file %s from template", path)
		}

		return afero.WriteFile(destFS, fname, bs, 0o644)
	})
}

type goTemplatingTemplateData struct {
	ModelIndexPath string
}

func (c *generateCmd) generateGoTemplatingFiles(fs afero.Fs) error {
	var modelPath string
	indexExists, err := afero.Exists(c.schemasFS, "json/index.schema.json")
	if err != nil {
		return errors.Wrap(err, "cannot inspect json schema index")
	}
	if indexExists {
		modelPath, err = filepath.Rel(c.fsPath, "schemas/json/index.schema.json")
		if err != nil {
			return errors.Wrap(err, "cannot determine model path")
		}
	}

	tmpls := template.Must(template.ParseFS(goTemplatingTemplates, "testdata/go-templating/*"))
	tmplData := goTemplatingTemplateData{
		ModelIndexPath: modelPath,
	}

	return renderTemplates(fs, tmpls, tmplData)
}

func renderTemplates(targetFS afero.Fs, tmpls *template.Template, data any) error {
	for _, tmpl := range tmpls.Templates() {
		fname := tmpl.Name()
		// Strip .tmpl suffix from output filename.
		outName := strings.TrimSuffix(fname, ".tmpl")

		file, err := targetFS.Create(filepath.Clean(outName))
		if err != nil {
			return errors.Wrapf(err, "cannot create file %s", outName)
		}
		if err := tmpl.Execute(file, data); err != nil {
			return errors.Wrapf(err, "cannot render template %s", fname)
		}
		if err := file.Close(); err != nil {
			return errors.Wrapf(err, "cannot close file %s", outName)
		}
	}
	return nil
}

func copyFiles(src, dst afero.Fs, dstDir string) error {
	return afero.Walk(src, ".", func(p string, info fs.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() {
			return dst.MkdirAll(path.Join(dstDir, p), 0o755)
		}
		data, err := afero.ReadFile(src, p)
		if err != nil {
			return err
		}
		return afero.WriteFile(dst, path.Join(dstDir, p), data, 0o644)
	})
}
