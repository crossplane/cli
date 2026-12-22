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

package xrd

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/alecthomas/kong"
	"github.com/gobuffalo/flect"
	"github.com/google/go-cmp/cmp"
	"github.com/kubernetes-sigs/kro/pkg/simpleschema"
	"github.com/spf13/afero"
	extv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/yaml"

	"github.com/crossplane/crossplane-runtime/v2/pkg/errors"

	v2 "github.com/crossplane/crossplane/apis/v2/apiextensions/v2"

	"github.com/crossplane/cli/v2/internal/project/projectfile"
	"github.com/crossplane/cli/v2/internal/xrd"
	"github.com/crossplane/cli/v2/internal/xrd/fromgo"

	_ "embed"
)

//go:embed help/generate.md
var generateHelp string

const (
	schemaTypeObject = "object"

	schemaFieldSpec   = "spec"
	schemaFieldStatus = "status"

	// fromGo is the --from value for generating XRDs from Go types.
	fromGo = "go"
)

// GenerateCmd generates an XRD from a Composite Resource, SimpleSchema
// definition, or annotated Go types.
type GenerateCmd struct {
	File        string `arg:""                                                                                 help:"Path to the XR or XRC YAML file or, with --from go, a Go package directory (append /... to recurse)."`
	From        string `default:"xr"                                                                           enum:"xr,simpleschema,go"                                                                                   help:"Input format: xr, simpleschema or go."`
	Path        string `help:"Output path."                                                                    optional:""`
	Replace     bool   `help:"Replaces the existing definition file"                                           optional:""`
	Check       bool   `help:"With --from go, verify the XRDs on disk are up to date instead of writing them." optional:""`
	Plural      string `help:"Custom plural form for the XRD."                                                 optional:""`
	ProjectFile string `default:"${project_file}"                                                              help:"Path to project definition."                                                                          short:"f"`

	projFS  afero.Fs
	apisFS  afero.Fs
	relFile string

	// generateFromGo generates XRDs from the Go package at dir, relative to
	// the project root. It's a field so tests can inject a fake that doesn't
	// need a Go toolchain.
	generateFromGo func(dir string, recursive bool) ([]*v2.CompositeResourceDefinition, []string, error)
}

// Help returns help for the generate command.
func (c *GenerateCmd) Help() string {
	return generateHelp
}

// AfterApply sets up the project filesystem.
// AfterApply implements kong.AfterApply.
func (c *GenerateCmd) AfterApply() error {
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

	c.apisFS = afero.NewBasePathFs(c.projFS, proj.Spec.Paths.APIs)

	c.relFile = c.File
	if filepath.IsAbs(c.File) {
		relPath, err := filepath.Rel(afero.FullBaseFsPath(c.projFS.(*afero.BasePathFs), "."), c.File) //nolint:forcetypeassert // We know the type of projFS from above.
		if err != nil {
			return errors.Wrap(err, "failed to make file path relative to project filesystem")
		}
		if strings.HasPrefix(relPath, "..") || filepath.IsAbs(relPath) {
			return errors.New("file path is outside the project filesystem")
		}
		c.relFile = relPath
	}

	if c.Check && c.From != fromGo {
		return errors.New("--check can only be used with --from go")
	}
	if c.Check && c.Replace {
		return errors.New("--check and --replace are mutually exclusive")
	}

	if c.From == fromGo {
		if strings.HasPrefix(filepath.Clean(c.relFile), "..") {
			return errors.New("file path is outside the project filesystem")
		}
		if c.generateFromGo == nil {
			projRoot := afero.FullBaseFsPath(c.projFS.(*afero.BasePathFs), ".") //nolint:forcetypeassert // We know the type of projFS from above.
			c.generateFromGo = func(dir string, recursive bool) ([]*v2.CompositeResourceDefinition, []string, error) {
				return fromgo.GenerateForDir(filepath.Join(projRoot, dir), recursive)
			}
		}
	}

	return nil
}

