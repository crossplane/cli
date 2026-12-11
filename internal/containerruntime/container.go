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

package containerruntime

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/netip"
	"regexp"
	"strings"
	"syscall"
	"time"

	"github.com/containerd/errdefs"
	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/google/go-containerregistry/pkg/name"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/jsonstream"
	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/client"
	"k8s.io/apimachinery/pkg/util/wait"

	"github.com/crossplane/crossplane-runtime/v2/pkg/errors"
	"github.com/crossplane/crossplane-runtime/v2/pkg/logging"

	"github.com/crossplane/cli/v2/internal/async"
)

// A Container runs one package image as a local Docker container serving a
// gRPC API on Port.
type Container struct {
	// Image to run.
	Image string

	// Name of the container. When set, an existing container with this name
	// is reused (and restarted if needed) instead of creating a new one,
	// subject to Domain. Empty means Docker assigns a random name and nothing
	// is reused.
	Name string

	// Domain is the annotation domain of Labels, e.g. DomainRender. When set
	// with Name, Start reuses an existing container only when its labels say
	// that's safe, and refuses one that another run will stop or remove; a
	// run never stops or removes a container an earlier run labelled to keep
	// longer. find has the full rules. Empty means any container with Name
	// is reused.
	Domain string

	// Cmd is the command the container runs, e.g. a server subcommand and
	// its flags.
	Cmd []string

	// Port is the TCP port the server binds inside the container.
	Port int

	// Env is the list of environment variables to set for the container.
	Env []string

	// Labels are applied at creation time. A pre-existing named container
	// that is reused is not relabeled, since Docker can't change labels on
	// an existing container.
	Labels map[string]string

	// BindAddress is the host address Docker publishes Port to. Use 0.0.0.0
	// to publish to all host interfaces for remote Docker access.
	BindAddress string

	// Target is the host address to use when connecting to the container.
	// If empty, it defaults to the published HostIP from Docker inspect.
	// When published on 0.0.0.0, set this explicitly (e.g. the remote
	// Docker host).
	Target string

	// Network is the Docker network to connect the container to. When empty
	// (the default), the container uses the default Docker network and is
	// reached via host port bindings. When set, the container joins the
	// specified network and is reached via its Docker hostname on Port.
	Network string

	// PullPolicy controls how the image is pulled. Empty means PullDefault.
	PullPolicy PullPolicy

	// Keychain to use for pulling images from private registries. Nil means
	// the default keychain.
	Keychain authn.Keychain

	// Log is the logger for this container's lifecycle. Nil means no logs.
	Log logging.Logger

	// Client manages the container. Production callers leave it nil and
	// Start builds a real client from the environment. Tests substitute a
	// fake to exercise container lifecycle and cleanup handling without a
	// real Docker daemon.
	Client Client

	// Events receives progress events for the container's long-running steps,
	// today only the image pull, which happens exactly when the daemon does
	// not already have the image. Nil means no events are sent.
	Events async.EventChannel
}

// Client is the subset of the Docker client a Container uses to pull its
// image and manage its container.
type Client interface {
	PullClient
	CleanupClient
	ContainerInspect(ctx context.Context, containerID string, options client.ContainerInspectOptions) (client.ContainerInspectResult, error)
	ContainerCreate(ctx context.Context, options client.ContainerCreateOptions) (client.ContainerCreateResult, error)
	ContainerStart(ctx context.Context, containerID string, options client.ContainerStartOptions) (client.ContainerStartResult, error)
}

// CleanupClient is the subset of the Docker client a Run uses to clean up a
// container.
type CleanupClient interface {
	ContainerStop(ctx context.Context, containerID string, options client.ContainerStopOptions) (client.ContainerStopResult, error)
	ContainerRemove(ctx context.Context, containerID string, options client.ContainerRemoveOptions) (client.ContainerRemoveResult, error)
}

// PullClient is the subset of the Docker client PullImage uses.
type PullClient interface {
	ImagePull(ctx context.Context, ref string, options client.ImagePullOptions) (client.ImagePullResponse, error)
}

var _ Client = (*client.Client)(nil)

