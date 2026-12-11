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

package containerruntime_test

import (
	"context"
	"io"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/moby/moby/api/types/jsonstream"
	"github.com/moby/moby/client"
	"k8s.io/apimachinery/pkg/util/wait"

	"github.com/crossplane/crossplane-runtime/v2/pkg/errors"
	"github.com/crossplane/crossplane-runtime/v2/pkg/test"

	cr "github.com/crossplane/cli/v2/internal/containerruntime"
	"github.com/crossplane/cli/v2/internal/containerruntime/fake"
)

func TestPullImage(t *testing.T) {
	errBoom := errors.New("boom")
	eof := `{"errorDetail":{"message":"failed to do request: Head \"https://ghcr.io/v2/fn/manifests/v1\": EOF"}}`
	cr.SetPullBackoff(t, wait.Backoff{Duration: time.Millisecond, Steps: 3})

	// sequence returns a MockImagePull that answers the nth attempt with
	// the nth of pulls, repeating the last one.
	sequence := func(pulls ...func(context.Context, string, client.ImagePullOptions) (client.ImagePullResponse, error)) func(context.Context, string, client.ImagePullOptions) (client.ImagePullResponse, error) {
		n := 0
		return func(ctx context.Context, ref string, o client.ImagePullOptions) (client.ImagePullResponse, error) {
			p := pulls[min(n, len(pulls)-1)]
			n++
			return p(ctx, ref, o)
		}
	}
	fail := func(err error) func(context.Context, string, client.ImagePullOptions) (client.ImagePullResponse, error) {
		return func(context.Context, string, client.ImagePullOptions) (client.ImagePullResponse, error) {
			return nil, err
		}
	}

	type args struct {
		ctx   func(t *testing.T) context.Context
		image string
		pull  func(ctx context.Context, ref string, options client.ImagePullOptions) (client.ImagePullResponse, error)
	}
	type want struct {
		err      error
		attempts int
	}

	cases := map[string]struct {
		reason string
		args   args
		want   want
	}{
		"Success": {
			reason: "A stream of progress messages without an error should be a successful pull.",
			args: args{
				pull: fake.ImagePullStream(`{"status":"Pulling fs layer","id":"a"}` + "\n" + `{"status":"Download complete","id":"a"}` + "\n"),
			},
			want: want{attempts: 1},
		},
		"ErrorInStream": {
			reason: "An error message in the progress stream should fail the pull with the daemon's message.",
			args: args{
				pull: fake.ImagePullStream(`{"status":"Pulling fs layer","id":"a"}` + "\n" + `{"errorDetail":{"message":"manifest unknown"},"error":"manifest unknown"}` + "\n"),
			},
			want: want{
				err:      &jsonstream.Error{Message: "manifest unknown"},
				attempts: 1,
			},
		},
		"PermanentErrorNotRetried": {
			reason: "An error that does not look transient should be returned without retrying.",
			args: args{
				pull: fail(errBoom),
			},
			want: want{
				err:      errBoom,
				attempts: 1,
			},
		},
		"TransientErrorThenSuccess": {
			reason: "A transient error in the stream should be retried until the pull succeeds.",
			args: args{
				pull: sequence(fake.ImagePullStream(eof), fail(io.ErrUnexpectedEOF), fake.ImagePullDone),
			},
			want: want{
				attempts: 3,
			},
		},
		"RetriesExhausted": {
			reason: "The last transient error should be returned once every attempt has failed.",
			args: args{
				pull: fake.ImagePullStream(eof),
			},
			want: want{
				err:      &jsonstream.Error{Message: `failed to do request: Head "https://ghcr.io/v2/fn/manifests/v1": EOF`},
				attempts: 3,
			},
		},
		"TransientErrorNamingDeniedRepoRetried": {
			reason: "A transient EOF should be retried even when the URL's repository is called denied.",
			args: args{
				pull: sequence(fake.ImagePullStream(`{"errorDetail":{"message":"failed to do request: Head \"https://ghcr.io/v2/denied/manifests/v1\": EOF"}}`), fake.ImagePullDone),
			},
			want: want{attempts: 2},
		},
		"TransientErrorNamingDeniedImageRetried": {
			reason: "A transient error should be retried even when the image reference contains denied.",
			args: args{
				image: "ghcr.io/denied/fn:v1",
				pull:  sequence(fail(errors.New("ghcr.io/denied/fn:v1: connection reset by peer")), fake.ImagePullDone),
			},
			want: want{attempts: 2},
		},
		"NotFoundNamingEOFImageNotRetried": {
			reason: "A missing manifest should not be retried even when the URL and image contain eof and timeout.",
			args: args{
				image: "ghcr.io/eof/timeout:v1",
				pull:  fake.ImagePullStream(`{"errorDetail":{"message":"ghcr.io/eof/timeout:v1: manifest unknown: GET https://ghcr.io/v2/eof/timeout/manifests/v1"}}`),
			},
			want: want{
				err:      &jsonstream.Error{Message: "ghcr.io/eof/timeout:v1: manifest unknown: GET https://ghcr.io/v2/eof/timeout/manifests/v1"},
				attempts: 1,
			},
		},
		"UnknownErrorNamingEOFRepoNotRetried": {
			reason: "An unrecognised failure should not be retried just because a quoted URL contains eof.",
			args: args{
				pull: fail(errors.New(`Head "https://ghcr.io/v2/eof/manifests/v1": no basic auth credentials`)),
			},
			want: want{
				err:      errors.New(`Head "https://ghcr.io/v2/eof/manifests/v1": no basic auth credentials`),
				attempts: 1,
			},
		},
		"UnauthorizedNotRetried": {
			reason: "A real authentication failure should not be retried.",
			args: args{
				pull: fake.ImagePullStream(`{"errorDetail":{"message":"Head \"https://ghcr.io/v2/fn/manifests/v1\": unauthorized: authentication required"}}`),
			},
			want: want{
				err:      &jsonstream.Error{Message: `Head "https://ghcr.io/v2/fn/manifests/v1": unauthorized: authentication required`},
				attempts: 1,
			},
		},
		"TransientErrorWithTimeoutImageRetried": {
			reason: "A bare image name must not erase the daemon's timeout keyword from the failure.",
			args: args{
				image: "timeout",
				pull:  sequence(fake.ImagePullStream(`{"errorDetail":{"message":"net/http: TLS handshake timeout"}}`), fake.ImagePullDone),
			},
			want: want{attempts: 2},
		},
		"TransientErrorWithEOFImageRetried": {
			reason: "A bare image name must not erase the daemon's EOF keyword from the failure.",
			args: args{
				image: "eof",
				pull:  sequence(fail(errors.New("unexpected EOF")), fake.ImagePullDone),
			},
			want: want{attempts: 2},
		},
		"UnauthorizedWithDeniedImageNotRetried": {
			reason: "A real authentication failure should not be retried when the image is named denied.",
			args: args{
				image: "denied",
				pull:  fake.ImagePullStream(`{"errorDetail":{"message":"unauthorized: authentication required"}}`),
			},
			want: want{
				err:      &jsonstream.Error{Message: "unauthorized: authentication required"},
				attempts: 1,
			},
		},
		"ContextCancelled": {
			reason: "A cancelled context should stop the pull without retrying.",
			args: args{
				ctx: func(t *testing.T) context.Context {
					t.Helper()
					ctx, cancel := context.WithCancel(t.Context())
					cancel()
					return ctx
				},
				pull: fail(context.Canceled),
			},
			want: want{
				err: context.Canceled,
			},
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			if tc.args.ctx != nil {
				ctx = tc.args.ctx(t)
			}
			attempts := 0
			pull := func(ctx context.Context, ref string, o client.ImagePullOptions) (client.ImagePullResponse, error) {
				attempts++
				return tc.args.pull(ctx, ref, o)
			}

			image := tc.args.image
			if image == "" {
				image = "img"
			}
			err := cr.PullImage(ctx, &fake.Client{MockImagePull: pull}, image, client.ImagePullOptions{})
			if diff := cmp.Diff(tc.want.err, err, test.EquateErrors()); diff != "" {
				t.Errorf("\n%s\nPullImage(...): -want error, +got error:\n%s", tc.reason, diff)
			}
			if diff := cmp.Diff(tc.want.attempts, attempts); diff != "" {
				t.Errorf("\n%s\nPullImage(...): -want attempts, +got attempts:\n%s", tc.reason, diff)
			}
		})
	}
}
