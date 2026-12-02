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

package render

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/moby/moby/api/pkg/stdcopy"
	"github.com/moby/moby/client"

	"github.com/crossplane/crossplane-runtime/v2/pkg/errors"
	"github.com/crossplane/crossplane-runtime/v2/pkg/logging"

	pkgv1 "github.com/crossplane/crossplane/apis/v2/pkg/v1"
)

func testFunction(name string, annotations map[string]string) pkgv1.Function {
	return pkgv1.Function{
		Name:        name,
		Annotations: annotations,
	}
}

func TestAnnotateFunctions(t *testing.T) {
	t.Parallel()

	c := NewFunctionLogCollector(logging.NewNopLogger())
	fns := []pkgv1.Function{
		testFunction("fn-default", nil),
		testFunction("fn-docker", map[string]string{
			AnnotationKeyRuntime: string(AnnotationValueRuntimeDocker),
		}),
		testFunction("fn-named", map[string]string{
			AnnotationKeyRuntimeNamedContainer: "user-container",
		}),
		testFunction("fn-development", map[string]string{
			AnnotationKeyRuntime: string(AnnotationValueRuntimeDevelopment),
		}),
		testFunction("fn-in-process", map[string]string{
			AnnotationKeyRuntime: string(AnnotationValueRuntimeInProcess),
		}),
	}

	c.AnnotateFunctions(fns)

	// Functions using the Docker runtime get unique generated container names.
	defaultName := fns[0].GetAnnotations()[AnnotationKeyRuntimeNamedContainer]
	dockerName := fns[1].GetAnnotations()[AnnotationKeyRuntimeNamedContainer]
	if !strings.HasPrefix(defaultName, "crossplane-render-fn-default-") {
		t.Errorf("generated container name = %q, want a crossplane-render-fn-default- prefix", defaultName)
	}
	if !strings.HasPrefix(dockerName, "crossplane-render-fn-docker-") {
		t.Errorf("generated container name = %q, want a crossplane-render-fn-docker- prefix", dockerName)
	}
	if defaultName == dockerName {
		t.Errorf("generated container names must be unique, both are %q", defaultName)
	}
	if c.containers["fn-default"] != defaultName || c.containers["fn-docker"] != dockerName {
		t.Errorf("generated names must be recorded, got %v", c.containers)
	}

	// A user-provided container name is respected and recorded as-is.
	if got := fns[2].GetAnnotations()[AnnotationKeyRuntimeNamedContainer]; got != "user-container" {
		t.Errorf("user-provided container name = %q, want user-container", got)
	}
	if got := c.containers["fn-named"]; got != "user-container" {
		t.Errorf("recorded user-provided name = %q, want user-container", got)
	}

	// Functions using other runtimes are skipped entirely.
	for _, fn := range fns[3:] {
		if _, ok := fn.GetAnnotations()[AnnotationKeyRuntimeNamedContainer]; ok {
			t.Errorf("function %s should not be annotated", fn.GetName())
		}
		if _, ok := c.containers[fn.GetName()]; ok {
			t.Errorf("function %s should not be recorded", fn.GetName())
		}
	}
}

func TestAnnotateFunctionsLongNames(t *testing.T) {
	t.Parallel()

	// The render engine reaches function containers via their container name
	// as a Docker DNS hostname, so generated names must stay within the
	// 63-character DNS label limit even for long function names.
	longName := "upbound-example-project-awscompose-bucket-python-with-long-name"
	c := NewFunctionLogCollector(logging.NewNopLogger())
	fns := []pkgv1.Function{testFunction(longName, nil)}

	c.AnnotateFunctions(fns)

	name := fns[0].GetAnnotations()[AnnotationKeyRuntimeNamedContainer]
	if len(name) > 63 {
		t.Errorf("container name %q is %d characters, the DNS label limit is 63", name, len(name))
	}
	if !strings.HasPrefix(name, "crossplane-render-") {
		t.Errorf("container name = %q, want a crossplane-render- prefix", name)
	}
	if c.containers[longName] != name {
		t.Errorf("generated name must be recorded, got %v", c.containers)
	}
}

func TestAnnotateFunctionsUniqueSuffixes(t *testing.T) {
	t.Parallel()

	c1 := NewFunctionLogCollector(logging.NewNopLogger())
	c2 := NewFunctionLogCollector(logging.NewNopLogger())
	fns1 := []pkgv1.Function{testFunction("fn", nil)}
	fns2 := []pkgv1.Function{testFunction("fn", nil)}

	c1.AnnotateFunctions(fns1)
	c2.AnnotateFunctions(fns2)

	if c1.containers["fn"] == c2.containers["fn"] {
		t.Errorf("two collectors must generate distinct container names, both got %q", c1.containers["fn"])
	}
}