// Running is a handle to a started container.
type Running struct {
	// Addr is the host:port address the container's server is reachable on.
	Addr string

	// ID of the container.
	ID string

	// Reused reports whether Start found an existing container by name
	// rather than creating a new one.
	Reused bool

	// keep is the cleanup policy of the container Start reused, when Stop
	// must keep it at least that long: Orphan for a running container another
	// run keeps, or the label of a stopped container Start took over. Empty
	// means Stop applies the policy it's given.
	keep Cleanup

	// startedAt is when the container last started, as Start found it. A
	// later start means another run took the container over.
	startedAt string

	cli Client
	log logging.Logger
}

// Start ensures the container is running and returns a handle carrying the
// address to reach it on and its cleanup lifecycle.
func (c *Container) Start(ctx context.Context) (*Running, error) {
	cli := c.Client
	if cli == nil {
		mc, err := client.New(client.FromEnv)
		if err != nil {
			return nil, errors.Wrap(err, "cannot create Docker client using environment variables")
		}
		cli = mc
	}
	if c.Log == nil {
		c.Log = logging.NewNopLogger()
	}
	if c.Keychain == nil {
		c.Keychain = authn.DefaultKeychain
	}
	if c.PullPolicy == "" {
		c.PullPolicy = PullDefault
	}

	// Try to find an existing container with the supplied container name.
	containerID, keep, err := c.find(ctx, cli, false)
	if err != nil {
		return nil, err
	}
	reused := containerID != ""

	// Create new container if not found.
	if containerID == "" {
		containerID, err = c.create(ctx, cli)
		if err != nil && c.Domain != "" && c.Name != "" && errdefs.IsConflict(err) {
			// Another run created a container with this name since find
			// looked. Judge it by the same rules, so a near-simultaneous
			// run gets the reason it can't share it, not Docker's conflict.
			// It may not have started yet, so judge it as running.
			var cerr error
			containerID, keep, cerr = c.find(ctx, cli, true)
			switch {
			case cerr != nil:
				return nil, cerr
			case containerID != "":
				reused, err = true, nil
			}
		}
		if err != nil {
			return nil, err
		}
	}

	addr, startedAt, err := c.start(ctx, cli, containerID)
	if err != nil {
		return nil, err
	}

	return &Running{Addr: addr, ID: containerID, Reused: reused, keep: keep, startedAt: startedAt, cli: cli, log: c.Log}, nil
}

// Stop finishes the container according to the cleanup policy: Orphan leaves
// it running, Stop stops it with the grace period, and Remove stops it and
// then force removes it even if the graceful stop fails. When Start reused a
// container whose cleanup policy keeps it longer than cleanup, that policy
// applies instead. A container that has started again since Start, because
// another run found it stopped and took it over, is left to that run.
func (r *Running) Stop(ctx context.Context, cleanup Cleanup) error {
	grace := int(StopGracePeriod / time.Second)
	stopOpts := client.ContainerStopOptions{Timeout: &grace}

	if r.keep != "" && retention(r.keep) > retention(cleanup) {
		r.log.Debug("Applying the reused Docker container's cleanup policy, because it keeps the container longer than this run's", "container", r.ID, "cleanup", r.keep, "run-cleanup", cleanup)
		cleanup = r.keep
	}

	if cleanup == CleanupStop || cleanup == CleanupRemove {
		res, err := inspectContainer(ctx, r.cli, r.ID)
		switch {
		case errdefs.IsNotFound(err):
			return nil
		case err != nil:
			return errors.Wrap(err, "cannot inspect Docker container")
		case startedAt(res.Container.State) != r.startedAt:
			r.log.Debug("Leaving Docker container another run started again after this one", "container", r.ID, "cleanup", cleanup)
			return nil
		}
	}

	// Two handles can share one container, e.g. two Functions with one name,
	// so the other may have removed it already, or still be removing it: a
	// forced removal conflicts only with one in progress. That handle reports
	// its own failure.
	switch cleanup {
	case CleanupOrphan:
		return nil
	case CleanupStop:
		if err := stopContainer(ctx, r.cli, r.ID, stopOpts); err != nil && !errdefs.IsNotFound(err) {
			return errors.Wrap(err, "cannot stop Docker container")
		}
	case CleanupRemove:
		// Give the container a chance to exit gracefully, then force remove
		// it whether or not the stop succeeded, so a container that's slow
		// to exit on SIGTERM can't cause removal to be skipped. A stop
		// failure only matters if removal fails too.
		var stopErr error
		if err := stopContainer(ctx, r.cli, r.ID, stopOpts); err != nil {
			stopErr = errors.Wrap(err, "cannot stop Docker container")
		}
		if err := removeContainer(ctx, r.cli, r.ID); err != nil && !errdefs.IsNotFound(err) && !errdefs.IsConflict(err) {
			return errors.Join(errors.Wrap(err, "cannot remove Docker container"), stopErr)
		}
	}

	return nil
}