// Run executes the generate command.
func (c *GenerateCmd) Run(k *kong.Context) error {
	if c.From == fromGo {
		return c.runFromGo(k)
	}

	yamlData, err := afero.ReadFile(c.projFS, c.relFile)
	if err != nil {
		return errors.Wrapf(err, "failed to read file %s", c.relFile)
	}

	var xrdObj *v2.CompositeResourceDefinition
	switch c.From {
	case "simpleschema":
		xrdObj, err = newXRDFromSimpleSchema(yamlData, c.Plural)
	default:
		xrdObj, err = newXRDFromExample(yamlData, c.Plural)
	}
	if err != nil {
		return errors.Wrap(err, "failed to create CompositeResourceDefinition (XRD)")
	}

	xrdYAML, err := marshalXRD(xrdObj)
	if err != nil {
		return errors.Wrap(err, "failed to marshal XRD to YAML")
	}

	filePath := c.Path
	if filePath == "" {
		filePath = fmt.Sprintf("%s/definition.yaml", xrdObj.Spec.Names.Plural)
	}

	return c.writeOutputs(k, []xrdOutput{{path: filePath, data: xrdYAML}})
}

// xrdOutput is one generated XRD ready to be written or checked.
type xrdOutput struct {
	path string
	data []byte
}

// writeOutputs writes each generated XRD under the APIs directory. It checks
// every target for existence before writing anything, so a --replace error
// never leaves a partial result behind.
func (c *GenerateCmd) writeOutputs(k *kong.Context, outs []xrdOutput) error {
	for _, out := range outs {
		exists, err := afero.Exists(c.apisFS, out.path)
		if err != nil {
			return errors.Wrap(err, "failed to check if file exists")
		}
		if exists && !c.Replace {
			return errors.Errorf("file %q already exists, use --path to specify a different output path or --replace to replace the existing file", out.path)
		}
	}

	for _, out := range outs {
		if err := c.apisFS.MkdirAll(filepath.Dir(out.path), 0o755); err != nil {
			return errors.Wrap(err, "failed to create directories for the specified output path")
		}

		if err := afero.WriteFile(c.apisFS, out.path, out.data, 0o644); err != nil {
			return errors.Wrap(err, "failed to write CompositeResourceDefinition (XRD) to file")
		}

		if _, err := fmt.Fprintf(k.Stdout, "Created CompositeResourceDefinition (XRD) at %s\n", out.path); err != nil {
			return err
		}
	}

	return nil
}

// runFromGo generates one XRD per root kind found in the Go package named by
// the File argument, relative to the project root.
func (c *GenerateCmd) runFromGo(k *kong.Context) error {
	rel := filepath.ToSlash(c.relFile)
	recursive := false
	switch {
	case rel == "...":
		rel, recursive = ".", true
	case strings.HasSuffix(rel, "/..."):
		rel, recursive = strings.TrimSuffix(rel, "/..."), true
	}

	xrds, warnings, err := c.generateFromGo(filepath.FromSlash(rel), recursive)
	if err != nil {
		return errors.Wrap(err, "failed to generate XRDs from Go types")
	}
	for _, warning := range warnings {
		_, _ = fmt.Fprintf(k.Stderr, "Warning: %s\n", warning)
	}

	if len(xrds) != 1 {
		if c.Path != "" {
			return errors.Errorf("--path can only be used when exactly one XRD is generated, got %d", len(xrds))
		}
		if c.Plural != "" {
			return errors.Errorf("--plural can only be used when exactly one XRD is generated, got %d", len(xrds))
		}
	}

	source := filepath.ToSlash(c.relFile)
	outs := make([]xrdOutput, 0, len(xrds))
	for _, xrdObj := range xrds {
		if c.Plural != "" {
			xrdObj.Spec.Names.Plural = strings.ToLower(c.Plural)
			xrdObj.Name = fmt.Sprintf("%s.%s", xrdObj.Spec.Names.Plural, xrdObj.Spec.Group)
		}

		// Record where the XRD came from, so this command's --check mode can
		// find Go-derived XRDs and detect drift and orphans.
		if xrdObj.Annotations == nil {
			xrdObj.Annotations = map[string]string{}
		}
		xrdObj.Annotations[fromgo.AnnotationGeneratedFrom] = source

		data, err := marshalXRD(xrdObj)
		if err != nil {
			return errors.Wrap(err, "failed to marshal XRD to YAML")
		}

		path := c.Path
		if path == "" {
			path = fmt.Sprintf("%s/definition.yaml", xrdObj.Spec.Names.Plural)
		}

		outs = append(outs, xrdOutput{path: path, data: data})
	}

	if c.Check {
		return c.checkFromGo(k, outs, source)
	}

	return c.writeOutputs(k, outs)
}

