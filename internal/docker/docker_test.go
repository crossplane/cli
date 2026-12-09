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

package docker

import (
	"context"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/mount"
	"github.com/moby/moby/client"

	"github.com/crossplane/crossplane-runtime/v2/pkg/errors"

	"github.com/crossplane/cli/v2/internal/containerruntime/fake"
)

type mockContainerStarter struct {
	containerStart  func(context.Context, string, client.ContainerStartOptions) (client.ContainerStartResult, error)
	containerAttach func(context.Context, string, client.ContainerAttachOptions) (client.ContainerAttachResult, error)
}

func (m *mockContainerStarter) ContainerStart(ctx context.Context, id string, opts client.ContainerStartOptions) (client.ContainerStartResult, error) {
	return m.containerStart(ctx, id, opts)
}

func (m *mockContainerStarter) ContainerAttach(ctx context.Context, id string, opts client.ContainerAttachOptions) (client.ContainerAttachResult, error) {
	return m.containerAttach(ctx, id, opts)
}

func TestStartAndAttach(t *testing.T) {
	t.Parallel()

	errStart := errors.New("start failed")
	errAttach := errors.New("attach failed")

	type args struct {
		stdin     bool
		startErr  error
		attachErr error
	}
	type want struct {
		calls   []string
		err     error
		options client.ContainerAttachOptions
	}

	cases := map[string]struct {
		reason string
		args   args
		want   want
	}{
		"Success": {
			reason: "A container must be started before attaching, and attach must replay logs while streaming all configured channels.",
			args:   args{stdin: true},
			want: want{
				calls: []string{"start", "attach"},
				options: client.ContainerAttachOptions{
					Stream: true,
					Stdout: true,
					Stderr: true,
					Stdin:  true,
					Logs:   true,
				},
			},
		},
		"StartFailureDoesNotAttach": {
			reason: "Attaching cannot succeed when starting the container fails, so the start error must be preserved and attach must not be attempted.",
			args:   args{startErr: errStart},
			want: want{
				calls: []string{"start"},
				err:   errStart,
			},
		},
		"AttachFailure": {
			reason: "An attach failure after a successful start must be preserved for callers.",
			args:   args{attachErr: errAttach},
			want: want{
				calls: []string{"start", "attach"},
				err:   errAttach,
				options: client.ContainerAttachOptions{
					Stream: true,
					Stdout: true,
					Stderr: true,
					Logs:   true,
				},
			},
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			calls := []string{}
			var gotOptions client.ContainerAttachOptions
			_, err := startAndAttach(t.Context(), "container-id", tc.args.stdin, &mockContainerStarter{
				containerStart: func(_ context.Context, id string, _ client.ContainerStartOptions) (client.ContainerStartResult, error) {
					if diff := cmp.Diff("container-id", id); diff != "" {
						t.Errorf("%s\nstart container ID: -want, +got:\n%s", tc.reason, diff)
					}
					calls = append(calls, "start")
					return client.ContainerStartResult{}, tc.args.startErr
				},
				containerAttach: func(_ context.Context, id string, opts client.ContainerAttachOptions) (client.ContainerAttachResult, error) {
					if diff := cmp.Diff("container-id", id); diff != "" {
						t.Errorf("%s\nattach container ID: -want, +got:\n%s", tc.reason, diff)
					}
					calls = append(calls, "attach")
					gotOptions = opts
					return client.ContainerAttachResult{}, tc.args.attachErr
				},
			})

			if diff := cmp.Diff(tc.want.calls, calls); diff != "" {
				t.Errorf("%s\nstartAndAttach(...) calls: -want, +got:\n%s", tc.reason, diff)
			}
			if diff := cmp.Diff(tc.want.options, gotOptions); diff != "" {
				t.Errorf("%s\nstartAndAttach(...) attach options: -want, +got:\n%s", tc.reason, diff)
			}
			if diff := cmp.Diff(tc.want.err, err, cmpopts.EquateErrors()); diff != "" {
				t.Errorf("%s\nstartAndAttach(...): -want error, +got error:\n%s", tc.reason, diff)
			}
		})
	}
}

