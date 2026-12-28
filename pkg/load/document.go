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
	"io/fs"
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

	// StartLine is the 1-based line in Source where Raw starts. It is 0 for a
	// document with an Err, which is about all of Source and has no line.
	StartLine int

	// Raw is the document's bytes, comments included. Line endings are
	// normalised to a single "\n", so lines in Raw map 1:1 to lines in Source
	// starting at StartLine.
	Raw []byte

	// Err is why Source could not be read, or has nothing to read. It is set only
	// for a loader created with ReportUnreadable, and the document has no Raw.
	Err error
}

// A DocumentLoader loads YAML documents without decoding them, keeping where
// each came from.
type DocumentLoader interface {
	Load() ([]Document, error)
}

// A DocumentLoaderOption configures a DocumentLoader.
type DocumentLoaderOption func(*documentLoaderOptions)

type documentLoaderOptions struct {
	stdin      io.Reader
	shallow    bool
	unreadable bool
	required   bool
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

// ReportUnreadable makes the loader return what it cannot read as a document of
// its own, with the error in Err, and go on with the other sources, instead of
// failing on the first one. It is for a command that reports on each source, such
// as a linter. The error is the one of the system, such as "stat x: no such file
// or directory". A source that cannot be split into documents gives only the
// error, not the documents before it.
//
// Every source gives at least one document: a file, or standard input, with no
// documents is one empty document (StartLine 1), and a directory with no YAML
// files is one document with a NoYAMLFilesError.
func ReportUnreadable() DocumentLoaderOption {
	return func(o *documentLoaderOptions) { o.unreadable = true }
}

// RequireSources makes the loader fail on a source that was named and cannot be
// opened, such as one that does not exist or has no permission, which is a mistake
// of the arguments, such as a typo. With ReportUnreadable, what is found inside a
// directory, and what is wrong in a file that could be opened, are still returned
// as documents. Standard input is not a path, and is not checked.
func RequireSources() DocumentLoaderOption {
	return func(o *documentLoaderOptions) { o.required = true }
}

// NoYAMLFilesError is the Err for a directory with no YAML files, with
// ReportUnreadable.
type NoYAMLFilesError struct {
	// SubdirectoriesSkipped says that the files may be in subdirectories, which
	// were not searched because of WithoutRecursion.
	SubdirectoriesSkipped bool
}

// Error says that there are no YAML files. The directory is the Source of the
// document, not part of the message.
func (e *NoYAMLFilesError) Error() string {
	return "no YAML files found"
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
		switch {
		case err != nil && o.unreadable && !o.required:
			l = &documentLoader{source: source, inaccessible: []Document{{Source: source, Err: systemError(err)}}}
		case err != nil && len(sources) == 1:
			return nil, err
		case err != nil:
			return nil, errors.Wrapf(err, "cannot create loader for %q", source)
		}
		l.shallow = o.shallow
		l.unreadable = o.unreadable
		l.required = o.required
		loaders = append(loaders, l)
	}
	return multiDocumentLoader(loaders), nil
}

type documentLoader struct {
	source  string
	dir     bool
	stdin   io.Reader
	shallow bool

	// unreadable is ReportUnreadable. inaccessible is the document, with the
	// error, of a source that cannot be accessed.
	unreadable   bool
	inaccessible []Document

	// required is RequireSources: what the system does not let be opened, in the
	// source itself, fails the loader.
	required bool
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
	case l.inaccessible != nil:
		return l.inaccessible, nil
	case l.source == StdinSource:
		docs, err := SplitDocuments(StdinSource, l.stdin)
		if l.unreadable {
			return reportUnreadable(StdinSource, docs, err), nil
		}
		return docs, errors.Wrap(err, "cannot load YAML stream from stdin")
	case l.dir:
		return l.loadDirectory()
	default:
		docs, err := l.readFile(l.source, true)
		return docs, errors.Wrap(err, "cannot read file")
	}
}

// loadDirectory returns the documents of the files in the directory that was
// named, and in its subdirectories unless the loader is shallow.
func (l *documentLoader) loadDirectory() ([]Document, error) {
	// Walk does not open a directory that is a symbolic link, so a named directory
	// that cannot be read would be a directory with no YAML files.
	if l.required {
		f, err := os.Open(l.source)
		if err != nil {
			return nil, errors.Wrap(err, "cannot read folder")
		}

		_ = f.Close()
	}

	var (
		docs    []Document
		skipped bool // there are subdirectories that were not searched
	)
	root := l.source
	// Walk does not follow a symbolic link, not even the one that it starts at. With
	// a separator at the end of it, the system resolves it as the directory that it
	// is a link to, as it did when the loader was created.
	if fi, err := os.Lstat(root); err == nil && fi.Mode()&os.ModeSymlink != 0 {
		root += string(filepath.Separator)
	}

	err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		// Skip subdirectories even if Walk could not read their contents.
		if info != nil && info.IsDir() && l.shallow && path != root {
			skipped = true
			return filepath.SkipDir
		}
		if err != nil {
			if l.unreadable {
				docs = append(docs, Document{Source: path, Err: systemError(err)})
				return nil
			}
			return err
		}
		if !isYamlFile(info) {
			return nil
		}
		d, err := l.readFile(path, false)
		if err != nil {
			return err
		}
		docs = append(docs, d...)
		return nil
	})
	if err == nil && l.unreadable && len(docs) == 0 {
		return []Document{{Source: l.source, Err: &NoYAMLFilesError{SubdirectoriesSkipped: skipped}}}, nil
	}
	return docs, errors.Wrap(err, "cannot read folder")
}

// readFile returns the documents of a file, or with ReportUnreadable, what that
// option says for a file that cannot be read or has none. Named says that the file
// is a source, and not one that was found inside a directory.
func (l *documentLoader) readFile(path string, named bool) ([]Document, error) {
	docs, err := readDocuments(path)

	var notOpened *cannotOpenError
	if l.unreadable && (!named || !l.required || !errors.As(err, &notOpened)) {
		return reportUnreadable(path, docs, err), nil
	}

	return docs, err
}

// reportUnreadable returns the documents of a file or of standard input, or one
// document with the error, or one empty document, as ReportUnreadable says.
func reportUnreadable(source string, docs []Document, err error) []Document {
	switch {
	case err != nil:
		return []Document{{Source: source, Err: systemError(err)}}
	case len(docs) == 0:
		return []Document{{Source: source, StartLine: 1}}
	}

	return docs
}

// cannotOpenError is the error of a file that the system does not let be opened, to
// tell it from the errors of what is in the file.
type cannotOpenError struct{ err error }

func (e *cannotOpenError) Error() string { return e.err.Error() }
func (e *cannotOpenError) Unwrap() error { return e.err }

func readDocuments(path string) ([]Document, error) {
	// The path as it was named, as the stat of the loader has it: cleaning it would
	// change where a symbolic link followed by .. goes.
	f, err := os.Open(path) //nolint:gosec // The path is what the user asked to read.
	if err != nil {
		return nil, &cannotOpenError{errors.Wrap(err, "cannot open file")}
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

// systemError returns the error of the system in err, such as "open x: permission
// denied", without the wrappers of the loader. Another error is returned as its cause.
func systemError(err error) error {
	var pathErr *fs.PathError
	if errors.As(err, &pathErr) {
		return pathErr
	}

	return errors.Cause(err)
}
