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
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"
	"k8s.io/apimachinery/pkg/util/yaml"
)

func TestSplitDocuments(t *testing.T) {
	type doc struct {
		StartLine int
		Raw       string
	}

	type args struct {
		input string
	}

	type want struct {
		docs []doc
		err  error
	}

	longLine := "k: " + strings.Repeat("x", 5000) + "\n"

	cases := map[string]struct {
		reason string
		args   args
		want   want
	}{
		"Single": {
			reason: "One document starts on line 1.",
			args:   args{input: "a: 1\nb: 2\n"},
			want:   want{docs: []doc{{StartLine: 1, Raw: "a: 1\nb: 2\n"}}},
		},
		"Separated": {
			reason: "A document after a separator starts on the line after it.",
			args:   args{input: "a: 1\n---\nb: 2\n"},
			want:   want{docs: []doc{{StartLine: 1, Raw: "a: 1\n"}, {StartLine: 3, Raw: "b: 2\n"}}},
		},
		"LeadingSeparator": {
			reason: "A leading separator stays at the start of the first document, as YamlStream keeps it.",
			args:   args{input: "---\na: 1\n---\nb: 2\n"},
			want:   want{docs: []doc{{StartLine: 1, Raw: "---\na: 1\n"}, {StartLine: 4, Raw: "b: 2\n"}}},
		},
		"SeparatorWithComment": {
			reason: "A separator may carry a trailing comment.",
			args:   args{input: "a: 1\n--- # next\nb: 2\n"},
			want:   want{docs: []doc{{StartLine: 1, Raw: "a: 1\n"}, {StartLine: 3, Raw: "b: 2\n"}}},
		},
		"SeparatorWithWhitespace": {
			reason: "A separator may carry trailing whitespace.",
			args:   args{input: "a: 1\n--- \t\nb: 2\n"},
			want:   want{docs: []doc{{StartLine: 1, Raw: "a: 1\n"}, {StartLine: 3, Raw: "b: 2\n"}}},
		},
		"LeadingComment": {
			reason: "Comments before the first document belong to it and keep its start at line 1.",
			args:   args{input: "# header\n# more\na: 1\n"},
			want:   want{docs: []doc{{StartLine: 1, Raw: "# header\n# more\na: 1\n"}}},
		},
		"CommentBeforeSecond": {
			reason: "Comments after a separator belong to the next document.",
			args:   args{input: "a: 1\n---\n# about b\nb: 2\n"},
			want:   want{docs: []doc{{StartLine: 1, Raw: "a: 1\n"}, {StartLine: 3, Raw: "# about b\nb: 2\n"}}},
		},
		"CommentOnlyDocument": {
			reason: "A document holding only a comment is returned, though Load drops it when decoding.",
			args:   args{input: "a: 1\n---\n# only\n---\nc: 3\n"},
			want:   want{docs: []doc{{StartLine: 1, Raw: "a: 1\n"}, {StartLine: 3, Raw: "# only\n"}, {StartLine: 5, Raw: "c: 3\n"}}},
		},
		"EmptyDocuments": {
			reason: "Back-to-back separators yield what YamlStream yields: a separator-only document and no empty ones.",
			args:   args{input: "a: 1\n---\n---\n---\nb: 2\n"},
			want:   want{docs: []doc{{StartLine: 1, Raw: "a: 1\n"}, {StartLine: 3, Raw: "---\n"}, {StartLine: 5, Raw: "b: 2\n"}}},
		},
		"TrailingSeparator": {
			reason: "A trailing separator adds no document.",
			args:   args{input: "a: 1\n---\n"},
			want:   want{docs: []doc{{StartLine: 1, Raw: "a: 1\n"}}},
		},
		"TrailingSeparatorNoNewline": {
			reason: "A trailing separator without a newline adds no document.",
			args:   args{input: "a: 1\n---"},
			want:   want{docs: []doc{{StartLine: 1, Raw: "a: 1\n"}}},
		},
		"NoTrailingNewline": {
			reason: "A final line without a newline is normalised to end in one.",
			args:   args{input: "a: 1\n---\nb: 2"},
			want:   want{docs: []doc{{StartLine: 1, Raw: "a: 1\n"}, {StartLine: 3, Raw: "b: 2\n"}}},
		},
		"CRLF": {
			reason: "Windows line endings are normalised as YamlStream normalises them, and lines still count.",
			args:   args{input: "a: 1\r\n---\r\nb: 2\r\n"},
			want:   want{docs: []doc{{StartLine: 1, Raw: "a: 1\n"}, {StartLine: 3, Raw: "b: 2\n"}}},
		},
		"LongLine": {
			reason: "A line longer than the read buffer is kept whole and counts as one line.",
			args:   args{input: longLine + "---\nb: 2\n"},
			want:   want{docs: []doc{{StartLine: 1, Raw: longLine}, {StartLine: 3, Raw: "b: 2\n"}}},
		},
		"ByteOrderMark": {
			reason: "A byte order mark stays in Raw, and a first line of BOM and --- is not a separator, as for YamlStream.",
			args:   args{input: "\ufeff---\na: 1\n---\nb: 2\n"},
			want:   want{docs: []doc{{StartLine: 1, Raw: "\ufeff---\na: 1\n"}, {StartLine: 4, Raw: "b: 2\n"}}},
		},
		"Empty": {
			reason: "An empty stream has no documents.",
			args:   args{input: ""},
			want:   want{},
		},
		"InvalidSeparator": {
			reason: "Text after a separator, other than a comment, is an error, as it is for YamlStream.",
			args:   args{input: "a: 1\n--- b\n"},
			want:   want{err: cmpopts.AnyError},
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			docs, err := SplitDocuments("in.yaml", strings.NewReader(tc.args.input))
			if diff := cmp.Diff(tc.want.err, err, cmpopts.EquateErrors()); diff != "" {
				t.Errorf("\n%s\nSplitDocuments(): -want error, +got error:\n%s", tc.reason, diff)
			}
			stream, streamErr := yamlReaderStream(strings.NewReader(tc.args.input))
			if diff := cmp.Diff(tc.want.err, streamErr, cmpopts.EquateErrors()); diff != "" {
				t.Errorf("\n%s\nYAMLReader: -want error, +got error:\n%s", tc.reason, diff)
			}
			if err != nil || streamErr != nil {
				return
			}

			var got []doc
			for _, d := range docs {
				if d.Source != "in.yaml" {
					t.Errorf("\n%s\nSource: want in.yaml, got %q", tc.reason, d.Source)
				}
				got = append(got, doc{StartLine: d.StartLine, Raw: string(d.Raw)})
			}
			if diff := cmp.Diff(tc.want.docs, got); diff != "" {
				t.Errorf("\n%s\nSplitDocuments(): -want, +got:\n%s", tc.reason, diff)
			}

			// The documents must be exactly those YAMLReader returns.
			if diff := cmp.Diff(stream, raws(docs), cmp.Comparer(bytes.Equal)); diff != "" {
				t.Errorf("\n%s\nSplitDocuments() and YAMLReader disagree: -YAMLReader, +SplitDocuments:\n%s", tc.reason, diff)
			}
		})
	}
}