// checkFromGo compares the generated XRDs with the files on disk without
// writing anything. It reports files that differ or are missing, plus XRDs on
// disk that claim to be generated from the same package but whose kind no
// longer exists there (orphans). It returns an error when anything is out of
// date, for use in CI and pre-commit hooks.
func (c *GenerateCmd) checkFromGo(k *kong.Context, outs []xrdOutput, source string) error {
	stale := 0
	generated := make(map[string]bool, len(outs))
	for _, out := range outs {
		generated[out.path] = true

		exists, err := afero.Exists(c.apisFS, out.path)
		if err != nil {
			return errors.Wrapf(err, "failed to check if %s exists", out.path)
		}
		if !exists {
			_, _ = fmt.Fprintf(k.Stdout, "%s: missing\n", out.path)
			stale++
			continue
		}

		onDisk, err := afero.ReadFile(c.apisFS, out.path)
		if err != nil {
			return errors.Wrapf(err, "failed to read %s", out.path)
		}

		diff, err := xrdDiff(onDisk, out.data)
		if err != nil {
			return errors.Wrapf(err, "failed to compare %s", out.path)
		}
		if diff != "" {
			_, _ = fmt.Fprintf(k.Stdout, "%s is out of date (-on disk, +generated):\n%s\n", out.path, diff)
			stale++
		}
	}

	orphans, err := c.findOrphans(source, generated)
	if err != nil {
		return errors.Wrap(err, "failed to scan for orphaned XRDs")
	}
	for _, orphan := range orphans {
		_, _ = fmt.Fprintf(k.Stdout, "%s: orphaned, generated from %s but no matching kind exists there anymore\n", orphan, source)
	}

	if total := stale + len(orphans); total > 0 {
		return errors.Errorf("%d XRD(s) generated from %s are out of date; run `crossplane xrd generate %s --from go --replace` to regenerate", total, source, c.File)
	}

	_, _ = fmt.Fprintf(k.Stdout, "XRDs generated from %s are up to date\n", source)
	return nil
}

// xrdDiff semantically compares an XRD on disk with a generated one, so
// formatting and key order don't count as drift.
func xrdDiff(onDisk, generated []byte) (string, error) {
	var got, want map[string]any
	if err := yaml.Unmarshal(onDisk, &got); err != nil {
		return "", errors.Wrap(err, "failed to parse XRD on disk")
	}
	if err := yaml.Unmarshal(generated, &want); err != nil {
		return "", errors.Wrap(err, "failed to parse generated XRD")
	}

	return cmp.Diff(got, want), nil
}