func TestGetContainerByName(t *testing.T) {
	t.Parallel()

	type args struct {
		cs   []container.Summary
		name string
	}
	type want struct {
		id    string
		found bool
	}

	cases := map[string]struct {
		reason string
		args   args
		want   want
	}{
		"ExactMatch": {
			reason: "A container whose name matches exactly must be returned.",
			args: args{
				cs:   []container.Summary{{ID: "a", Names: []string{"/registry"}}},
				name: "registry",
			},
			want: want{id: "a", found: true},
		},
		"SubstringMatchIgnored": {
			reason: "The daemon's name filter matches substrings, so a container whose name merely contains the requested name must not be returned.",
			args: args{
				cs:   []container.Summary{{ID: "a", Names: []string{"/dev-registry"}}},
				name: "registry",
			},
			want: want{found: false},
		},
		"ExactMatchAmongSubstringMatches": {
			reason: "The exact match must be returned even when the daemon's substring filter listed other containers first.",
			args: args{
				cs: []container.Summary{
					{ID: "a", Names: []string{"/dev-registry"}},
					{ID: "b", Names: []string{"/registry"}},
				},
				name: "registry",
			},
			want: want{id: "b", found: true},
		},
		"Empty": {
			reason: "No containers means no match.",
			args:   args{name: "registry"},
			want:   want{found: false},
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			cli := &fake.Client{
				MockContainerList: func(_ context.Context, _ client.ContainerListOptions) (client.ContainerListResult, error) {
					return client.ContainerListResult{Items: tc.args.cs}, nil
				},
			}

			c, found, err := GetContainerByName(t.Context(), cli, tc.args.name, true)
			if err != nil {
				t.Fatalf("%s\nGetContainerByName(...): %v", tc.reason, err)
			}
			if diff := cmp.Diff(tc.want.found, found); diff != "" {
				t.Errorf("%s\nGetContainerByName(...) found: -want, +got:\n%s", tc.reason, diff)
			}
			gotID := ""
			if c != nil {
				gotID = c.ID
			}
			if diff := cmp.Diff(tc.want.id, gotID); diff != "" {
				t.Errorf("%s\nGetContainerByName(...) container ID: -want, +got:\n%s", tc.reason, diff)
			}
		})
	}
}

func TestRunWithLabels(t *testing.T) {
	cases := map[string]struct {
		reason   string
		existing map[string]string
		labels   map[string]string
		want     map[string]string
	}{
		"NilLabels": {
			reason: "Labels should be set when the container config has none.",
			labels: map[string]string{"a": "1"},
			want:   map[string]string{"a": "1"},
		},
		"MergeLabels": {
			reason:   "Labels should be merged into existing labels.",
			existing: map[string]string{"a": "1"},
			labels:   map[string]string{"b": "2"},
			want:     map[string]string{"a": "1", "b": "2"},
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			cfg := &runContainerConfig{containerConfig: &container.Config{Labels: tc.existing}}
			RunWithLabels(tc.labels)(cfg)
			if diff := cmp.Diff(tc.want, cfg.containerConfig.Labels); diff != "" {
				t.Errorf("\n%s\nRunWithLabels(...): -want, +got:\n%s", tc.reason, diff)
			}
		})
	}
}

func TestStartWithVolumeMount(t *testing.T) {
	cfg := &startContainerConfig{}
	StartWithVolumeMount("cache", "/root/.cache/pip")(cfg)

	want := []mount.Mount{{
		Type:          mount.TypeVolume,
		Source:        "cache",
		Target:        "/root/.cache/pip",
		VolumeOptions: &mount.VolumeOptions{NoCopy: true},
	}}
	if diff := cmp.Diff(want, cfg.hostConfig.Mounts); diff != "" {
		t.Errorf("\nStartWithVolumeMount(...): a named volume must be mounted with NoCopy, or concurrent containers race to seed it from the image: -want, +got:\n%s", diff)
	}
}