// yamlReaderStream splits r with k8s.io/apimachinery's YAMLReader, dropping
// empty documents: the split SplitDocuments must match.
func yamlReaderStream(r io.Reader) ([][]byte, error) {
	stream := make([][]byte, 0)
	yr := yaml.NewYAMLReader(bufio.NewReader(r))
	for {
		b, err := yr.Read()
		if errors.Is(err, io.EOF) {
			return stream, nil
		}
		if err != nil {
			return nil, err
		}
		if len(b) != 0 {
			stream = append(stream, b)
		}
	}
}

func FuzzSplitDocumentsMatchesYAMLReader(f *testing.F) {
	for _, s := range []string{
		"a: 1\n---\nb: 2\n",
		"---\n---\n",
		"a\r\n--- #x\r\nb",
		"a: 1\n--- b\n",
		"\ufeff---\na: 1\n",
		"a: 1\n---",
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, in string) {
		docs, err := SplitDocuments("x", strings.NewReader(in))
		stream, streamErr := yamlReaderStream(strings.NewReader(in))
		if (err == nil) != (streamErr == nil) {
			t.Fatalf("errors disagree: SplitDocuments %v, YAMLReader %v", err, streamErr)
		}
		if err != nil {
			return
		}
		if diff := cmp.Diff(stream, raws(docs), cmp.Comparer(bytes.Equal)); diff != "" {
			t.Errorf("SplitDocuments() and YAMLReader disagree: -YAMLReader, +SplitDocuments:\n%s", diff)
		}
	})
}

func TestSplitDocumentsErrors(t *testing.T) {
	errBoom := errors.New("boom")

	type args struct {
		source string
		r      io.Reader
	}

	type want struct {
		err error
		msg string
	}

	cases := map[string]struct {
		reason string
		args   args
		want   want
	}{
		"ReadError": {
			reason: "A failing reader's error is returned.",
			args:   args{source: "in.yaml", r: iotest.ErrReader(errBoom)},
			want: want{
				err: errBoom,
				msg: "cannot parse YAML stream: boom",
			},
		},
		"InvalidSeparatorInFile": {
			reason: "An invalid separator error names the file and line, and says what a separator may contain.",
			args:   args{source: "in.yaml", r: strings.NewReader("a: 1\n--- b\n")},
			want: want{
				err: cmpopts.AnyError,
				msg: `cannot parse YAML stream: invalid document separator "--- b" on line 2 of in.yaml: "---" may be followed only by whitespace or a comment`,
			},
		},
		"InvalidSeparatorUnnamed": {
			reason: "An invalid separator error from an unnamed stream gives only the line.",
			args:   args{source: "", r: strings.NewReader("a: 1\n--- b\n")},
			want: want{
				err: cmpopts.AnyError,
				msg: `cannot parse YAML stream: invalid document separator "--- b" on line 2: "---" may be followed only by whitespace or a comment`,
			},
		},
		"InvalidSeparatorOnStdin": {
			reason: "An invalid separator error names stdin, not its - source.",
			args:   args{source: StdinSource, r: strings.NewReader("--- b\n")},
			want: want{
				err: cmpopts.AnyError,
				msg: `cannot parse YAML stream: invalid document separator "--- b" on line 1 of stdin: "---" may be followed only by whitespace or a comment`,
			},
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := SplitDocuments(tc.args.source, tc.args.r)
			if diff := cmp.Diff(tc.want.err, err, cmpopts.EquateErrors()); diff != "" {
				t.Errorf("\n%s\nSplitDocuments(): -want error, +got error:\n%s", tc.reason, diff)
			}
			if err == nil {
				return
			}
			if diff := cmp.Diff(tc.want.msg, err.Error()); diff != "" {
				t.Errorf("\n%s\nSplitDocuments(): -want message, +got message:\n%s", tc.reason, diff)
			}
		})
	}
}

const documentsDir = "testdata/documents/valid"

