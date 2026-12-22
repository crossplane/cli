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
	"context"
	"os"
	"runtime"
	"strings"
	"time"

	"github.com/moby/moby/client"
	"google.golang.org/protobuf/proto"

	"github.com/crossplane/crossplane-runtime/v2/pkg/errors"
	"github.com/crossplane/crossplane-runtime/v2/pkg/logging"

	pkgv1 "github.com/crossplane/crossplane/apis/v2/pkg/v1"

	"github.com/crossplane/cli/v2/internal/docker"
	renderv1alpha1 "github.com/crossplane/cli/v2/proto/render/v1alpha1"
)

// containerRunner is the subset of internal/docker the engine depends on.
type containerRunner interface {
	Run(ctx context.Context, img string, opts ...docker.RunContainerOption) ([]byte, []byte, error)
}

// realContainerRunner adapts docker.RunContainer to the containerRunner
// interface so dockerRenderEngine can hold the seam by interface rather than
// function pointer.
type realContainerRunner struct{}

// Run delegates to docker.RunContainer.
func (realContainerRunner) Run(ctx context.Context, img string, opts ...docker.RunContainerOption) ([]byte, []byte, error) {
	return docker.RunContainer(ctx, img, opts...)
}

// networkRemoveTimeout bounds how long Setup's cleanup waits to remove the
// temporary render network.
const networkRemoveTimeout = 30 * time.Second

// dockerRenderEngine executes crossplane internal render in a Docker container.
type dockerRenderEngine struct {
	// image is the Crossplane Docker image reference.
	image string
	// network is the Docker network to connect the container to.
	network string
	// session is the render session ID applied to the containers and network
	// this engine creates. When empty, the per-process session ID is used.
	session string
	// flags are extra flags for crossplane internal render.
	flags []string

	log logging.Logger

	// runner runs the render container. Production callers leave it nil and
	// Render falls through to realContainerRunner{}. Tests substitute a
	// mockContainerRunner to exercise the engine's failure-mode handling
	// (exit-3 partial output, *docker.ContainerExitError vs non-exit errors)
	// without a real Docker daemon.
	runner containerRunner

	// networks creates and removes the temporary Docker network Setup owns.
	// When nil, Setup builds a client from the environment, only when it
	// needs to create a network. A Session sets it from WithDockerClient.
	networks networkClient

	// dockerClient, when set, is the Docker client the render container is
	// run through, and the daemon CheckContextSupport checks, instead of the
	// environment's. A Session sets it, and networks, from WithDockerClient.
	dockerClient client.APIClient
}

func (e *dockerRenderEngine) CheckContextSupport() error {
	if runtime.GOOS == "windows" {
		return errors.New("context handling via --context-values/--context-files/--include-context is not supported on Windows")
	}
	host := os.Getenv("DOCKER_HOST")
	if e.dockerClient != nil {
		host = e.dockerClient.DaemonHost()
	}
	if host != "" && !strings.HasPrefix(host, "unix://") {
		return errors.New("context handling via --context-values/--context-files/--include-context requires a local Docker daemon or Crossplane controller binary")
	}

	return nil
}

// Version runs the Crossplane image with --version and returns its output.
func (e *dockerRenderEngine) Version(ctx context.Context) (string, error) {
	opts := []docker.RunContainerOption{
		docker.RunWithCommand([]string{"--version"}),
		docker.RunWithLabels(managedLabels(e.session)),
	}
	if e.dockerClient != nil {
		opts = append(opts, docker.RunWithClient(e.dockerClient))
	}

	runner := e.runner
	if runner == nil {
		runner = realContainerRunner{}
	}

	stdout, stderr, err := runner.Run(ctx, e.image, opts...)
	if err != nil {
		return "", errors.Wrapf(err, "cannot get crossplane version from image %q with output: %s", e.image, stderr)
	}

	return strings.TrimSpace(string(stdout)), nil
}

