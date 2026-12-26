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

package contextfn

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"sync"
	"time"

	fnv1 "github.com/crossplane/function-sdk-go/proto/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/protobuf/types/known/structpb"
	"k8s.io/apimachinery/pkg/runtime"

	"github.com/crossplane/crossplane-runtime/v2/pkg/errors"
	"github.com/crossplane/crossplane-runtime/v2/pkg/logging"
)

// Handle is the owner of a running in-process context function.
type Handle struct {
	target       string
	srv          *grpc.Server
	fn           *server
	stop         sync.Once
	seedInput    *runtime.RawExtension
	captureInput *runtime.RawExtension
}

// Captured returns the context observed by the capture step, or nil if
// capture did not run.
func (h *Handle) Captured() *structpb.Struct {
	return h.fn.capturedContext()
}

// Start starts an in-process gRPC server that implements the composition
// function RunFunction RPC for context seeding and capture. Callers must call
// Handle.Stop when done.
func Start(ctx context.Context, log logging.Logger, contextData map[string]any) (*Handle, error) {
	si, err := json.Marshal(input{Mode: modeSeed})
	if err != nil {
		return nil, errors.Wrap(err, "cannot create seed context function input")
	}
	ci, err := json.Marshal(input{Mode: modeCapture})
	if err != nil {
		return nil, errors.Wrap(err, "cannot create capture context function input")
	}

	lis, err := listen(ctx)
	if err != nil {
		return nil, errors.Wrap(err, "cannot create listener for context function")
	}

	srv := grpc.NewServer(grpc.Creds(insecure.NewCredentials()))
	fn := newServer(contextData)
	fnv1.RegisterFunctionRunnerServiceServer(srv, fn)

	addr := lis[0].Addr().(*net.TCPAddr) //nolint:forcetypeassert // listen only returns TCP listeners.

	h := &Handle{
		// Report the target as 127.0.0.1:PORT since the render machinery knows
		// how to handle functions listening on loopback.
		target:       fmt.Sprintf("127.0.0.1:%d", addr.Port),
		srv:          srv,
		fn:           fn,
		seedInput:    &runtime.RawExtension{Raw: si},
		captureInput: &runtime.RawExtension{Raw: ci},
	}

	for _, l := range lis {
		go func() {
			if err := srv.Serve(l); err != nil {
				log.Debug("Context function gRPC server stopped", "error", err)
			}
		}()
	}

	return h, nil
}

// listen returns one or more listeners that share a port. The port is reachable
// on all interfaces, so that the render engine can connect from a container, and
// connections to it on 127.0.0.1 always reach this process.
//
// On macOS and other BSD-derived kernels, listening on all interfaces doesn't
// stop another process from listening on 127.0.0.1 at the same port, and that
// more specific listener gets the loopback connections. We listen on 127.0.0.1
// too, so that no other process can. On Linux that fails because our first
// listener already owns the address.
func listen(ctx context.Context) ([]net.Listener, error) {
	var lc net.ListenConfig
	var loErr error
	for range 10 {
		all, err := lc.Listen(ctx, "tcp", ":0")
		if err != nil {
			return nil, err
		}
		port := all.Addr().(*net.TCPAddr).Port //nolint:forcetypeassert // We specified "tcp" above.

		// Don't check why this fails. The error for an address that's in use
		// differs by platform, and acceptsLoopback tells us what we need.
		var lo net.Listener
		lo, loErr = lc.Listen(ctx, "tcp4", fmt.Sprintf("127.0.0.1:%d", port))
		if loErr == nil {
			return []net.Listener{all, lo}, nil
		}
		if acceptsLoopback(ctx, all, port) {
			return []net.Listener{all}, nil
		}

		// Another process owns 127.0.0.1 at this port. Try a different one.
		_ = all.Close()
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	return nil, errors.Wrap(loErr, "cannot listen on 127.0.0.1")
}

// acceptsLoopback reports whether lis accepts connections to 127.0.0.1:port. It
// must be called before lis is served.
func acceptsLoopback(ctx context.Context, lis net.Listener, port int) bool {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()

	var d net.Dialer
	dialed, err := d.DialContext(ctx, "tcp4", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		return false
	}
	defer dialed.Close() //nolint:errcheck // Nothing useful to do.

	// Accept doesn't take a context, so apply its deadline to the listener.
	tl := lis.(*net.TCPListener) //nolint:forcetypeassert // listen only creates TCP listeners.
	deadline, _ := ctx.Deadline()
	_ = tl.SetDeadline(deadline)
	defer tl.SetDeadline(time.Time{}) //nolint:errcheck // Nothing useful to do.

	accepted, err := tl.Accept()
	if err != nil {
		return false
	}
	defer accepted.Close() //nolint:errcheck // Nothing useful to do.

	// Make sure we accepted our own connection, not someone else's.
	got := accepted.RemoteAddr().(*net.TCPAddr) //nolint:forcetypeassert // Accepted from a TCP listener.
	want := dialed.LocalAddr().(*net.TCPAddr)   //nolint:forcetypeassert // Dialed over TCP.
	return got.Port == want.Port && got.IP.Equal(want.IP)
}

// Stop gracefully stops the function server, which closes its listeners. Safe
// to call multiple times.
func (h *Handle) Stop() {
	h.stop.Do(func() {
		done := make(chan struct{})
		go func() {
			h.srv.GracefulStop()
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			h.srv.Stop()
		}
	})
}
