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
	"github.com/google/go-cmp/cmp/cmpopts"
	"github.com/moby/moby/api/pkg/stdcopy"
	"github.com/moby/moby/client"

	"github.com/crossplane/crossplane-runtime/v2/pkg/errors"
	"github.com/crossplane/crossplane-runtime/v2/pkg/logging"

	pkgv1 "github.com/crossplane/crossplane/apis/v2/pkg/v1"
)

func testFunction(name string, annotations map[string]string) pkgv1.Function {
	return pkgv1.Function{Name: name, Annotations: annotations}
}

func TestAnnotateFunctions(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		reason      string
		fnName      string
		annotations map[string]string
		wantPrefix  string // a generated container name with this prefix is expected
		wantName    string // this exact container name is expected
		wantSkipped bool   // no container name is expected
	}{
		"DefaultRuntime": {
			reason:     "A function with no runtime annotation runs in the Docker runtime and should get a generated container name.",
			fnName:     "fn-default",
			wantPrefix: "crossplane-render-fn-default-",
		},
		"DockerRuntime": {
			reason:      "A function explicitly annotated with the Docker runtime should get a generated container name.",
			fnName:      "fn-docker",
			annotations: map[string]string{AnnotationKeyRuntime: string(AnnotationValueRuntimeDocker)},
			wantPrefix:  "crossplane-render-fn-docker-",
		},
		"UserProvidedName": {
			reason:      "A container name set by the user should be respected and recorded as-is.",
			fnName:      "fn-named",
			annotations: map[string]string{AnnotationKeyRuntimeNamedContainer: "user-container"},
			wantName:    "user-container",
		},
		"DevelopmentRuntime": {
			reason:      "A function in the Development runtime has no container, so it should not be annotated or recorded.",
			fnName:      "fn-development",
			annotations: map[string]string{AnnotationKeyRuntime: string(AnnotationValueRuntimeDevelopment)},
			wantSkipped: true,
		},
		"InProcessRuntime": {
			reason:      "A function in the InProcess runtime has no container, so it should not be annotated or recorded.",
			fnName:      "fn-in-process",
			annotations: map[string]string{AnnotationKeyRuntime: string(AnnotationValueRuntimeInProcess)},
			wantSkipped: true,
		},
		"LongName": {
			reason:     "The render engine reaches function containers via their name as a Docker DNS hostname, so generated names must stay within the 63-character DNS label limit.",
			fnName:     "upbound-example-project-awscompose-bucket-python-with-long-name",
			wantPrefix: "crossplane-render-",
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			c := NewFunctionLogCollector(logging.NewNopLogger())
			fns := []pkgv1.Function{testFunction(tc.fnName, tc.annotations)}

			c.AnnotateFunctions(fns)

			got := fns[0].GetAnnotations()[AnnotationKeyRuntimeNamedContainer]
			switch {
			case tc.wantSkipped:
				if got != "" {
					t.Errorf("\n%s\nAnnotateFunctions(...): got container name %q, want none", tc.reason, got)
				}
				if diff := cmp.Diff(map[string]string{}, c.containers, cmpopts.EquateEmpty()); diff != "" {
					t.Errorf("\n%s\nAnnotateFunctions(...): recorded containers: -want, +got:\n%s", tc.reason, diff)
				}
				return
			case tc.wantName != "":
				if diff := cmp.Diff(tc.wantName, got); diff != "" {
					t.Errorf("\n%s\nAnnotateFunctions(...): -want, +got:\n%s", tc.reason, diff)
				}
			default:
				if !strings.HasPrefix(got, tc.wantPrefix) {
					t.Errorf("\n%s\nAnnotateFunctions(...): got container name %q, want prefix %q", tc.reason, got, tc.wantPrefix)
				}
				if len(got) > 63 {
					t.Errorf("\n%s\nAnnotateFunctions(...): container name %q is %d characters, the DNS label limit is 63", tc.reason, got, len(got))
				}
			}
			if diff := cmp.Diff(map[string]string{tc.fnName: got}, c.containers); diff != "" {
				t.Errorf("\n%s\nAnnotateFunctions(...): recorded containers: -want, +got:\n%s", tc.reason, diff)
			}
		})
	}

	t.Run("UniqueNames", func(t *testing.T) {
		t.Parallel()

		// Generated names must be unique across the functions of one
		// collector and across collectors, so concurrent renders of the same
		// project can't collide.
		c1 := NewFunctionLogCollector(logging.NewNopLogger())
		c2 := NewFunctionLogCollector(logging.NewNopLogger())
		fns := []pkgv1.Function{testFunction("fn", nil), testFunction("fn-two", nil)}

		c1.AnnotateFunctions(fns)
		c2.AnnotateFunctions([]pkgv1.Function{testFunction("fn", nil)})

		names := map[string]bool{
			c1.containers["fn"]:     true,
			c1.containers["fn-two"]: true,
			c2.containers["fn"]:     true,
		}
		if len(names) != 3 {
			t.Errorf("\nGenerated container names must be unique within and across collectors.\nAnnotateFunctions(...): got %v", names)
		}
	})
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

	type streams struct{ stdout, stderr string }

	cases := map[string]struct {
		reason    string
		fns       []string
		streams   map[string]streams // canned container output, by function name
		errs      map[string]error   // canned per-container errors, by function name
		clientErr error
		wantLogs  map[string]string
		wantNames []string
	}{
		"DemuxesStreams": {
			reason: "The multiplexed stream should be demuxed with no header bytes leaking, containers with no output should be omitted, and a failing container should not affect the others.",
			fns:    []string{"fn-a", "fn-b", "fn-empty", "fn-broken"},
			streams: map[string]streams{
				"fn-a":     {stdout: "hello from stdout\n", stderr: "hello from stderr\n"},
				"fn-b":     {stderr: "only stderr\n"},
				"fn-empty": {},
			},
			errs: map[string]error{"fn-broken": errors.New("no such container")},
			wantLogs: map[string]string{
				"fn-a": "hello from stdout\nhello from stderr\n",
				"fn-b": "only stderr\n",
			},
			wantNames: []string{"fn-a", "fn-b"},
		},
		"ClientError": {
			reason:    "Collection is best-effort: failing to create a Docker client should yield no logs, not an error.",
			fns:       []string{"fn"},
			clientErr: errors.New("no docker daemon"),
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			c := NewFunctionLogCollector(logging.NewNopLogger())
			fns := make([]pkgv1.Function, 0, len(tc.fns))
			for _, n := range tc.fns {
				fns = append(fns, testFunction(n, nil))
			}
			c.AnnotateFunctions(fns)

			c.newClient = func() (dockerLogsClient, error) {
				if tc.clientErr != nil {
					return nil, tc.clientErr
				}
				streams := make(map[string][]byte, len(tc.streams))
				for fn, s := range tc.streams {
					streams[c.containers[fn]] = muxedStream(t, s.stdout, s.stderr)
				}
				errs := make(map[string]error, len(tc.errs))
				for fn, err := range tc.errs {
					errs[c.containers[fn]] = err
				}
				return &fakeDockerLogsClient{streams: streams, errs: errs}, nil
			}

			c.Collect(t.Context())

			if diff := cmp.Diff(tc.wantLogs, c.Logs(), cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("\n%s\nCollect(...): Logs(): -want, +got:\n%s", tc.reason, diff)
			}
			if diff := cmp.Diff(tc.wantNames, c.FunctionNames(), cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("\n%s\nCollect(...): FunctionNames(): -want, +got:\n%s", tc.reason, diff)
			}
		})
	}
}

func TestWriteLogs(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		reason string
		logs   map[string]string
		want   string
	}{
		"NoLogs": {
			reason: "A collector with nothing collected should write nothing, so a clean render stays clean.",
			want:   "",
		},
		"SortedByFunction": {
			reason: "Collected logs should be framed per function and ordered by function name.",
			logs:   map[string]string{"fn-b": "b logs\n", "fn-a": "a logs\n"},
			want:   "\n--- Function Logs ---\n\n=== Function: fn-a ===\na logs\n\n=== Function: fn-b ===\nb logs\n\n--- End Function Logs ---\n",
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			c := NewFunctionLogCollector(logging.NewNopLogger())
			if tc.logs != nil {
				c.logs = tc.logs
			}

			var buf bytes.Buffer
			c.WriteLogs(&buf)

			if diff := cmp.Diff(tc.want, buf.String()); diff != "" {
				t.Errorf("\n%s\nWriteLogs(...): -want, +got:\n%s", tc.reason, diff)
			}
		})
	}
}