// retention ranks how long a cleanup policy keeps a container: Remove
// shortest, then Stop, then any other, which includes the kept ones (see
// keeps).
func retention(cl Cleanup) int {
	if cl == CleanupRemove {
		return 0
	}

	if cl == CleanupStop {
		return 1
	}

	return 2
}

// find returns the ID of the container named Name that Start may reuse, or
// "" if there is none, and the policy Stop must keep it at least as long as
// (see Running.keep). raced judges a container that isn't running as if it
// were, because another run created it a moment ago.
//
// With a Domain, a container is reused only when it is stopped, it has no
// <Domain>/cleanup label, it's running with a kept policy (Orphan, or one
// this version doesn't know, and Running.Stop then always leaves it
// running), or it's running with this container's <Domain>/session. A
// container another session runs under the Stop or Remove policy is
// refused, since that session stops or removes it when it exits. A stopped
// container is restarted and taken over, and Running.Stop then applies
// whichever of its <Domain>/cleanup label and the policy Stop is given
// keeps it longer (Orphan, then Stop, then Remove), so a run never stops or
// removes a container an earlier run labelled to keep longer. A name
// conflict at create applies the same rules to the container that won the
// name, judging it as running even if it hasn't started yet.
//
// Docker labels can't change, so a taken-over container keeps its creator's
// labels: a later run that's refused it names the creator's session, not
// the run that now owns it, and a container labelled Stop or Remove that a
// taken-over Orphan run left running is refused to other sessions until
// it's removed by hand. A stopped container is taken over even if the run
// that created it is still running, but that run's Running.Stop then finds
// it started again and leaves it. If the run that took it over is killed,
// later runs don't reclaim it, since it carries the creator's session. Two runs that
// take over the same stopped container at once both treat it as theirs. A
// running container with no <Domain>/cleanup label (an older CLI's) is
// reused, and Running.Stop treats it per the policy Stop is given.
func (c *Container) find(ctx context.Context, cli Client, raced bool) (string, Cleanup, error) {
	if c.Name == "" {
		return "", "", nil
	}

	inspect, err := cli.ContainerInspect(ctx, c.Name, client.ContainerInspectOptions{})
	if err != nil {
		if errdefs.IsNotFound(err) {
			return "", "", nil // Container doesn't exist, but that's not an error
		}
		return "", "", errors.Wrapf(err, "cannot inspect Docker container %q", c.Name)
	}
	found := inspect.Container
	if c.Domain == "" {
		return found.ID, "", nil
	}

	var labels map[string]string
	if found.Config != nil {
		labels = found.Config.Labels
	}
	if !raced && (found.State == nil || !found.State.Running) {
		// Stopped: restart it and take it over, keeping it at least as long
		// as its label asks. Docker can't relabel it.
		return found.ID, Cleanup(labels[c.Domain+labelSuffixCleanup]), nil
	}
	session := labels[c.Domain+labelSuffixSession]
	switch cl := Cleanup(labels[c.Domain+labelSuffixCleanup]); {
	case cl == "":
		// Created before render recorded cleanup policies: reuse it, as
		// before.
		return found.ID, "", nil
	case keeps(cl):
		// Kept by the run that created it, or by a policy this version
		// doesn't know: share it, never stop or remove it.
		return found.ID, CleanupOrphan, nil
	default:
		// Stop or Remove.
		if session == c.Labels[c.Domain+labelSuffixSession] {
			// This run's own, e.g. two Functions with one name.
			return found.ID, "", nil
		}
		// Only render's Functions choose their container's name. Simulate
		// names only Orphan diff servers, so it meets this only for a
		// container an older CLI or a crashed run left.
		hint := ""
		if c.Domain == DomainRender {
			hint = fmt.Sprintf("To share it between runs, set the %s/runtime-docker-cleanup annotation to %q on the Functions that name it, or drop the %s/runtime-docker-name annotation. ",
				c.Domain, CleanupOrphan, c.Domain)
		}
		return "", "", errors.Errorf("Docker container %q is in use by another run (session %q), which will %s it when it exits (cleanup policy %q). "+
			"%sIf it is left over from a crashed run or an older CLI, remove it with: docker rm -f %s",
			c.Name, session, strings.ToLower(string(cl)), cl, hint, c.Name)
	}
}