// findOrphans returns XRD files under the APIs directory that carry the
// generated-from annotation for source but weren't generated this run.
func (c *GenerateCmd) findOrphans(source string, generated map[string]bool) ([]string, error) {
	if exists, err := afero.DirExists(c.apisFS, "."); err != nil || !exists {
		// No APIs directory yet means no XRDs, so no orphans.
		return nil, err
	}

	var orphans []string
	err := afero.Walk(c.apisFS, ".", func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() {
			return nil
		}
		if ext := filepath.Ext(path); ext != ".yaml" && ext != ".yml" {
			return nil
		}
		path = filepath.ToSlash(path)
		if generated[path] {
			return nil
		}

		data, err := afero.ReadFile(c.apisFS, path)
		if err != nil {
			return err
		}

		var obj struct {
			Kind     string `json:"kind"`
			Metadata struct {
				Annotations map[string]string `json:"annotations"`
			} `json:"metadata"`
		}
		// Files that aren't YAML we understand can't be one of ours; on error
		// obj stays zero and the file is skipped below.
		_ = yaml.Unmarshal(data, &obj)

		if obj.Kind == v2.CompositeResourceDefinitionKind && obj.Metadata.Annotations[fromgo.AnnotationGeneratedFrom] == source {
			orphans = append(orphans, path)
		}

		return nil
	})

	return orphans, err
}

// marshalXRD marshals an XRD to YAML, removing creationTimestamp and status.
func marshalXRD(obj any) ([]byte, error) {
	unst, err := runtime.DefaultUnstructuredConverter.ToUnstructured(obj)
	if err != nil {
		return nil, err
	}

	unstructured.RemoveNestedField(unst, "status")
	unstructured.RemoveNestedField(unst, "metadata", "creationTimestamp")

	return yaml.Marshal(unst)
}

func isCELExpression(value any) bool {
	if str, ok := value.(string); ok {
		return strings.HasPrefix(str, "${") && strings.HasSuffix(str, "}")
	}
	return false
}

// celFieldPath tracks paths to fields containing CEL expressions.
type celFieldPath []string

// findCELFields recursively finds all field paths that contain CEL expressions.
func findCELFields(data map[string]any, currentPath []string) []celFieldPath {
	var paths []celFieldPath

	for key, value := range data {
		fieldPath := make([]string, len(currentPath), len(currentPath)+1)
		copy(fieldPath, currentPath)
		fieldPath = append(fieldPath, key)

		if isCELExpression(value) {
			paths = append(paths, celFieldPath(fieldPath))
		} else if nestedMap, ok := value.(map[string]any); ok {
			paths = append(paths, findCELFields(nestedMap, fieldPath)...)
		}
	}

	return paths
}

// replaceCELWithPlaceholder replaces CEL expressions with "object" placeholder for simpleschema processing.
func replaceCELWithPlaceholder(data map[string]any) map[string]any {
	result := make(map[string]any)

	for key, value := range data {
		if isCELExpression(value) {
			result[key] = schemaTypeObject
		} else if nestedMap, ok := value.(map[string]any); ok {
			result[key] = replaceCELWithPlaceholder(nestedMap)
		} else {
			result[key] = value
		}
	}

	return result
}

// markCELFieldsPreserveUnknown marks fields at the given paths with x-kubernetes-preserve-unknown-fields: true.
func markCELFieldsPreserveUnknown(schema *extv1.JSONSchemaProps, paths []celFieldPath) {
	if schema == nil || len(paths) == 0 {
		return
	}

	preserveTrue := true

	for _, path := range paths {
		current := schema
		for i, key := range path {
			if current.Properties == nil {
				break
			}

			if prop, exists := current.Properties[key]; exists {
				if i == len(path)-1 {
					prop.XPreserveUnknownFields = &preserveTrue
					prop.Type = ""
					prop.Properties = nil
					current.Properties[key] = prop
				} else {
					current = &prop
				}
			}
		}
	}
}