var (
	docA1 = Document{Source: documentsDir + "/a.yaml", StartLine: 1, Raw: []byte("a: 1\n")}
	docA2 = Document{Source: documentsDir + "/a.yaml", StartLine: 3, Raw: []byte("b: 2\n")}
	docX  = Document{Source: documentsDir + "/tree/x/one.yaml", StartLine: 1, Raw: []byte("x: 1\n")}
	docY  = Document{Source: documentsDir + "/tree/y/two.yml", StartLine: 1, Raw: []byte("y: 1\n")}

	stdinInput = "a: 1\n---\nb: 2\n"
	stdin1     = Document{Source: StdinSource, StartLine: 1, Raw: []byte("a: 1\n")}
	stdin2     = Document{Source: StdinSource, StartLine: 3, Raw: []byte("b: 2\n")}
)

func TestNewDocumentLoader(t *testing.T) {
	t.Parallel()

	type args struct {
		input string
	}

	type want struct {
		docs []Document
	}

	cases := map[string]struct {
		reason string
		args   args
		want   want
	}{
		"File": {
			reason: "A file's documents are returned with the line each starts on.",
			args:   args{input: documentsDir + "/a.yaml"},
			want:   want{docs: []Document{docA1, docA2}},
		},
		"Directory": {
			reason: "A directory is searched recursively for .yaml and .yml files; other files are skipped.",
			args:   args{input: documentsDir + "/tree"},
			want:   want{docs: []Document{docX, docY}},
		},
		"List": {
			reason: "A comma-separated list returns each source's documents in order.",
			args:   args{input: documentsDir + "/a.yaml," + documentsDir + "/tree"},
			want:   want{docs: []Document{docA1, docA2, docX, docY}},
		},
		"Stdin": {
			reason: "The source - reads the reader WithStdin supplies.",
			args:   args{input: "-"},
			want:   want{docs: []Document{stdin1, stdin2}},
		},
		"StdinInList": {
			reason: "A repeated - in a comma-separated list is read once.",
			args:   args{input: "-," + documentsDir + "/a.yaml,-"},
			want:   want{docs: []Document{stdin1, stdin2, docA1, docA2}},
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			l, err := NewDocumentLoader(tc.args.input, WithStdin(strings.NewReader(stdinInput)))
			if err != nil {
				t.Fatalf("\n%s\nNewDocumentLoader(): %v", tc.reason, err)
			}
			got, err := l.Load()
			if err != nil {
				t.Fatalf("\n%s\nLoad(): %v", tc.reason, err)
			}
			if diff := cmp.Diff(tc.want.docs, got); diff != "" {
				t.Errorf("\n%s\nLoad(): -want, +got:\n%s", tc.reason, diff)
			}
		})
	}
}

func TestNewExactDocumentLoader(t *testing.T) {
	t.Parallel()

	type args struct {
		sources []string
	}

	type want struct {
		docs []Document
	}

	cases := map[string]struct {
		reason string
		args   args
		want   want
	}{
		"CommaInPath": {
			reason: "A comma is part of the path, not a separator.",
			args:   args{sources: []string{documentsDir + "/with,comma.yaml"}},
			want: want{docs: []Document{
				{Source: documentsDir + "/with,comma.yaml", StartLine: 1, Raw: []byte("c: 1\n")},
			}},
		},
		"Sources": {
			reason: "Each source's documents are returned in order.",
			args:   args{sources: []string{documentsDir + "/tree", documentsDir + "/a.yaml"}},
			want:   want{docs: []Document{docX, docY, docA1, docA2}},
		},
		"RepeatedStdin": {
			reason: "A repeated - is read once.",
			args:   args{sources: []string{"-", "-"}},
			want:   want{docs: []Document{stdin1, stdin2}},
		},
		"NoSources": {
			reason: "No sources load no documents.",
			args:   args{},
			want:   want{},
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			l, err := NewExactDocumentLoader(tc.args.sources, WithStdin(strings.NewReader(stdinInput)))
			if err != nil {
				t.Fatalf("\n%s\nNewExactDocumentLoader(): %v", tc.reason, err)
			}
			got, err := l.Load()
			if err != nil {
				t.Fatalf("\n%s\nLoad(): %v", tc.reason, err)
			}
			if diff := cmp.Diff(tc.want.docs, got); diff != "" {
				t.Errorf("\n%s\nLoad(): -want, +got:\n%s", tc.reason, diff)
			}
		})
	}
}