// Setup wires the supplied functions into the Docker network the render
// container joins. On the first call with an unset e.network, it creates a
// temporary network, records its name, annotates fns to join it, and returns
// a cleanup that removes the network. On any subsequent call — or on the
// first call when e.network was already set via --crossplane-docker-network —
// it only annotates fns with the existing network and returns a no-op
// cleanup, leaving network ownership to whoever created it. fns whose
// runtime-docker-network annotation is already set are left untouched.
func (e *dockerRenderEngine) Setup(ctx context.Context, fns []pkgv1.Function) (func(), error) {
	injectSessionAnnotation(fns, e.session)

	if e.network != "" {
		// Either the user pre-configured the network via the --crossplane-docker-network flag
		// (we don't own it), or a prior Setup call on this engine already created one (the
		// real cleanup belongs to that first call). In both cases we still need to annotate
		// the supplied fns so their containers join the network — injectNetworkAnnotation
		// won't overwrite an annotation a fn already carries.
		injectNetworkAnnotation(fns, e.network)
		return func() {}, nil
	}

	cli := e.networks
	if cli == nil {
		c, err := newNetworkClient()
		if err != nil {
			return func() {}, errors.Wrap(err, "cannot create Docker network for rendering")
		}
		cli = c
	}

	networkID, networkName, err := createRenderNetwork(ctx, cli, e.session)
	if err != nil {
		return func() {}, errors.Wrap(err, "cannot create Docker network for rendering")
	}
	e.network = networkName

	injectNetworkAnnotation(fns, networkName)

	cleanup := func() {
		// Derive from ctx without its cancellation: cleanup typically runs after
		// the caller's context is done, but must still be bounded so removal
		// can't hang forever.
		rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), networkRemoveTimeout)
		defer cancel()
		if err := removeRenderNetwork(rctx, cli, networkID); err != nil {
			// The cleanup signature can't return the error, so log it rather than
			// silently leaking the network (e.g. a container is still attached).
			e.log.Info("Cannot remove Docker network used for rendering", "network", networkName, "id", networkID, "error", err)
		}
	}

	return cleanup, nil
}

// Render marshals the request, runs it through a Docker container, and returns
// the response.
//
// Stderr from the container is captured (via docker.RunContainer's stderr
// return) and surfaced in returned errors so callers can inspect fatal
// pipeline messages programmatically. When the container exits with
// ExitCodePipelineFatal (a pipeline step returned SEVERITY_FATAL) and stdout
// carries a partial RenderResponse, Render parses it and returns both the
// partial response AND a non-nil error containing stderr — letting callers
// recover the partial output (e.g. RequiredResources) and iterate.
func (e *dockerRenderEngine) Render(ctx context.Context, req *renderv1alpha1.RenderRequest) (*renderv1alpha1.RenderResponse, error) {
	// Update any localhost function addresses if needed, on a copy: the
	// caller's request may be rendering concurrently.
	req = proto.CloneOf(req)
	if cinput := req.GetComposite(); cinput != nil {
		cinput.Functions = RewriteAddressesForDocker(cinput.GetFunctions())
	}
	if oinput := req.GetOperation(); oinput != nil {
		oinput.Functions = RewriteAddressesForDocker(oinput.GetFunctions())
	}

	data, err := proto.Marshal(req)
	if err != nil {
		return nil, errors.Wrap(err, "cannot marshal render request")
	}

	opts := []docker.RunContainerOption{
		docker.RunWithCommand(append([]string{"internal", "render"}, e.flags...)),
		docker.RunWithStdin(data),
		// Let the container access any functions running in development mode on
		// the host.
		docker.RunWithExtraHosts([]string{"host.docker.internal:host-gateway"}),
		docker.RunWithLabels(managedLabels(e.session)),
	}
	if e.network != "" {
		opts = append(opts, docker.RunWithNetworkName(e.network))
	}
	if e.dockerClient != nil {
		opts = append(opts, docker.RunWithClient(e.dockerClient))
	}

	e.log.Debug("Running crossplane internal render in Docker", "image", e.image, "network", e.network)

	runner := e.runner
	if runner == nil {
		runner = realContainerRunner{}
	}

	stdout, stderr, err := runner.Run(ctx, e.image, opts...)
	if err != nil {
		var exitErr *docker.ContainerExitError
		if errors.As(err, &exitErr) && exitErr.ExitCode == ExitCodePipelineFatal && len(stdout) > 0 {
			// Pipeline-fatal with partial output. Parse the partial response
			// and return both it and the stderr-bearing error.
			rsp := &renderv1alpha1.RenderResponse{}
			if uerr := proto.Unmarshal(stdout, rsp); uerr != nil {
				return nil, errors.Wrapf(uerr, "cannot unmarshal partial render response after pipeline fatal: %s", exitErr.Stderr)
			}
			return rsp, errors.Errorf("crossplane internal render in Docker: pipeline returned fatal: %s", exitErr.Stderr)
		}
		return nil, classifyRenderError(errors.Wrapf(err, "crossplane internal render in Docker returned error with output: %s", stderr), stderr)
	}

	rsp := &renderv1alpha1.RenderResponse{}
	if err := proto.Unmarshal(stdout, rsp); err != nil {
		return nil, errors.Wrap(err, "cannot unmarshal render response")
	}

	return rsp, nil
}