func (c *Container) create(ctx context.Context, cli Client) (string, error) {
	c.Log.Debug("Starting Docker container runtime setup", "image", c.Image)

	// Let Docker automatically allocate an available port on the bind address.
	// This avoids race conditions and works reliably with Docker daemons.
	port := network.MustParsePort(fmt.Sprintf("%d/tcp", c.Port))

	cfg := &container.Config{
		Image:        c.Image,
		Cmd:          c.Cmd,
		ExposedPorts: network.PortSet{port: struct{}{}},
		Env:          c.Env,
		Labels:       c.Labels,
	}
	hcfg := &container.HostConfig{}
	var ncfg *network.NetworkingConfig

	if c.Network != "" {
		// When a Docker network is specified, the container joins that
		// network and is reached via its Docker hostname on the container
		// port. No host port bindings are needed.
		ncfg = &network.NetworkingConfig{
			EndpointsConfig: map[string]*network.EndpointSettings{
				c.Network: {},
			},
		}
		c.Log.Debug("Connecting container to Docker network", "network", c.Network)
	} else {
		// PortBinding.HostIP is a netip.Addr in the Moby API types, where it
		// was a string; reject a malformed bind address here rather than
		// letting it reach the daemon as a zero value.
		bindAddr, err := netip.ParseAddr(c.BindAddress)
		if err != nil {
			return "", errors.Wrapf(err, "invalid bind address %q", c.BindAddress)
		}
		hcfg.PortBindings = network.PortMap{
			port: []network.PortBinding{{
				HostIP:   bindAddr,
				HostPort: "0", // "0" => engine allocates an ephemeral port
			}},
		}
	}

	options, err := c.getPullOptions()
	if err != nil {
		// We can continue to pull an image if we don't have the PullOptions with RegistryAuth
		// as long as the image is from a public registry. Therefore, we log the error message and continue.
		c.Log.Info("Cannot get pull options", "image", c.Image, "err", err)
	}

	if c.PullPolicy == PullAlways {
		c.Log.Debug("Pulling image with pullPolicy: Always", "image", c.Image)

		if err := c.pullImage(ctx, cli, options); err != nil {
			return "", err
		}
	}

	c.Log.Debug("Creating Docker container", "image", c.Image, "name", c.Name, "network", c.Network)

	rsp, err := cli.ContainerCreate(ctx, client.ContainerCreateOptions{
		Config:           cfg,
		HostConfig:       hcfg,
		NetworkingConfig: ncfg,
		Name:             c.Name,
	})
	if err != nil {
		// TODO: If Docker ever exposes a structured way to distinguish
		// network-not-found from image-not-found (e.g. via errdefs or a typed
		// error), handle the network case here to avoid an unnecessary image
		// pull attempt. For now, both surface as errdefs.IsNotFound and
		// string-matching on the daemon message is too fragile.
		if !errdefs.IsNotFound(err) {
			// Non-image-not-found error: could be network misconfiguration,
			// daemon permissions, etc.
			if c.Network != "" {
				return "", errors.Wrapf(err, "cannot create Docker container for image %q on network %q; verify the network exists and is accessible by the Docker daemon", c.Image, c.Network)
			}
			return "", errors.Wrapf(err, "cannot create Docker container for image %q", c.Image)
		}
		if c.PullPolicy == PullNever {
			// Image not found and we're not allowed to pull it.
			return "", errors.Wrapf(err, "cannot create Docker container: image %q not found and pull policy is %q", c.Image, c.PullPolicy)
		}

		// The image was not found, but we're allowed to pull it.
		c.Log.Debug("Image not found, pulling", "image", c.Image)

		if err := c.pullImage(ctx, cli, options); err != nil {
			return "", err
		}

		rsp, err = cli.ContainerCreate(ctx, client.ContainerCreateOptions{
			Config:           cfg,
			HostConfig:       hcfg,
			NetworkingConfig: ncfg,
			Name:             c.Name,
		})
		if err != nil {
			if c.Network != "" {
				return "", errors.Wrapf(err, "cannot create Docker container for image %q on network %q; verify the network exists and is accessible by the Docker daemon", c.Image, c.Network)
			}
			return "", errors.Wrapf(err, "cannot create Docker container for image %q", c.Image)
		}
	}

	return rsp.ID, nil
}