// fakeDockerLogsClient returns canned multiplexed log streams by container
// name.
type fakeDockerLogsClient struct {
	streams map[string][]byte
	errs    map[string]error
}

func (f *fakeDockerLogsClient) ContainerLogs(_ context.Context, container string, _ client.ContainerLogsOptions) (client.ContainerLogsResult, error) {
	if err := f.errs[container]; err != nil {
		return nil, err
	}
	return io.NopCloser(bytes.NewReader(f.streams[container])), nil
}

func (f *fakeDockerLogsClient) Close() error { return nil }

// muxedStream builds a Docker multiplexed log stream containing the supplied
// stdout and stderr content, as returned by ContainerLogs for containers
// running without a TTY. The moby stdcopy package only ships the reader side,
// so the frames ([8]byte{STREAM_TYPE, 0, 0, 0, SIZE1, SIZE2, SIZE3, SIZE4}
// followed by the payload) are written by hand.
func muxedStream(t *testing.T, stdout, stderr string) []byte {
	t.Helper()

	var buf bytes.Buffer
	frame := func(stream stdcopy.StdType, s string) {
		if s == "" {
			return
		}
		hdr := [8]byte{byte(stream)}
		binary.BigEndian.PutUint32(hdr[4:], uint32(len(s)))
		buf.Write(hdr[:])
		buf.WriteString(s)
	}
	frame(stdcopy.Stdout, stdout)
	frame(stdcopy.Stderr, stderr)
	return buf.Bytes()
}

func TestCollect(t *testing.T) {
	t.Parallel()

	c := NewFunctionLogCollector(logging.NewNopLogger())
	fns := []pkgv1.Function{
		testFunction("fn-a", nil),
		testFunction("fn-b", nil),
		testFunction("fn-empty", nil),
		testFunction("fn-broken", nil),
	}
	c.AnnotateFunctions(fns)

	c.newClient = func() (dockerLogsClient, error) {
		return &fakeDockerLogsClient{
			streams: map[string][]byte{
				c.containers["fn-a"]:     muxedStream(t, "hello from stdout\n", "hello from stderr\n"),
				c.containers["fn-b"]:     muxedStream(t, "", "only stderr\n"),
				c.containers["fn-empty"]: nil,
			},
			errs: map[string]error{
				c.containers["fn-broken"]: errors.New("no such container"),
			},
		}, nil
	}

	c.Collect(context.Background())

	// The multiplexed stream is demuxed; no stream header bytes leak into the
	// collected logs.
	if got, want := c.Logs()["fn-a"], "hello from stdout\nhello from stderr\n"; got != want {
		t.Errorf("collected logs = %q, want %q", got, want)
	}
	if got, want := c.Logs()["fn-b"], "only stderr\n"; got != want {
		t.Errorf("collected logs = %q, want %q", got, want)
	}

	// Containers with no output are omitted, and a failing container doesn't
	// affect the others.
	if diff := cmp.Diff([]string{"fn-a", "fn-b"}, c.FunctionNames()); diff != "" {
		t.Errorf("FunctionNames(): -want, +got:\n%s", diff)
	}
}

func TestCollectClientError(t *testing.T) {
	t.Parallel()

	c := NewFunctionLogCollector(logging.NewNopLogger())
	c.AnnotateFunctions([]pkgv1.Function{testFunction("fn", nil)})
	c.newClient = func() (dockerLogsClient, error) {
		return nil, errors.New("no docker daemon")
	}

	// Collection is best-effort: a client error yields no logs, not a panic.
	c.Collect(context.Background())
	if len(c.Logs()) != 0 {
		t.Errorf("expected no logs, got %v", c.Logs())
	}
}

func TestWriteLogs(t *testing.T) {
	t.Parallel()

	c := NewFunctionLogCollector(logging.NewNopLogger())

	// Nothing collected: nothing written.
	var empty bytes.Buffer
	c.WriteLogs(&empty)
	if empty.Len() != 0 {
		t.Errorf("expected no output, got %q", empty.String())
	}

	c.logs = map[string]string{
		"fn-b": "b logs\n",
		"fn-a": "a logs\n",
	}

	var buf bytes.Buffer
	c.WriteLogs(&buf)
	want := "\n--- Function Logs ---\n\n=== Function: fn-a ===\na logs\n\n=== Function: fn-b ===\nb logs\n\n--- End Function Logs ---\n"
	if diff := cmp.Diff(want, buf.String()); diff != "" {
		t.Errorf("WriteLogs(): -want, +got:\n%s", diff)
	}
}