// TestNewExactDocumentLoader_NamedPathIsNotCleaned tests that a file is opened by the path that it was
// named by, as it is stat, so a symbolic link followed by .. goes where the system
// says, and not where a cleaned path does.
func TestNewExactDocumentLoader_NamedPathIsNotCleaned(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()

	if err := os.MkdirAll(filepath.Join(dir, "real", "nested"), 0o755); err != nil {
		t.Fatal(err)
	}

	// The file is next to the directory that the link goes to, and not next to the
	// link, which is where a cleaned path looks for it.
	if err := os.WriteFile(filepath.Join(dir, "real", "viafile.yaml"), []byte("a: 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := os.Symlink(filepath.Join("real", "nested"), filepath.Join(dir, "link")); err != nil {
		t.Skipf("cannot create a symbolic link: %v", err)
	}

	named := strings.Join([]string{dir, "link", "..", "viafile.yaml"}, string(filepath.Separator))

	l, err := NewExactDocumentLoader([]string{named})
	if err != nil {
		t.Fatalf("NewExactDocumentLoader(...): unexpected error: %v", err)
	}

	docs, err := l.Load()
	if err != nil {
		t.Fatalf("Load(): unexpected error: %v", err)
	}

	if len(docs) != 1 || string(docs[0].Raw) != "a: 1\n" {
		t.Errorf("Load(): want the document of the file, got %v", docs)
	}
}

// TestNewExactDocumentLoader_NamedSymlinkDirectory tests that a directory that is a symbolic link is read
// as the directory that it is a link to, as it is when the loader is created, and
// that what is found inside it is not changed.
func TestNewExactDocumentLoader_NamedSymlinkDirectory(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()

	write := func(path string) {
		t.Helper()

		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(path, []byte("a: 1\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	write(filepath.Join(dir, "real", "a.yaml"))
	write(filepath.Join(dir, "real", "sub", "b.yaml"))

	link := filepath.Join(dir, "link")
	if err := os.Symlink("real", link); err != nil {
		t.Skipf("cannot create a symbolic link: %v", err)
	}

	cases := map[string]struct {
		reason string
		opts   []DocumentLoaderOption
		want   []string
	}{
		"Recursive": {
			reason: "The files of the directory that the link goes to are read, and the ones of its subdirectories.",
			want:   []string{"link/a.yaml", "link/sub/b.yaml"},
		},
		"WithoutRecursion": {
			reason: "Not searching the subdirectories is not changed by the link.",
			opts:   []DocumentLoaderOption{WithoutRecursion()},
			want:   []string{"link/a.yaml"},
		},
		"ReportUnreadable": {
			reason: "With ReportUnreadable it is not a directory with no YAML files.",
			opts:   []DocumentLoaderOption{ReportUnreadable()},
			want:   []string{"link/a.yaml", "link/sub/b.yaml"},
		},
		"RequireSources": {
			reason: "A named directory that is a link is a source that can be opened, and its files are read.",
			opts:   []DocumentLoaderOption{ReportUnreadable(), RequireSources()},
			want:   []string{"link/a.yaml", "link/sub/b.yaml"},
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			l, err := NewExactDocumentLoader([]string{link}, tc.opts...)
			if err != nil {
				t.Fatalf("%s\nNewExactDocumentLoader(...): unexpected error: %v", tc.reason, err)
			}

			docs, err := l.Load()
			if err != nil {
				t.Fatalf("%s\nLoad(): unexpected error: %v", tc.reason, err)
			}

			got := make([]string, 0, len(docs))

			for _, d := range docs {
				if d.Err != nil {
					t.Errorf("%s\nLoad(): unexpected error for %q: %v", tc.reason, d.Source, d.Err)
				}

				// The path under the link, whatever the separator of the system.
				rel, err := filepath.Rel(dir, d.Source)
				if err != nil {
					t.Fatal(err)
				}

				got = append(got, filepath.ToSlash(rel))
			}

			if diff := cmp.Diff(tc.want, got, cmpopts.SortSlices(func(a, b string) bool { return a < b })); diff != "" {
				t.Errorf("%s\nLoad(): -want, +got:\n%s", tc.reason, diff)
			}
		})
	}
}

func TestNewDocumentLoaderDefaultStdin(t *testing.T) {
	l, err := NewDocumentLoader(StdinSource, WithStdin(nil))
	if err != nil {
		t.Fatalf("NewDocumentLoader(): %v", err)
	}
	m, ok := l.(multiDocumentLoader)
	if !ok || len(m) != 1 {
		t.Fatalf("NewDocumentLoader(): want one multiDocumentLoader entry, got %#v", l)
	}
	if m[0].stdin != os.Stdin {
		t.Errorf("WithStdin(nil): want os.Stdin, got %v", m[0].stdin)
	}
}

func TestDocumentLoaderErrors(t *testing.T) {
	t.Parallel()

	const bad = "testdata/documents/invalid/bad.yaml"

	type args struct {
		input string

		// setup, if set, builds the input under dir and returns it, and a
		// func run between creating the loader and calling Load.
		setup func(t *testing.T, dir string) (string, func())
	}

	type want struct {
		newErr     error
		loadErr    error
		loadErrMsg string
	}

	cases := map[string]struct {
		reason string
		args   args
		want   want
	}{
		"Missing": {
			reason: "A missing source fails loader creation.",
			args:   args{input: "testdata/documents/missing.yaml"},
			want:   want{newErr: fs.ErrNotExist},
		},
		"MissingInList": {
			reason: "A missing source in a comma-separated list fails loader creation.",
			args:   args{input: documentsDir + "/a.yaml,testdata/documents/missing.yaml"},
			want:   want{newErr: fs.ErrNotExist},
		},
		"CommaInPath": {
			reason: "NewDocumentLoader splits a path containing a comma, so the halves are missing.",
			args:   args{input: documentsDir + "/with,comma.yaml"},
			want:   want{newErr: fs.ErrNotExist},
		},
		"InvalidFile": {
			reason: "An invalid document in one of several sources fails Load, naming the file and line.",
			args:   args{input: documentsDir + "/a.yaml," + bad},
			want: want{
				loadErr:    cmpopts.AnyError,
				loadErrMsg: `cannot read file: cannot parse YAML stream: invalid document separator "--- b" on line 2 of ` + bad + `: "---" may be followed only by whitespace or a comment`,
			},
		},
		"InvalidFileInDir": {
			reason: "An invalid document in a directory fails Load, naming the file and line.",
			args:   args{input: filepath.Dir(bad)},
			want: want{
				loadErr:    cmpopts.AnyError,
				loadErrMsg: `cannot read folder: cannot parse YAML stream: invalid document separator "--- b" on line 2 of ` + bad + `: "---" may be followed only by whitespace or a comment`,
			},
		},
		"DirRemoved": {
			reason: "A directory removed after the loader is created fails Load.",
			args: args{setup: func(t *testing.T, dir string) (string, func()) {
				t.Helper()
				sub := filepath.Join(dir, "sub")
				if err := os.Mkdir(sub, 0o755); err != nil {
					t.Fatal(err)
				}
				return sub, func() {
					if err := os.RemoveAll(sub); err != nil {
						t.Fatal(err)
					}
				}
			}},
			want: want{loadErr: fs.ErrNotExist},
		},
		"FileRemoved": {
			reason: "A file removed after the loader is created fails Load.",
			args: args{setup: func(t *testing.T, dir string) (string, func()) {
				t.Helper()
				f := filepath.Join(dir, "gone.yaml")
				if err := os.WriteFile(f, []byte("a: 1\n"), 0o600); err != nil {
					t.Fatal(err)
				}
				return f, func() {
					if err := os.Remove(f); err != nil {
						t.Fatal(err)
					}
				}
			}},
			want: want{loadErr: fs.ErrNotExist},
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			input, between := tc.args.input, func() {}
			if tc.args.setup != nil {
				input, between = tc.args.setup(t, t.TempDir())
			}

			l, err := NewDocumentLoader(input)
			if diff := cmp.Diff(tc.want.newErr, err, cmpopts.EquateErrors()); diff != "" {
				t.Errorf("\n%s\nNewDocumentLoader(): -want error, +got error:\n%s", tc.reason, diff)
			}
			if err != nil {
				return
			}
			between()
			_, err = l.Load()
			if diff := cmp.Diff(tc.want.loadErr, err, cmpopts.EquateErrors()); diff != "" {
				t.Errorf("\n%s\nLoad(): -want error, +got error:\n%s", tc.reason, diff)
			}
			if err != nil && tc.want.loadErrMsg != "" {
				if diff := cmp.Diff(tc.want.loadErrMsg, err.Error()); diff != "" {
					t.Errorf("\n%s\nLoad(): -want message, +got message:\n%s", tc.reason, diff)
				}
			}
		})
	}
}

func TestNewExactDocumentLoaderWithoutRecursion(t *testing.T) {
	cases := map[string]struct {
		reason string
		opts   []DocumentLoaderOption
		want   []string
	}{
		"Recursive": {
			reason: "A directory is searched recursively by default.",
			want:   []string{"testdata/folder/nested-folder/resource-a.yaml", "testdata/folder/resource-b.yaml"},
		},
		"WithoutRecursion": {
			reason: "WithoutRecursion loads only the files directly in the directory.",
			opts:   []DocumentLoaderOption{WithoutRecursion()},
			want:   []string{"testdata/folder/resource-b.yaml"},
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			l, err := NewExactDocumentLoader([]string{"testdata/folder"}, tc.opts...)
			if err != nil {
				t.Fatalf("NewExactDocumentLoader(...): unexpected error: %v", err)
			}

			docs, err := l.Load()
			if err != nil {
				t.Fatalf("Load(...): unexpected error: %v", err)
			}

			got := make([]string, 0, len(docs))
			for _, d := range docs {
				got = append(got, d.Source)
			}

			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("%s\nLoad(...): -want, +got:\n%s", tc.reason, diff)
			}
		})
	}
}

