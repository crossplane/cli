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
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/moby/moby/api/types/jsonstream"
	"github.com/moby/moby/client"

	"github.com/crossplane/crossplane-runtime/v2/pkg/errors"
	"github.com/crossplane/crossplane-runtime/v2/pkg/test"

	cr "github.com/crossplane/cli/v2/internal/containerruntime"
	"github.com/crossplane/cli/v2/internal/containerruntime/fake"
)

func TestPullImage(t *testing.T) {
	errBoom := errors.New("boom")

	type args struct {
		pull func(ctx context.Context, ref string, options client.ImagePullOptions) (client.ImagePullResponse, error)
	}
	type want struct {
		err error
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
			want: want{},
		},
		"ErrorInStream": {
			reason: "An error message in the progress stream should fail the pull with the daemon's message.",
			args: args{
				pull: fake.ImagePullStream(`{"status":"Pulling fs layer","id":"a"}` + "\n" + `{"errorDetail":{"message":"manifest unknown"},"error":"manifest unknown"}` + "\n"),
			},
			want: want{
				err: &jsonstream.Error{Message: "manifest unknown"},
			},
		},
		"ImagePullError": {
			reason: "An error starting the pull should be returned.",
			args: args{
				pull: func(context.Context, string, client.ImagePullOptions) (client.ImagePullResponse, error) {
					return nil, errBoom
				},
			},
			want: want{
				err: errBoom,
			},
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			err := cr.PullImage(t.Context(), &fake.Client{MockImagePull: tc.args.pull}, "img", client.ImagePullOptions{})
			if diff := cmp.Diff(tc.want.err, err, test.EquateErrors()); diff != "" {
				t.Errorf("\n%s\nPullImage(...): -want error, +got error:\n%s", tc.reason, diff)
			}
		})
	}
}
