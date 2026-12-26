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
	"net"
	"syscall"
	"testing"
	"time"

	fnv1 "github.com/crossplane/function-sdk-go/proto/v1"
	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/protobuf/testing/protocmp"

	"github.com/crossplane/crossplane-runtime/v2/pkg/logging"
)

func TestListenerRoundTrip(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	data := map[string]any{"k": "v"}
	h, err := Start(ctx, logging.NewNopLogger(), data)
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	defer h.Stop()

	conn, err := grpc.NewClient(h.target, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatalf("grpc.NewClient: %v", err)
	}
	defer conn.Close()

	client := fnv1.NewFunctionRunnerServiceClient(conn)
	rsp, err := client.RunFunction(ctx, &fnv1.RunFunctionRequest{
		Meta:  &fnv1.RequestMeta{Tag: "tag"},
		Input: inputStruct(t, modeSeed),
	})
	if err != nil {
		t.Fatalf("RunFunction: %v", err)
	}

	if diff := cmp.Diff(mustStruct(t, data), rsp.GetContext(), protocmp.Transform()); diff != "" {
		t.Errorf("context (-want +got):\n%s", diff)
	}
}

// If another process can listen on the advertised target, connections meant for
// the context function can reach that process instead.
func TestStartReservesTarget(t *testing.T) {
	h, err := Start(t.Context(), logging.NewNopLogger(), nil)
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	defer h.Stop()

	var lc net.ListenConfig
	lis, err := lc.Listen(t.Context(), "tcp", h.target)
	if err == nil {
		defer lis.Close()
	}
	if diff := cmp.Diff(syscall.EADDRINUSE, err, cmpopts.EquateErrors()); diff != "" {
		t.Errorf("listen on %s: -want error, +got error:\n%s", h.target, diff)
	}
}

func TestAcceptsLoopback(t *testing.T) {
	listenLoopback := func(t *testing.T) (net.Listener, int) {
		t.Helper()
		var lc net.ListenConfig
		lis, err := lc.Listen(t.Context(), "tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("listen: %v", err)
		}
		t.Cleanup(func() { _ = lis.Close() })
		return lis, lis.Addr().(*net.TCPAddr).Port
	}

	ours, oursPort := listenLoopback(t)
	_, othersPort := listenLoopback(t)

	// This connection is already waiting when acceptsLoopback dials.
	busy, busyPort := listenLoopback(t)
	var d net.Dialer
	conn, err := d.DialContext(t.Context(), "tcp4", busy.Addr().String())
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()

	cases := map[string]struct {
		reason string
		lis    net.Listener
		port   int
		want   bool
	}{
		"OurListener": {
			reason: "Should return true when our listener accepts the connection.",
			lis:    ours,
			port:   oursPort,
			want:   true,
		},
		"OtherListener": {
			reason: "Should return false when another listener accepts the connection.",
			lis:    ours,
			port:   othersPort,
			want:   false,
		},
		"OtherConnection": {
			reason: "Should return false when our listener accepts someone else's connection.",
			lis:    busy,
			port:   busyPort,
			want:   false,
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			got := acceptsLoopback(t.Context(), tc.lis, tc.port)
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("%s\nacceptsLoopback(...): -want, +got:\n%s", tc.reason, diff)
			}
		})
	}
}
