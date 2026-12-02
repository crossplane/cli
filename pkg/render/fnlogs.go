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
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"sort"
	"strings"
	"time"

	"github.com/moby/moby/api/pkg/stdcopy"
	"github.com/moby/moby/client"

	"github.com/crossplane/crossplane-runtime/v2/pkg/logging"

	pkgv1 "github.com/crossplane/crossplane/apis/v2/pkg/v1"
)

// dockerLogsClient is the subset of the Docker client the collector needs.
type dockerLogsClient interface {
	ContainerLogs(ctx context.Context, container string, options client.ContainerLogsOptions) (client.ContainerLogsResult, error)
	Close() error
}

// FunctionLogCollector collects stdout/stderr logs from Function containers
// started by the Docker runtime during a single render. It works by naming
// each Function's container deterministically (via the upstream
// render.crossplane.io/runtime-docker-name annotation) before the runtimes
// start, then reading each container's logs once after rendering completes,
// before the runtimes are stopped and their containers removed.
//
// A collector is single-use and not safe for concurrent use: call
// AnnotateFunctions once before the function runtimes start, Collect once
// after rendering, then read Logs.
type FunctionLogCollector struct {
	log        logging.Logger
	since      time.Time
	newClient  func() (dockerLogsClient, error)
	containers map[string]string // function name -> container name
	logs       map[string]string // function name -> collected logs
}

// NewFunctionLogCollector returns a collector that captures Function container
// logs emitted after its creation time.
func NewFunctionLogCollector(log logging.Logger) *FunctionLogCollector {
	return &FunctionLogCollector{
		log:   log,
		since: time.Now(),
		newClient: func() (dockerLogsClient, error) {
			return client.New(client.FromEnv)
		},
		containers: make(map[string]string),
		logs:       make(map[string]string),
	}
}

// AnnotateFunctions gives each Function that will run in the Docker runtime a
// unique container name so its logs can be collected later. Functions using
// other runtimes (Development, InProcess) are skipped. A container name
// already set by the user is respected and recorded as-is.
func (c *FunctionLogCollector) AnnotateFunctions(fns []pkgv1.Function) {
	for i := range fns {
		annotations := fns[i].GetAnnotations()

		if rt := RuntimeType(annotations[AnnotationKeyRuntime]); rt != AnnotationValueRuntimeDocker && rt != "" {
			continue
		}

		if name := annotations[AnnotationKeyRuntimeNamedContainer]; name != "" {
			c.containers[fns[i].GetName()] = name
			continue
		}

		name := containerName(fns[i].GetName())
		if annotations == nil {
			annotations = make(map[string]string)
		}
		annotations[AnnotationKeyRuntimeNamedContainer] = name
		fns[i].SetAnnotations(annotations)
		c.containers[fns[i].GetName()] = name
	}
}

// Collect reads the logs of every annotated container. It must be called
// after rendering completes but before the function runtimes are stopped,
// since the Docker runtime removes containers on stop by default. Collection
// is best-effort: failures are logged at debug level and never fail a render.
func (c *FunctionLogCollector) Collect(ctx context.Context) {
	if len(c.containers) == 0 {
		return
	}

	cli, err := c.newClient()
	if err != nil {
		c.log.Debug("Cannot create Docker client to collect function logs", "error", err)
		return
	}
	defer cli.Close() //nolint:errcheck // Best-effort cleanup.

	for fnName, containerName := range c.containers {
		rc, err := cli.ContainerLogs(ctx, containerName, client.ContainerLogsOptions{
			ShowStdout: true,
			ShowStderr: true,
			// Bound the output to this render in case the user configured a
			// named container that is reused across runs.
			Since: c.since.Format(time.RFC3339Nano),
		})
		if err != nil {
			c.log.Debug("Cannot collect logs for function", "function", fnName, "container", containerName, "error", err)
			continue
		}

		// Function containers run without a TTY, so the log stream is
		// multiplexed and must be demuxed to avoid stream header bytes
		// corrupting the output.
		var buf bytes.Buffer
		if _, err := stdcopy.StdCopy(&buf, &buf, rc); err != nil {
			c.log.Debug("Cannot read logs for function", "function", fnName, "container", containerName, "error", err)
		}
		_ = rc.Close()

		if buf.Len() > 0 {
			c.logs[fnName] = buf.String()
		}
	}
}

// Logs returns the collected logs keyed by function name. Functions that
// produced no output are omitted.
func (c *FunctionLogCollector) Logs() map[string]string {
	return c.logs
}

// FunctionNames returns the names of functions with collected logs, sorted
// for deterministic output.
func (c *FunctionLogCollector) FunctionNames() []string {
	names := make([]string, 0, len(c.logs))
	for name := range c.logs {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// WriteLogs writes the collected logs to w in a human-readable format. It
// writes nothing if no logs were collected.
func (c *FunctionLogCollector) WriteLogs(w io.Writer) {
	if len(c.logs) == 0 {
		return
	}

	_, _ = fmt.Fprintf(w, "\n--- Function Logs ---\n")
	for _, name := range c.FunctionNames() {
		_, _ = fmt.Fprintf(w, "\n=== Function: %s ===\n%s", name, c.logs[name])
	}
	_, _ = fmt.Fprintf(w, "\n--- End Function Logs ---\n")
}

// containerName builds a unique Docker container name for a function. The
// render engine reaches function containers via their container name as a
// Docker DNS hostname, so the name must be a valid DNS label of at most 63
// characters.
func containerName(fnName string) string {
	const suffixLen = 9 // dash plus 8 hex characters
	base := "crossplane-render-" + fnName
	if len(base) > 63-suffixLen {
		base = base[:63-suffixLen]
	}
	return strings.TrimRight(base, "-") + "-" + randomSuffix()
}

func randomSuffix() string {
	b := make([]byte, 4)
	if _, err := rand.Read(b); err != nil {
		// crypto/rand read failures are effectively impossible; fall back to
		// a fixed suffix rather than propagating an error.
		return "00000000"
	}
	return hex.EncodeToString(b)
}