// newXRDFromSimpleSchema creates a new CompositeResourceDefinition v2 from a SimpleSchema definition.
func newXRDFromSimpleSchema(yamlData []byte, customPlural string) (*v2.CompositeResourceDefinition, error) {
	var simpleInput inputXR
	if err := yaml.Unmarshal(yamlData, &simpleInput); err != nil {
		return nil, errors.Wrap(err, "failed to unmarshal YAML")
	}

	gv, err := schema.ParseGroupVersion(simpleInput.APIVersion)
	if err != nil {
		return nil, errors.Wrap(err, "failed to parse API version")
	}

	kind := simpleInput.Kind
	plural := customPlural
	if plural == "" {
		plural = flect.Pluralize(kind)
	}

	specSchema, err := simpleschema.ToOpenAPISpec(simpleInput.Spec, simpleInput.CustomTypes)
	if err != nil {
		return nil, errors.Wrap(err, "failed to convert spec to OpenAPI schema")
	}

	statusSchema := &extv1.JSONSchemaProps{Type: schemaTypeObject, Properties: map[string]extv1.JSONSchemaProps{}}
	if len(simpleInput.Status) > 0 {
		celPaths := findCELFields(simpleInput.Status, nil)
		processedStatus := replaceCELWithPlaceholder(simpleInput.Status)

		statusSchema, err = simpleschema.ToOpenAPISpec(processedStatus, simpleInput.CustomTypes)
		if err != nil {
			return nil, errors.Wrap(err, "failed to convert status to OpenAPI schema")
		}

		markCELFieldsPreserveUnknown(statusSchema, celPaths)
	}

	openAPIV3Schema := &extv1.JSONSchemaProps{
		Description: fmt.Sprintf("%s is the Schema for the %s API.", kind, kind),
		Type:        schemaTypeObject,
		Properties: map[string]extv1.JSONSchemaProps{
			schemaFieldSpec:   *specSchema,
			schemaFieldStatus: *statusSchema,
		},
		Required: []string{schemaFieldSpec},
	}

	schemaBytes, err := json.Marshal(openAPIV3Schema)
	if err != nil {
		return nil, errors.Wrap(err, "failed to marshal OpenAPI schema")
	}

	return &v2.CompositeResourceDefinition{
		APIVersion: v2.CompositeResourceDefinitionGroupVersionKind.GroupVersion().String(),
		Kind:       v2.CompositeResourceDefinitionGroupVersionKind.Kind,
		Name:       strings.ToLower(fmt.Sprintf("%s.%s", plural, gv.Group)),
		Spec: v2.CompositeResourceDefinitionSpec{
			Group: gv.Group,
			Scope: v2.CompositeResourceScopeNamespaced,
			Names: extv1.CustomResourceDefinitionNames{
				Categories: []string{"crossplane"},
				Kind:       flect.Capitalize(kind),
				Plural:     strings.ToLower(plural),
			},
			Versions: []v2.CompositeResourceDefinitionVersion{
				{
					AdditionalPrinterColumns: simpleInput.AdditionalPrinterColumns,
					Name:                     gv.Version,
					Referenceable:            true,
					Served:                   true,
					Schema: &v2.CompositeResourceValidation{
						OpenAPIV3Schema: runtime.RawExtension{Raw: schemaBytes},
					},
				},
			},
		},
	}, nil
}

type inputXR struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata"`

	Spec                     map[string]any                         `json:"spec"`
	Status                   map[string]any                         `json:"status"`
	AdditionalPrinterColumns []extv1.CustomResourceColumnDefinition `json:"additionalPrinterColumns"`
	CustomTypes              map[string]any                         `json:"customTypes"`
}