// pullImage pulls the container's image, reporting the pull on the Events
// channel so callers can show it as its own step: it is the dominant cost of
// a cold start, and it only happens at all when the daemon does not have the
// image yet.
func (c *Container) pullImage(ctx context.Context, cli Client, options client.ImagePullOptions) error {
	desc := "Pulling image " + c.Image
	c.Events.SendEvent(desc, async.EventStatusStarted)
	if err := PullImage(ctx, cli, c.Image, options); err != nil {
		c.Events.SendEvent(desc, async.EventStatusFailure)
		return errors.Wrapf(err, "cannot pull Docker image %q", c.Image)
	}
	c.Events.SendEvent(desc, async.EventStatusSuccess)
	return nil
}

// start ensures the container is running and returns its address and when
// it last started.
func (c *Container) start(ctx context.Context, cli Client, containerID string) (string, string, error) {
	// Start the container (idempotent - safe to call on running containers)
	if _, err := cli.ContainerStart(ctx, containerID, client.ContainerStartOptions{}); err != nil {
		return "", "", errors.Wrap(err, "cannot start Docker container")
	}

	// When using a Docker network, containers are resolvable by name within
	// the network. Inspect the container to validate it is attached to the
	// specified network and to get its DNS-resolvable name (Docker's embedded
	// DNS resolves container names and hostnames, but not container IDs).
	if c.Network != "" {
		inspect, err := cli.ContainerInspect(ctx, containerID, client.ContainerInspectOptions{})
		if err != nil {
			return "", "", errors.Wrap(err, "cannot inspect Docker container")
		}
		if _, ok := inspect.Container.NetworkSettings.Networks[c.Network]; !ok {
			return "", "", errors.Errorf("container %q is not connected to Docker network %q; verify the network exists and the container is attached to it", strings.TrimPrefix(inspect.Container.Name, "/"), c.Network)
		}
		hostname := strings.TrimPrefix(inspect.Container.Name, "/")
		if hostname == "" {
			return "", "", errors.Errorf("cannot determine hostname for container %q on network %q", containerID, c.Network)
		}
		addr := net.JoinHostPort(hostname, fmt.Sprintf("%d", c.Port))
		c.Log.Debug("Container reachable on network", "network", c.Network, "address", addr)
		return addr, startedAt(inspect.Container.State), nil
	}

	// Inspect the container to get the actual allocated host port.
	inspect, err := cli.ContainerInspect(ctx, containerID, client.ContainerInspectOptions{})
	if err != nil {
		return "", "", errors.Wrap(err, "cannot inspect Docker container")
	}

	// Look up the specific container port instead of taking the first one
	p := network.MustParsePort(fmt.Sprintf("%d/tcp", c.Port))
	if len(inspect.Container.NetworkSettings.Ports[p]) == 0 {
		return "", "", errors.Errorf("container %q has no published binding for port %s", c.Name, p.Port())
	}

	binding := inspect.Container.NetworkSettings.Ports[p][0]
	host := c.Target
	if host == "" && binding.HostIP.IsValid() {
		host = binding.HostIP.String()
	}
	if host == "" {
		return "", "", errors.Errorf("container %q has port binding for %s but no host address", c.Name, p.Port())
	}

	return net.JoinHostPort(host, binding.HostPort), startedAt(inspect.Container.State), nil
}