func TestReportUnreadable(t *testing.T) {
	t.Parallel()

	// An unreadable file is a symbolic link that points nowhere: unlike a file
	// without permission, it is unreadable for any user.
	dangling := func(t *testing.T, dir, name string) string {
		t.Helper()

		path := filepath.Join(dir, name)
		if err := os.Symlink(filepath.Join(dir, "nowhere"), path); err != nil {
			t.Skipf("cannot create a symbolic link: %v", err)
		}

		return path
	}

	write := func(t *testing.T, dir, name, content string) string {
		t.Helper()

		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}

		return path
	}

	type doc struct {
		source string
		err    error
		raw    string

		// startLine is 1 for a document of a file, empty or not, and 0 for one
		// with an error, which has no line.
		startLine int

		// noFiles, if set, is the error that the document must have: the error of
		// a directory with no YAML files, with these fields.
		noFiles *NoYAMLFilesError

		// errPrefix is how the message of err starts, if it is set: the error of
		// the system says which operation failed.
		errPrefix string
	}

	type args struct {
		// setup builds the sources under dir and returns them.
		setup func(t *testing.T, dir string) []string
		opts  []DocumentLoaderOption
	}

	type want struct {
		docs []doc
	}

	cases := map[string]struct {
		reason string
		args   args
		want   want
	}{
		"MissingSource": {
			reason: "A source that does not exist is a document with the error, and does not stop the others.",
			args: args{setup: func(t *testing.T, dir string) []string {
				t.Helper()
				return []string{filepath.Join(dir, "missing.yaml"), write(t, dir, "a.yaml", "a: 1\n")}
			}},
			want: want{docs: []doc{
				{source: "missing.yaml", err: fs.ErrNotExist, errPrefix: "stat "},
				{source: "a.yaml", raw: "a: 1\n", startLine: 1},
			}},
		},
		"DanglingLink": {
			reason: "A symbolic link that points nowhere, given as a source, is a document with the error.",
			args: args{setup: func(t *testing.T, dir string) []string {
				t.Helper()
				return []string{dangling(t, dir, "x.yaml"), write(t, dir, "a.yaml", "a: 1\n")}
			}},
			want: want{docs: []doc{
				{source: "x.yaml", err: fs.ErrNotExist, errPrefix: "stat "},
				{source: "a.yaml", raw: "a: 1\n", startLine: 1},
			}},
		},
		"DanglingLinkInDirectory": {
			reason: "A file of a directory that cannot be opened is a document with the error, and the other files are loaded.",
			args: args{setup: func(t *testing.T, dir string) []string {
				t.Helper()
				dangling(t, dir, "b.yaml")
				write(t, dir, "a.yaml", "a: 1\n")
				write(t, dir, "c.yaml", "c: 1\n")
				return []string{dir}
			}},
			want: want{docs: []doc{
				{source: "a.yaml", raw: "a: 1\n", startLine: 1},
				{source: "b.yaml", err: fs.ErrNotExist, errPrefix: "open "},
				{source: "c.yaml", raw: "c: 1\n", startLine: 1},
			}},
		},
		"EmptyDirectory": {
			reason: "A directory with no YAML files is one document with the error, so that it is not missed.",
			args: args{setup: func(t *testing.T, dir string) []string {
				t.Helper()
				d := filepath.Join(dir, "d")
				if err := os.Mkdir(d, 0o755); err != nil {
					t.Fatal(err)
				}
				write(t, d, "notes.txt", "not YAML\n")
				return []string{d}
			}},
			want: want{docs: []doc{{source: "d", err: cmpopts.AnyError, noFiles: &NoYAMLFilesError{}}}},
		},
		"EmptyDirectoryWithSkippedSubdirectories": {
			reason: "A directory with no YAML files, whose subdirectories were not searched, says that the files may be in them.",
			args: args{
				setup: func(t *testing.T, dir string) []string {
					t.Helper()
					d := filepath.Join(dir, "d")
					if err := os.MkdirAll(filepath.Join(d, "sub"), 0o755); err != nil {
						t.Fatal(err)
					}
					write(t, filepath.Join(d, "sub"), "a.yaml", "a: 1\n")
					return []string{d}
				},
				opts: []DocumentLoaderOption{WithoutRecursion()},
			},
			want: want{docs: []doc{{source: "d", err: cmpopts.AnyError, noFiles: &NoYAMLFilesError{SubdirectoriesSkipped: true}}}},
		},
		"EmptyDirectoryWithSearchedSubdirectories": {
			reason: "A directory whose subdirectories were searched, and have no YAML files either, does not say that the files may be in them.",
			args: args{setup: func(t *testing.T, dir string) []string {
				t.Helper()
				d := filepath.Join(dir, "d")
				if err := os.MkdirAll(filepath.Join(d, "sub"), 0o755); err != nil {
					t.Fatal(err)
				}
				return []string{d}
			}},
			want: want{docs: []doc{{source: "d", err: cmpopts.AnyError, noFiles: &NoYAMLFilesError{}}}},
		},
		"UnreadableDirectory": {
			reason: "A directory that cannot be read is a document with the error, and the other files are loaded.",
			args: args{setup: func(t *testing.T, dir string) []string {
				t.Helper()

				// Permissions do not stop root, and are not the same on Windows.
				if os.Geteuid() == 0 || runtime.GOOS == "windows" {
					t.Skip("the permissions of a directory do not stop this user")
				}

				write(t, dir, "a.yaml", "a: 1\n")

				sub := filepath.Join(dir, "sub")
				if err := os.Mkdir(sub, 0o755); err != nil {
					t.Fatal(err)
				}

				if err := os.Chmod(sub, 0o000); err != nil {
					t.Fatal(err)
				}

				// The cleanup of the temporary directory needs to read it.
				t.Cleanup(func() { _ = os.Chmod(sub, 0o755) })

				return []string{dir}
			}},
			want: want{docs: []doc{
				{source: "a.yaml", raw: "a: 1\n", startLine: 1},
				{source: "sub", err: fs.ErrPermission, errPrefix: "open "},
			}},
		},
		"InvalidSeparator": {
			reason: "A file that cannot be split into documents is one document with the error, and none of its documents, not even the one before the error.",
			args: args{setup: func(t *testing.T, dir string) []string {
				t.Helper()
				return []string{write(t, dir, "bad.yaml", "a: 1\n--- b\n"), write(t, dir, "a.yaml", "a: 1\n")}
			}},
			want: want{docs: []doc{
				{source: "bad.yaml", err: cmpopts.AnyError},
				{source: "a.yaml", raw: "a: 1\n", startLine: 1},
			}},
		},
		"EmptyFile": {
			reason: "A file with no content is one empty document, so that it is not missed.",
			args: args{setup: func(t *testing.T, dir string) []string {
				t.Helper()
				return []string{write(t, dir, "empty.yaml", "")}
			}},
			want: want{docs: []doc{{source: "empty.yaml", startLine: 1}}},
		},
		"EmptyFileInDirectory": {
			reason: "An empty file of a directory is one empty document too.",
			args: args{setup: func(t *testing.T, dir string) []string {
				t.Helper()
				write(t, dir, "a.yaml", "a: 1\n")
				write(t, dir, "empty.yaml", "")
				return []string{dir}
			}},
			want: want{docs: []doc{
				{source: "a.yaml", raw: "a: 1\n", startLine: 1},
				{source: "empty.yaml", startLine: 1},
			}},
		},
		"EmptyStdin": {
			reason: "Empty standard input is one empty document too, so that it is not missed.",
			args: args{
				setup: func(t *testing.T, _ string) []string {
					t.Helper()
					return []string{StdinSource}
				},
				opts: []DocumentLoaderOption{WithStdin(strings.NewReader(""))},
			},
			want: want{docs: []doc{{source: StdinSource, startLine: 1}}},
		},
		"Stdin": {
			reason: "Standard input that cannot be split into documents is one document with the error, and none of its documents, not even the one before the error.",
			args: args{
				setup: func(t *testing.T, _ string) []string {
					t.Helper()
					return []string{StdinSource}
				},
				opts: []DocumentLoaderOption{WithStdin(strings.NewReader("a: 1\n--- b\n"))},
			},
			want: want{docs: []doc{{source: StdinSource, err: cmpopts.AnyError}}},
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			sources := tc.args.setup(t, dir)

			l, err := NewExactDocumentLoader(sources, append([]DocumentLoaderOption{ReportUnreadable()}, tc.args.opts...)...)
			if err != nil {
				t.Fatalf("%s\nNewExactDocumentLoader(...): unexpected error: %v", tc.reason, err)
			}

			docs, err := l.Load()
			if err != nil {
				t.Fatalf("%s\nLoad(): unexpected error: %v", tc.reason, err)
			}

			got := make([]doc, 0, len(docs))
			for _, d := range docs {
				got = append(got, doc{source: d.Source, err: d.Err, raw: string(d.Raw), startLine: d.StartLine})
			}

			// Sources are compared by their name in dir.
			for i := range got {
				if got[i].source != StdinSource {
					got[i].source = filepath.Base(got[i].source)
				}
			}

			if diff := cmp.Diff(tc.want.docs, got, cmp.AllowUnexported(doc{}), cmpopts.IgnoreFields(doc{}, "errPrefix", "noFiles"), cmpopts.EquateErrors()); diff != "" {
				t.Fatalf("%s\nLoad(): -want, +got:\n%s", tc.reason, diff)
			}

			for i, w := range tc.want.docs {
				var noFiles *NoYAMLFilesError
				if w.noFiles != nil && (!errors.As(got[i].err, &noFiles) || *noFiles != *w.noFiles) {
					t.Errorf("%s\nLoad(): want the error of %q to be %+v, got %#v", tc.reason, got[i].source, *w.noFiles, got[i].err)
				}

				// The error of the system says which operation failed.
				if !strings.HasPrefix(fmt.Sprint(got[i].err), w.errPrefix) {
					t.Errorf("%s\nLoad(): want the error of %q to start with %q, got %q", tc.reason, got[i].source, w.errPrefix, got[i].err)
				}
			}
		})
	}
}