// newXRDFromExample creates an XRD based on an example XR, ineferring property types
// heuristically based on the property values in the example.
func newXRDFromExample(yamlData []byte, customPlural string) (*v2.CompositeResourceDefinition, error) {
	var topLevelKeys map[string]any
	if err := yaml.Unmarshal(yamlData, &topLevelKeys); err != nil {
		return nil, errors.Wrap(err, "failed to unmarshal YAML to check top-level keys")
	}
	for key := range topLevelKeys {
		allowedKeys := []string{"apiVersion", "kind", "metadata", "spec", "status", "additionalPrinterColumns"}
		if !slices.Contains(allowedKeys, key) {
			return nil, errors.Errorf("invalid manifest: valid top-level keys are: %v", allowedKeys)
		}
	}

	var input inputXR
	if err := yaml.Unmarshal(yamlData, &input); err != nil {
		return nil, errors.Wrap(err, "failed to unmarshal YAML")
	}

	if input.APIVersion == "" {
		return nil, errors.New("invalid manifest: apiVersion is required")
	}
	if strings.Count(input.APIVersion, "/") != 1 {
		return nil, errors.New("invalid manifest: apiVersion must be in the format group/version")
	}
	if input.Kind == "" {
		return nil, errors.New("invalid manifest: kind is required")
	}
	if input.Name == "" {
		return nil, errors.New("invalid manifest: metadata.name is required")
	}
	if input.Spec == nil {
		return nil, errors.New("invalid manifest: spec is required")
	}

	fieldsToRemove := []string{
		"resourceRefs",
		"writeConnectionSecretToRef",
		"publishConnectionDetailsTo",
		"environmentConfigRefs",
		"compositionUpdatePolicy",
		"compositionRevisionRef",
		"compositionRevisionSelector",
		"compositionRef",
		"compositionSelector",
		"claimRef",
	}
	for _, field := range fieldsToRemove {
		delete(input.Spec, field)
	}

	gv, err := schema.ParseGroupVersion(input.APIVersion)
	if err != nil {
		return nil, errors.Wrap(err, "failed to parse API version")
	}

	kind := input.Kind

	plural := customPlural
	if plural == "" {
		plural = flect.Pluralize(kind)
	}

	description := fmt.Sprintf("%s is the Schema for the %s API.", kind, kind)

	specProps, err := xrd.InferProperties(input.Spec)
	if err != nil {
		return nil, errors.Wrap(err, "failed to infer properties for spec")
	}

	statusProps, err := xrd.InferProperties(input.Status)
	if err != nil {
		return nil, errors.Wrap(err, "failed to infer properties for status")
	}

	openAPIV3Schema := &extv1.JSONSchemaProps{
		Description: description,
		Type:        schemaTypeObject,
		Properties: map[string]extv1.JSONSchemaProps{
			schemaFieldSpec: {
				Description: fmt.Sprintf("%sSpec defines the desired state of %s.", kind, kind),
				Type:        schemaTypeObject,
				Properties:  specProps,
			},
			schemaFieldStatus: {
				Description: fmt.Sprintf("%sStatus defines the observed state of %s.", kind, kind),
				Type:        schemaTypeObject,
				Properties:  statusProps,
			},
		},
		Required: []string{schemaFieldSpec},
	}

	schemaBytes, err := json.Marshal(openAPIV3Schema)
	if err != nil {
		return nil, errors.Wrap(err, "failed to marshal OpenAPI v3 schema")
	}

	scope := v2.CompositeResourceScopeCluster
	if input.Namespace != "" {
		scope = v2.CompositeResourceScopeNamespaced
	}

	return &v2.CompositeResourceDefinition{
		APIVersion: v2.CompositeResourceDefinitionGroupVersionKind.GroupVersion().String(),
		Kind:       v2.CompositeResourceDefinitionGroupVersionKind.Kind,
		Name:       strings.ToLower(fmt.Sprintf("%s.%s", plural, gv.Group)),
		Spec: v2.CompositeResourceDefinitionSpec{
			Group: gv.Group,
			Scope: scope,
			Names: extv1.CustomResourceDefinitionNames{
				Categories: []string{"crossplane"},
				Kind:       flect.Capitalize(kind),
				Plural:     strings.ToLower(plural),
			},
			Versions: []v2.CompositeResourceDefinitionVersion{
				{
					Name:          gv.Version,
					Referenceable: true,
					Served:        true,
					Schema: &v2.CompositeResourceValidation{
						OpenAPIV3Schema: runtime.RawExtension{Raw: schemaBytes},
					},
				},
			},
		},
	}, nil
}