func (c *Container) getPullOptions() (client.ImagePullOptions, error) {
	// Resolve auth token by looking into keychain
	ref, err := name.ParseReference(c.Image)
	if err != nil {
		return client.ImagePullOptions{}, errors.Wrapf(err, "Image is not a valid reference %s", c.Image)
	}

	auth, err := c.Keychain.Resolve(ref.Context().Registry)
	if err != nil {
		return client.ImagePullOptions{}, errors.Wrapf(err, "Cannot resolve auth for %s", ref.Context().RegistryStr())
	}

	authConfig, err := auth.Authorization()
	if err != nil {
		return client.ImagePullOptions{}, errors.Wrapf(err, "Cannot get auth config for %s", ref.Context().RegistryStr())
	}

	token, err := authConfig.MarshalJSON()
	if err != nil {
		return client.ImagePullOptions{}, errors.Wrapf(err, "Cannot marshal auth config for %s", ref.Context().RegistryStr())
	}

	return client.ImagePullOptions{
		RegistryAuth: base64.StdEncoding.EncodeToString(token),
	}, nil
}

// startedAt is when a container last started, or "" if Docker didn't say.
func startedAt(s *container.State) string {
	if s == nil {
		return ""
	}

	return s.StartedAt
}

// inspectContainer inspects a container, bounding the request by
// RemoveTimeout.
func inspectContainer(ctx context.Context, cli Client, containerID string) (client.ContainerInspectResult, error) {
	ctx, cancel := context.WithTimeout(ctx, RemoveTimeout)
	defer cancel()

	return cli.ContainerInspect(ctx, containerID, client.ContainerInspectOptions{})
}

// stopContainer stops a container, bounding the request by StopTimeout.
func stopContainer(ctx context.Context, cli CleanupClient, containerID string, opts client.ContainerStopOptions) error {
	ctx, cancel := context.WithTimeout(ctx, StopTimeout)
	defer cancel()

	_, err := cli.ContainerStop(ctx, containerID, opts)
	return err
}

// removeContainer force removes a container, bounding the request by
// RemoveTimeout.
func removeContainer(ctx context.Context, cli CleanupClient, containerID string) error {
	ctx, cancel := context.WithTimeout(ctx, RemoveTimeout)
	defer cancel()

	_, err := cli.ContainerRemove(ctx, containerID, client.ContainerRemoveOptions{Force: true})
	return err
}

// pullBackoff is how PullImage retries transient failures: four attempts,
// waiting about 1s, 2s and 4s between them.
var pullBackoff = wait.Backoff{ //nolint:gochecknoglobals // Overridden by tests.
	Duration: time.Second,
	Factor:   2,
	Jitter:   0.1,
	Steps:    4,
}

// PullImage pulls the supplied image using the supplied client. It blocks until
// the image has either finished pulling or hit an error. Failures that look
// transient, such as a registry dropping the connection, are retried with
// backoff; the last such error is returned if every attempt fails.
func PullImage(ctx context.Context, p PullClient, image string, options client.ImagePullOptions) error {
	var lastErr error
	err := wait.ExponentialBackoffWithContext(ctx, pullBackoff, func(ctx context.Context) (bool, error) {
		lastErr = pullImageOnce(ctx, p, image, options)
		if lastErr != nil && isTransientPullError(lastErr, image) {
			return false, nil
		}
		return true, lastErr
	})
	if wait.Interrupted(err) && lastErr != nil && ctx.Err() == nil {
		// Out of attempts.
		return lastErr
	}
	return err
}