// TestReportUnreadableDefault tests that what is unreadable fails the loader
// unless it is asked to report it.
func TestReportUnreadableDefault(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "empty.yaml"), nil, 0o600); err != nil {
		t.Fatal(err)
	}

	l, err := NewExactDocumentLoader([]string{dir})
	if err != nil {
		t.Fatalf("NewExactDocumentLoader(...): unexpected error: %v", err)
	}

	docs, err := l.Load()
	if err != nil {
		t.Fatalf("Load(): unexpected error: %v", err)
	}

	if len(docs) != 0 {
		t.Errorf("Load(): want no documents for an empty file, got %v", docs)
	}

	// Nor for a directory with no YAML files.
	empty := filepath.Join(t.TempDir(), "empty")
	if err := os.Mkdir(empty, 0o755); err != nil {
		t.Fatal(err)
	}

	l, err = NewExactDocumentLoader([]string{empty})
	if err != nil {
		t.Fatalf("NewExactDocumentLoader(...): unexpected error: %v", err)
	}

	if docs, err := l.Load(); err != nil || len(docs) != 0 {
		t.Errorf("Load(): want no documents and no error for a directory with no YAML files, got %v, %v", docs, err)
	}

	if _, err := NewExactDocumentLoader([]string{filepath.Join(dir, "missing.yaml")}); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("NewExactDocumentLoader(...): want %v, got %v", fs.ErrNotExist, err)
	}
}

