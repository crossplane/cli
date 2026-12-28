/*
Copyright 2024 The Crossplane Authors.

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

// Package load provides functionality to load Kubernetes manifests from various sources
package load

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/yaml"

	"github.com/crossplane/crossplane-runtime/v2/pkg/errors"

	v1 "github.com/crossplane/crossplane/apis/v2/apiextensions/v1"

	"github.com/crossplane/cli/v2/internal/filesystem"
	"github.com/crossplane/cli/v2/pkg/load/sourced"
)

// Loader interface defines the contract for different input sources.
type Loader interface {
	Load() ([]*unstructured.Unstructured, error)
}

// NewLoader returns a Loader based on the input source.
func NewLoader(input string) (Loader, error) {
	sources := strings.Split(input, ",")

	if len(sources) == 1 {
		return newLoader(sources[0])
	}

	loaders := make([]Loader, 0, len(sources))

	for _, source := range sources {
		loader, err := newLoader(source)
		if err != nil {
			return nil, errors.Wrap(err, fmt.Sprintf("cannot create loader for %q", source))
		}

		loaders = append(loaders, loader)
	}

	return &MultiLoader{loaders: loaders}, nil
}

func newLoader(input string) (Loader, error) {
	return newSourceLoader(input, false)
}

// newSourceLoader returns the Loader for one input. With skipPipelineInputs,
// the loader doesn't return Composition pipeline step inputs as manifests of
// their own.
func newSourceLoader(input string, skipPipelineInputs bool) (Loader, error) {
	l, err := newDocumentLoader(input, nil)
	if err != nil {
		return nil, err
	}

	switch {
	case l.source == StdinSource:
		return &StdinLoader{skipPipelineInputs: skipPipelineInputs}, nil
	case l.dir:
		return &FolderLoader{path: input, skipPipelineInputs: skipPipelineInputs}, nil
	default:
		return &FileLoader{path: input, skipPipelineInputs: skipPipelineInputs}, nil
	}
}

// MultiLoader implements the Loader interface for reading from multiple other loaders.
type MultiLoader struct {
	loaders []Loader
}

// Load reads and merges the content from the loaders.
func (m *MultiLoader) Load() ([]*unstructured.Unstructured, error) {
	var manifests []*unstructured.Unstructured

	for i, loader := range m.loaders {
		output, err := loader.Load()
		if err != nil {
			return nil, errors.Wrap(err, fmt.Sprintf("cannot load source at position %d", i))
		}

		manifests = append(manifests, output...)
	}

	return manifests, nil
}

// StdinLoader implements the Loader interface for reading from stdin.
type StdinLoader struct {
	skipPipelineInputs bool
}

// Load reads the contents from stdin.
func (s *StdinLoader) Load() ([]*unstructured.Unstructured, error) {
	return loadUnstructured(&documentLoader{source: StdinSource, stdin: os.Stdin}, s.skipPipelineInputs)
}

// FileLoader implements the Loader interface for reading from a file and converting input to unstructured objects.
type FileLoader struct {
	path               string
	skipPipelineInputs bool
}

// Load reads the contents from a file.
func (f *FileLoader) Load() ([]*unstructured.Unstructured, error) {
	return loadUnstructured(&documentLoader{source: f.path}, f.skipPipelineInputs)
}

// FolderLoader implements the Loader interface for reading from a folder.
type FolderLoader struct {
	path               string
	skipPipelineInputs bool
}

// Load reads the contents from all files in a folder.
func (f *FolderLoader) Load() ([]*unstructured.Unstructured, error) {
	return loadUnstructured(&documentLoader{source: f.path, dir: true}, f.skipPipelineInputs)
}

func loadUnstructured(l *documentLoader, skipPipelineInputs bool) ([]*unstructured.Unstructured, error) {
	docs, err := l.load()
	if err != nil {
		return nil, err
	}

	return streamToUnstructured(raws(docs), skipPipelineInputs)
}

func isYamlFile(info os.FileInfo) bool {
	return !info.IsDir() && filesystem.IsYAML(info.Name())
}

// YamlStream loads a yaml stream from a reader into a 2d byte slice.
func YamlStream(r io.Reader) ([][]byte, error) {
	docs, err := SplitDocuments("", r)
	if err != nil {
		return nil, err
	}

	return raws(docs), nil
}

func raws(docs []Document) [][]byte {
	stream := make([][]byte, 0, len(docs))
	for _, d := range docs {
		stream = append(stream, d.Raw)
	}

	return stream
}

// streamToUnstructured parses stream. Unless skipPipelineInputs is set, it also
// returns each Composition pipeline step input as a manifest of its own, so
// validate can check the inputs against their schemas.
func streamToUnstructured(stream [][]byte, skipPipelineInputs bool) ([]*unstructured.Unstructured, error) {
	manifests := make([]*unstructured.Unstructured, 0, len(stream))

	for _, y := range stream {
		u := &unstructured.Unstructured{}
		if err := yaml.Unmarshal(y, u); err != nil {
			return nil, errors.Wrap(err, "cannot parse YAML manifest")
		}

		// skip empty documents (empty files, or documents containing only comment)
		if len(u.Object) == 0 {
			continue
		}

		// extract pipeline input resources
		if !skipPipelineInputs && u.GetObjectKind().GroupVersionKind() == v1.CompositionGroupVersionKind {
			// Convert the unstructured resource to a Composition
			var comp v1.Composition

			err := runtime.DefaultUnstructuredConverter.FromUnstructured(u.Object, &comp)
			if err != nil {
				return nil, errors.Wrap(err, "failed to convert unstructured to Composition")
			}
			// Iterate over each step in the pipeline
			for _, step := range comp.Spec.Pipeline {
				// Create a new resource based on the input (we can use it for validation)
				if step.Input != nil && step.Input.Raw != nil {
					var inputMap map[string]any

					err := json.Unmarshal(step.Input.Raw, &inputMap)
					if err != nil {
						return nil, errors.Wrap(err, "failed to unmarshal raw input")
					}

					newInputResource := &unstructured.Unstructured{
						Object: inputMap,
					}
					// Add the input as new manifest to the manifests slice that we can validate
					manifests = append(manifests, newInputResource)
				}
			}
		}

		manifests = append(manifests, u)
	}

	return manifests, nil
}

// DecodeDocument turns a document into manifests the way the other loaders do:
// each manifest keeps the file of the document, and unless skipPipelineInputs is
// set, each Composition pipeline step input is also returned as a manifest of its
// own, with the file of its Composition. It does not fail on a document that the
// loaders cannot decode, that is not a manifest, or that could not be read (see
// ReportUnreadable): it returns no manifests, and a Skipped that says why.
func DecodeDocument(d Document, skipPipelineInputs bool) ([]sourced.Resource, *Skipped) {
	if d.Err != nil {
		return nil, &Skipped{Document: d, Reason: SkipUnreadable, Err: d.Err}
	}

	manifests, err := streamToUnstructured([][]byte{d.Raw}, skipPipelineInputs)
	if err != nil {
		return nil, newSkipped(d, err)
	}

	// The decoder skips a document with no content.
	if len(manifests) == 0 {
		return nil, &Skipped{Document: d, Reason: SkipEmpty}
	}

	resources := make([]sourced.Resource, 0, len(manifests))
	for _, m := range manifests {
		resources = append(resources, sourced.Resource{Unstructured: m, Source: d.Source})
	}

	return resources, nil
}

// DecodeDocuments is DecodeDocument for each of the documents. It returns all the
// manifests, and all the skipped documents, each in the order of the documents.
// The order between the two is not kept: a caller that needs it can call
// DecodeDocument for each of the documents.
func DecodeDocuments(docs []Document, skipPipelineInputs bool) ([]sourced.Resource, []Skipped) {
	var (
		resources []sourced.Resource
		skipped   []Skipped
	)

	for _, d := range docs {
		manifests, s := DecodeDocument(d, skipPipelineInputs)
		resources = append(resources, manifests...)

		if s != nil {
			skipped = append(skipped, *s)
		}
	}

	return resources, skipped
}

// CompositeLoader acts as a composition of multiple loaders
// to handle loading resources from various sources at once.
type CompositeLoader struct {
	loaders []Loader
}

// NewCompositeLoader creates a new composite loader based on the specified sources.
// Sources can be files, directories, or "-" for stdin.
// If sources is empty, stdin is used by default.
func NewCompositeLoader(sources []string) (Loader, error) {
	return newCompositeLoader(sources, NewLoader)
}

// ExactCompositeLoaderOption configures NewExactCompositeLoader.
type ExactCompositeLoaderOption func(*exactCompositeLoaderOptions)

type exactCompositeLoaderOptions struct {
	skipPipelineInputs bool
}

// WithoutPipelineInputs stops the loader from returning each Composition
// pipeline step input as a manifest of its own. By default it returns them.
func WithoutPipelineInputs() ExactCompositeLoaderOption {
	return func(o *exactCompositeLoaderOptions) { o.skipPipelineInputs = true }
}

// NewExactCompositeLoader is NewCompositeLoader, except each source is exactly
// one path or "-": commas are part of the path, not separators.
func NewExactCompositeLoader(sources []string, opts ...ExactCompositeLoaderOption) (Loader, error) {
	o := &exactCompositeLoaderOptions{}
	for _, fn := range opts {
		fn(o)
	}
	return newCompositeLoader(sources, func(source string) (Loader, error) {
		return newSourceLoader(source, o.skipPipelineInputs)
	})
}

func newCompositeLoader(sources []string, newSource func(string) (Loader, error)) (Loader, error) {
	if len(sources) == 0 {
		// In unit tests, this will cause an error when Load() is called
		// which is the expected behavior for NoSources test case
		return &CompositeLoader{loaders: []Loader{}}, nil
	}

	// Create loaders for each source
	loaders := make([]Loader, 0, len(sources))

	// Check for duplicate stdin markers to avoid reading stdin multiple times
	stdinUsed := false

	for _, source := range sources {
		if source == "-" {
			if stdinUsed {
				// Skip duplicate stdin markers - only use stdin once
				continue
			}
			stdinUsed = true
		}

		loader, err := newSource(source)
		if err != nil {
			return nil, errors.Wrapf(err, "cannot create loader for %q", source)
		}
		loaders = append(loaders, loader)
	}

	return &CompositeLoader{loaders: loaders}, nil
}

// Load implements the Loader interface by loading from all contained loaders
// and combining the results.
func (c *CompositeLoader) Load() ([]*unstructured.Unstructured, error) {
	if len(c.loaders) == 0 {
		return nil, errors.New("no loaders configured")
	}

	// Combine results from all loaders
	var allResources []*unstructured.Unstructured

	for _, loader := range c.loaders {
		resources, err := loader.Load()
		if err != nil {
			return nil, errors.Wrap(err, "cannot load resources from loader")
		}
		allResources = append(allResources, resources...)
	}

	// Check if we found any resources
	if len(allResources) == 0 {
		return nil, errors.New("no resources found from any source")
	}

	return allResources, nil
}