// isTransientPullError reports whether a failed pull of image is worth
// retrying. Typed signals come first: a cancelled or expired context, and the
// errdefs category the client derives from the daemon's HTTP status (404, 401,
// 403 and 400 are permanent). The daemon reports most registry failures only
// as text, though, either in an HTTP 500 or in the pull's progress stream, so
// beyond typed transport errors this matches on the message, with the image
// name and URLs removed first by pullFailureText. Anything that names a
// permanent problem (missing image, bad credentials, bad reference) is never
// retried.
func isTransientPullError(err error, image string) bool {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	if errdefs.IsNotFound(err) || errdefs.IsUnauthorized(err) || errdefs.IsPermissionDenied(err) || errdefs.IsInvalidArgument(err) {
		return false
	}
	msg := pullFailureText(err, image)
	for _, permanent := range []string{"not found", "manifest unknown", "unauthorized", "denied", "invalid reference"} {
		if strings.Contains(msg, permanent) {
			return false
		}
	}
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, syscall.ECONNRESET) {
		return true
	}
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return true
	}
	if errdefs.IsUnavailable(err) || errdefs.IsResourceExhausted(err) {
		return true
	}
	for _, transient := range []string{"eof", "connection reset", "connection refused", "timeout", "internal server error", "bad gateway", "service unavailable", "too many requests"} {
		if strings.Contains(msg, transient) {
			return true
		}
	}
	return false
}

// pullNoise matches the operands the daemon quotes into pull errors, such as
// the URL in `Head "https://ghcr.io/v2/fn/manifests/v1": EOF` or the
// reference in `failed to resolve reference "ghcr.io/fn:v1"`, and bare URLs.
var pullNoise = regexp.MustCompile(`"[^"]*"|https?://\S+`)

// pullFailureText returns err's message, lower-cased, with the image
// reference, URLs and other quoted operands removed. They carry repository
// and host names chosen by users, so a repository called "denied" or a host
// called "eof.example" must not decide whether a failure is retried; only the
// daemon's description of the failure should.
func pullFailureText(err error, image string) string {
	msg := pullNoise.ReplaceAllString(err.Error(), " ")
	// The daemon may print the reference fully qualified rather than as given.
	// ponytail: only forms containing '/', ':', '@' or '.' are stripped, so a
	// bare one-word name such as "timeout" can't erase the daemon's own words.
	// Such a name, if printed unquoted, stays in and can still match a keyword;
	// the daemon quotes references, so revisit only if a real message shows
	// otherwise.
	names := []string{image}
	if ref, perr := name.ParseReference(image); perr == nil {
		names = append(names, ref.Name(), ref.Context().Name())
	}
	for _, n := range names {
		if !strings.ContainsAny(n, "/:@.") {
			continue
		}
		// Bound the match on characters that can't continue a reference, so
		// ghcr.io/fn isn't stripped from inside ghcr.io/fnx or ghcr.io/fn:v2. A
		// trailing ':' is allowed when it ends the reference, as in "ref: EOF".
		re := regexp.MustCompile(`(^|[^\w./:@-])` + regexp.QuoteMeta(n) + `($|:?[^\w./:@-]|:$)`)
		msg = re.ReplaceAllString(msg, "${1} ${2}")
	}
	return strings.ToLower(msg)
}

// pullImageOnce makes a single attempt at pulling the supplied image.
func pullImageOnce(ctx context.Context, p PullClient, image string, options client.ImagePullOptions) error {
	out, err := p.ImagePull(ctx, image, options)
	if err != nil {
		return err
	}
	defer out.Close() //nolint:errcheck // TODO(negz): Can this error?

	// Each line read from out is a JSON object containing the status of the
	// pull - similar to the progress bars you'd see if running docker pull.
	// Consuming all of it blocks until the image is actually pulled. The
	// daemon reports a pull that fails part way (e.g. the registry hangs up)
	// as an error message in this stream, not as an HTTP error, so we must
	// look for one rather than just draining the stream.
	dec := json.NewDecoder(out)
	for {
		var msg jsonstream.Message
		if err := dec.Decode(&msg); err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return errors.Wrap(err, "cannot read image pull progress")
		}
		if msg.Error != nil {
			return msg.Error
		}
	}
}