// TestRequireSources tests that a source that was named must be readable, and that
// what is found inside a directory, and what is wrong in a file that was opened, is
// still reported.
func TestRequireSources(t *testing.T) {
	t.Parallel()

	// Permissions do not stop root, and are not the same on Windows, so the cases that
	// need them are skipped there, and the others are not.
	permissionsStop := os.Geteuid() != 0 && runtime.GOOS != "windows"

	dir := t.TempDir()

	write := func(path string, mode os.FileMode, content string) string {
		t.Helper()

		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(path, []byte(content), mode); err != nil {
			t.Fatal(err)
		}

		return path
	}

	// A directory that the system does not let be read, which is made readable again
	// so that the directory of the test can be removed.
	locked := func(path string) string {
		t.Helper()

		if err := os.MkdirAll(path, 0o000); err != nil {
			t.Fatal(err)
		}

		t.Cleanup(func() { _ = os.Chmod(path, 0o755) })

		return path
	}

	good := write(filepath.Join(dir, "good.yaml"), 0o600, "a: 1\n")
	badSeparator := write(filepath.Join(dir, "bad.yaml"), 0o600, "a: 1\n--- foo\nb: 2\n")
	denied := write(filepath.Join(dir, "denied.yaml"), 0o000, "a: 1\n")
	lockedDir := locked(filepath.Join(dir, "locked"))

	// A symbolic link to it, which is not always allowed to be created.
	lockedLink := filepath.Join(dir, "lockedlink")
	canLink := os.Symlink(lockedDir, lockedLink) == nil

	// A directory that is reached through a symbolic link and a .., which are only
	// where they say to the system: a path that is cleaned goes somewhere else.
	if err := os.MkdirAll(filepath.Join(dir, "real", "nested"), 0o755); err != nil {
		t.Fatal(err)
	}

	if err := os.MkdirAll(filepath.Join(dir, "real", "empty"), 0o755); err != nil {
		t.Fatal(err)
	}

	canLink = os.Symlink(filepath.Join("real", "nested"), filepath.Join(dir, "link")) == nil && canLink
	viaLink := strings.Join([]string{dir, "link", "..", "empty"}, string(filepath.Separator))

	inside := filepath.Dir(write(filepath.Join(dir, "inside", "ok.yaml"), 0o600, "a: 1\n"))

	insideDenied := filepath.Dir(write(filepath.Join(dir, "insideDenied", "ok.yaml"), 0o600, "a: 1\n"))
	write(filepath.Join(insideDenied, "denied.yaml"), 0o000, "a: 1\n")

	// A directory that has a directory that cannot be read, and a file that can.
	tree := filepath.Dir(write(filepath.Join(dir, "tree", "ok.yaml"), 0o600, "a: 1\n"))
	locked(filepath.Join(tree, "locked"))

	// A summary is what a test looks at in a document: where it is from, why it could
	// not be read if it could not, and whether it has the content and the line of a
	// document that could.
	type summary struct {
		Name string
		Err  string
		Raw  bool
		Line int
	}

	// loaded is a document that was read, and failed is one that was not: it has the
	// error, and no content and no line.
	loaded := func(name string) summary { return summary{Name: name, Raw: true, Line: 1} }
	failed := func(name, err string) summary { return summary{Name: name, Err: err} }

	cases := map[string]struct {
		reason      string
		permissions bool // The case needs the system to refuse a file or a directory.
		symlink     bool // The case needs a symbolic link.
		sources     []string
		opts        []DocumentLoaderOption
		wantErr     error
		want        []summary
	}{
		"Fine": {
			reason:  "Sources that can be read are loaded, and so is what is found inside a directory.",
			sources: []string{good, inside},
			opts:    []DocumentLoaderOption{ReportUnreadable(), RequireSources()},
			want:    []summary{loaded("good.yaml"), loaded("ok.yaml")},
		},
		"Missing": {
			reason:  "A source that does not exist fails, with the others fine, even if unreadable sources are reported.",
			sources: []string{good, filepath.Join(dir, "typo.yaml")},
			opts:    []DocumentLoaderOption{ReportUnreadable(), RequireSources()},
			wantErr: fs.ErrNotExist,
		},
		"Denied": {
			reason:      "A file that the system does not let be opened fails.",
			permissions: true,
			sources:     []string{denied},
			opts:        []DocumentLoaderOption{ReportUnreadable(), RequireSources()},
			wantErr:     fs.ErrPermission,
		},
		"DirectoryDenied": {
			reason:      "A directory that the system does not let be opened fails.",
			permissions: true,
			sources:     []string{lockedDir},
			opts:        []DocumentLoaderOption{ReportUnreadable(), RequireSources()},
			wantErr:     fs.ErrPermission,
		},
		"SymlinkDenied": {
			reason:      "A directory that is a symbolic link to one that the system does not let be opened fails, as the directory does.",
			permissions: true,
			symlink:     true,
			sources:     []string{lockedLink},
			opts:        []DocumentLoaderOption{ReportUnreadable(), RequireSources()},
			wantErr:     fs.ErrPermission,
		},
		"SymlinkAndParent": {
			reason:  "A directory is opened as it was named, so a symbolic link followed by .. goes where the system says, not where a cleaned path does.",
			symlink: true,
			sources: []string{viaLink},
			opts:    []DocumentLoaderOption{ReportUnreadable(), RequireSources()},
			want:    []summary{failed("empty", "other")},
		},
		"FileInsideDenied": {
			reason:      "A file that cannot be opened, inside a directory, is reported, and the others are loaded.",
			permissions: true,
			sources:     []string{insideDenied},
			opts:        []DocumentLoaderOption{ReportUnreadable(), RequireSources()},
			want:        []summary{loaded("ok.yaml"), failed("denied.yaml", "permission")},
		},
		"DirectoryInsideDenied": {
			reason:      "A directory that cannot be read, inside a directory, is reported, and the others are loaded.",
			permissions: true,
			sources:     []string{tree},
			opts:        []DocumentLoaderOption{ReportUnreadable(), RequireSources()},
			want:        []summary{loaded("ok.yaml"), failed("locked", "permission")},
		},
		"InvalidContent": {
			reason:  "What is wrong inside a file that can be opened is reported, not an error, even if the file was named.",
			sources: []string{badSeparator},
			opts:    []DocumentLoaderOption{ReportUnreadable(), RequireSources()},
			want:    []summary{failed("bad.yaml", "other")},
		},
		"Stdin": {
			reason:  "Standard input is not a path.",
			sources: []string{StdinSource},
			opts:    []DocumentLoaderOption{ReportUnreadable(), RequireSources(), WithStdin(strings.NewReader("a: 1\n"))},
			want:    []summary{loaded(StdinSource)},
		},
		"NotRequired": {
			reason:  "Without the option, ReportUnreadable reports a missing source as before.",
			sources: []string{filepath.Join(dir, "typo.yaml")},
			opts:    []DocumentLoaderOption{ReportUnreadable()},
			want:    []summary{failed("typo.yaml", "missing")},
		},
	}

	why := func(err error) string {
		switch {
		case err == nil:
			return ""
		case errors.Is(err, fs.ErrPermission):
			return "permission"
		case errors.Is(err, fs.ErrNotExist):
			return "missing"
		default:
			return "other"
		}
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			if tc.permissions && !permissionsStop {
				t.Skip("the permissions of a file do not stop this user")
			}

			if tc.symlink && !canLink {
				t.Skip("cannot create a symbolic link")
			}

			// A source that does not exist fails when the loader is created, and one that
			// the system does not let be opened when it is read.
			var docs []Document

			l, err := NewExactDocumentLoader(tc.sources, tc.opts...)
			if err == nil {
				docs, err = l.Load()
			}

			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("%s\nLoad(): want %v, got %v", tc.reason, tc.wantErr, err)
				}

				return
			}

			if err != nil {
				t.Fatalf("%s\nLoad(): unexpected error: %v", tc.reason, err)
			}

			got := make([]summary, 0, len(docs))

			for _, d := range docs {
				name := d.Source
				if name != StdinSource {
					name = filepath.Base(name)
				}

				got = append(got, summary{Name: name, Err: why(d.Err), Raw: len(d.Raw) > 0, Line: d.StartLine})
			}

			if diff := cmp.Diff(tc.want, got, cmpopts.SortSlices(func(a, b summary) bool { return a.Name < b.Name })); diff != "" {
				t.Errorf("%s\nLoad(): -want, +got:\n%s", tc.reason, diff)
			}
		})
	}
}
