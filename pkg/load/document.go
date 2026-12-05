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

package load

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/crossplane/crossplane-runtime/v2/pkg/errors"
)

// StdinSource is the Source of a Document read from stdin.
const StdinSource = "-"

// A Document is one YAML document read from a source.
type Document struct {
	// Source is the file the document was read from, or StdinSource.
	Source string

	// StartLine is the 1-based line in Source where Raw starts.
	StartLine int

	// Raw is the document's bytes, comments included. Line endings are
	// normalised to a single "\n", so lines in Raw map 1:1 to lines in Source
	// starting at StartLine.
	Raw []byte
}

// A DocumentLoader loads YAML documents without decoding them, keeping where
// each came from.
type DocumentLoader interface {
	Load() ([]Document, error)
}

// A DocumentLoaderOption configures a DocumentLoader.
type DocumentLoaderOption func(*documentLoaderOptions)

type documentLoaderOptions struct {
	stdin   io.Reader
	shallow bool
}

// WithStdin sets the reader the source "-" reads from. The default is
// os.Stdin.
func WithStdin(r io.Reader) DocumentLoaderOption {
	return func(o *documentLoaderOptions) { o.stdin = r }
}

// WithoutRecursion makes the loader read only the files directly in a
// directory, not the files in its subdirectories, which it reads by default. It
// is for a command that checks the files of a directory that also holds other
// files in subdirectories, such as the fixtures of tests.
func WithoutRecursion() DocumentLoaderOption {
	return func(o *documentLoaderOptions) { o.shallow = true }
}

// NewDocumentLoader returns a DocumentLoader for input. It accepts the same
// sources as NewLoader: a comma-separated list of files, directories (searched
// recursively for .yaml and .yml files, unless WithoutRecursion is given) and
// "-" for stdin. Documents are split as Load splits them, but are not decoded,
// so empty documents and documents that are not Kubernetes objects are returned too.
func NewDocumentLoader(input string, opts ...DocumentLoaderOption) (DocumentLoader, error) {
	return NewExactDocumentLoader(strings.Split(input, ","), opts...)
}

// NewExactDocumentLoader is NewDocumentLoader, except each source is exactly
// one path or "-": commas are part of the path, not separators. A repeated "-"
// is read once.
func NewExactDocumentLoader(sources []string, opts ...DocumentLoaderOption) (DocumentLoader, error) {
	o := &documentLoaderOptions{stdin: os.Stdin}
	for _, fn := range opts {
		fn(o)
	}
	if o.stdin == nil {
		o.stdin = os.Stdin
	}

	loaders := make([]*documentLoader, 0, len(sources))
	stdinUsed := false
	for _, source := range sources {
		if source == StdinSource {
			if stdinUsed {
				continue
			}
			stdinUsed = true
		}
		l, err := newDocumentLoader(source, o.stdin)
		if err != nil {
			if len(sources) == 1 {
				return nil, err
			}
			return nil, errors.Wrapf(err, "cannot create loader for %q", source)
		}
		l.shallow = o.shallow
		loaders = append(loaders, l)
	}
	return multiDocumentLoader(loaders), nil
}

type documentLoader struct {
	source  string
	dir     bool
	stdin   io.Reader
	shallow bool
}

func newDocumentLoader(source string, stdin io.Reader) (*documentLoader, error) {
	if source == StdinSource {
		return &documentLoader{source: source, stdin: stdin}, nil
	}
	fi, err := os.Stat(source)
	if err != nil {
		return nil, errors.Wrap(err, "cannot access input source")
	}
	return &documentLoader{source: source, dir: fi.IsDir()}, nil
}

type multiDocumentLoader []*documentLoader

// Load returns the documents of every source, in order.
func (m multiDocumentLoader) Load() ([]Document, error) {
	var docs []Document
	for _, l := range m {
		d, err := l.load()
		if err != nil {
			return nil, err
		}
		docs = append(docs, d...)
	}
	return docs, nil
}

func (l *documentLoader) load() ([]Document, error) {
	switch {
	case l.source == StdinSource:
		docs, err := SplitDocuments(StdinSource, l.stdin)
		return docs, errors.Wrap(err, "cannot load YAML stream from stdin")
	case l.dir:
		var docs []Document
		err := filepath.Walk(l.source, func(path string, info os.FileInfo, err error) error {
			// Skip subdirectories even if Walk could not read their contents.
			if info != nil && info.IsDir() && l.shallow && path != l.source {
				return filepath.SkipDir
			}
			if err != nil {
				return err
			}
			if !isYamlFile(info) {
				return nil
			}
			d, err := readDocuments(path)
			if err != nil {
				return err
			}
			docs = append(docs, d...)
			return nil
		})
		return docs, errors.Wrap(err, "cannot read folder")
	default:
		docs, err := readDocuments(l.source)
		return docs, errors.Wrap(err, "cannot read file")
	}
}

func readDocuments(path string) ([]Document, error) {
	f, err := os.Open(filepath.Clean(path))
	if err != nil {
		return nil, errors.Wrap(err, "cannot open file")
	}
	defer f.Close() //nolint:errcheck // Only open for reading.

	return SplitDocuments(path, f)
}

// SplitDocuments splits a YAML stream into documents as k8s.io/apimachinery's
// YAMLReader does, and records the line each one starts on. Lines are
// normalised as YAMLReader normalises them: each ends in a single newline.
// No document is empty. Source names the stream in each Document and in
// errors; it may be empty.
func SplitDocuments(source string, r io.Reader) ([]Document, error) {
	br := bufio.NewReader(r)
	var (
		docs   []Document
		buf    bytes.Buffer
		start  int
		lineNo int
	)
	emit := func() {
		docs = append(docs, Document{Source: source, StartLine: start, Raw: bytes.Clone(buf.Bytes())})
		buf.Reset()
	}

	for {
		line, err := readLine(br)
		if err != nil && !errors.Is(err, io.EOF) {
			return nil, errors.Wrap(err, "cannot parse YAML stream")
		}
		lineNo++

		// The separator rules mirror k8s.io/apimachinery's YAMLReader.
		if rest, ok := bytes.CutPrefix(line, []byte("---")); ok {
			trimmed := strings.TrimSpace(string(rest))
			if trimmed != "" && trimmed[0] != '#' {
				return nil, errors.Errorf("cannot parse YAML stream: invalid document separator %q on %s: \"---\" may be followed only by whitespace or a comment", strings.TrimSpace(string(line)), location(source, lineNo))
			}
			if buf.Len() != 0 {
				emit()
				continue
			}
		}
		if errors.Is(err, io.EOF) {
			if buf.Len() != 0 {
				emit()
			}
			return docs, nil
		}
		if buf.Len() == 0 {
			start = lineNo
		}
		buf.Write(line)
	}
}

func location(source string, line int) string {
	switch source {
	case "":
		return fmt.Sprintf("line %d", line)
	case StdinSource:
		return fmt.Sprintf("line %d of stdin", line)
	default:
		return fmt.Sprintf("line %d of %s", line, source)
	}
}

// readLine reads one line, of any length, and returns it with a single
// trailing newline, as YAMLReader's LineReader does.
func readLine(r *bufio.Reader) ([]byte, error) {
	var buf bytes.Buffer
	for {
		line, isPrefix, err := r.ReadLine()
		buf.Write(line)
		if err != nil || !isPrefix {
			buf.WriteByte('\n')
			return buf.Bytes(), err
		}
	}
}
