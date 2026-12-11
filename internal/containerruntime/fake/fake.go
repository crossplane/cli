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

// Package fake provides a fake Docker client for testing code built on
// containerruntime without a real Docker daemon.
package fake

import (
	"context"
	"io"
	"strings"

	"github.com/moby/moby/client"

	"github.com/crossplane/cli/v2/internal/containerruntime"
)

// Client implements containerruntime.Client with injectable behavior per
// method.
type Client struct {
	MockImagePull         func(ctx context.Context, ref string, options client.ImagePullOptions) (client.ImagePullResponse, error)
	MockContainerInspect  func(ctx context.Context, containerID string, options client.ContainerInspectOptions) (client.ContainerInspectResult, error)
	MockContainerCreate   func(ctx context.Context, options client.ContainerCreateOptions) (client.ContainerCreateResult, error)
	MockContainerStart    func(ctx context.Context, containerID string, options client.ContainerStartOptions) (client.ContainerStartResult, error)
	MockContainerStop     func(ctx context.Context, containerID string, options client.ContainerStopOptions) (client.ContainerStopResult, error)
	MockContainerRemove   func(ctx context.Context, containerID string, options client.ContainerRemoveOptions) (client.ContainerRemoveResult, error)
	MockContainerList     func(ctx context.Context, options client.ContainerListOptions) (client.ContainerListResult, error)
	MockNetworkList       func(ctx context.Context, options client.NetworkListOptions) (client.NetworkListResult, error)
	MockNetworkRemove     func(ctx context.Context, networkID string, options client.NetworkRemoveOptions) (client.NetworkRemoveResult, error)
	MockCopyFromContainer func(ctx context.Context, containerID string, options client.CopyFromContainerOptions) (client.CopyFromContainerResult, error)
	MockImageInspect      func(ctx context.Context, imageID string, options ...client.ImageInspectOption) (client.ImageInspectResult, error)
	MockImageLoad         func(ctx context.Context, input io.Reader, options ...client.ImageLoadOption) (client.ImageLoadResult, error)
	MockServerVersion     func(ctx context.Context, options client.ServerVersionOptions) (client.ServerVersionResult, error)
}

var (
	_ containerruntime.Client    = &Client{}
	_ containerruntime.RunClient = &Client{}
)

// ImagePull calls MockImagePull.
func (c *Client) ImagePull(ctx context.Context, ref string, options client.ImagePullOptions) (client.ImagePullResponse, error) {
	return c.MockImagePull(ctx, ref, options)
}

// ContainerInspect calls MockContainerInspect.
func (c *Client) ContainerInspect(ctx context.Context, containerID string, options client.ContainerInspectOptions) (client.ContainerInspectResult, error) {
	return c.MockContainerInspect(ctx, containerID, options)
}

// ContainerCreate calls MockContainerCreate.
func (c *Client) ContainerCreate(ctx context.Context, options client.ContainerCreateOptions) (client.ContainerCreateResult, error) {
	return c.MockContainerCreate(ctx, options)
}

// ContainerStart calls MockContainerStart.
func (c *Client) ContainerStart(ctx context.Context, containerID string, options client.ContainerStartOptions) (client.ContainerStartResult, error) {
	return c.MockContainerStart(ctx, containerID, options)
}

// ContainerStop calls MockContainerStop.
func (c *Client) ContainerStop(ctx context.Context, containerID string, options client.ContainerStopOptions) (client.ContainerStopResult, error) {
	return c.MockContainerStop(ctx, containerID, options)
}

// ContainerRemove calls MockContainerRemove.
func (c *Client) ContainerRemove(ctx context.Context, containerID string, options client.ContainerRemoveOptions) (client.ContainerRemoveResult, error) {
	return c.MockContainerRemove(ctx, containerID, options)
}

// ContainerList calls MockContainerList.
func (c *Client) ContainerList(ctx context.Context, options client.ContainerListOptions) (client.ContainerListResult, error) {
	return c.MockContainerList(ctx, options)
}

// NetworkList calls MockNetworkList.
func (c *Client) NetworkList(ctx context.Context, options client.NetworkListOptions) (client.NetworkListResult, error) {
	return c.MockNetworkList(ctx, options)
}

// NetworkRemove calls MockNetworkRemove.
func (c *Client) NetworkRemove(ctx context.Context, networkID string, options client.NetworkRemoveOptions) (client.NetworkRemoveResult, error) {
	return c.MockNetworkRemove(ctx, networkID, options)
}

// CopyFromContainer calls MockCopyFromContainer.
func (c *Client) CopyFromContainer(ctx context.Context, containerID string, options client.CopyFromContainerOptions) (client.CopyFromContainerResult, error) {
	return c.MockCopyFromContainer(ctx, containerID, options)
}

// ImageInspect calls MockImageInspect.
func (c *Client) ImageInspect(ctx context.Context, imageID string, options ...client.ImageInspectOption) (client.ImageInspectResult, error) {
	return c.MockImageInspect(ctx, imageID, options...)
}

// ImageLoad calls MockImageLoad.
func (c *Client) ImageLoad(ctx context.Context, input io.Reader, options ...client.ImageLoadOption) (client.ImageLoadResult, error) {
	return c.MockImageLoad(ctx, input, options...)
}

// ServerVersion calls MockServerVersion.
func (c *Client) ServerVersion(ctx context.Context, options client.ServerVersionOptions) (client.ServerVersionResult, error) {
	return c.MockServerVersion(ctx, options)
}

// ImagePullDone is a MockImagePull that reports an image pull that has
// already completed.
func ImagePullDone(context.Context, string, client.ImagePullOptions) (client.ImagePullResponse, error) {
	return pullResponse{Reader: strings.NewReader("")}, nil
}

// ImagePullStream returns a MockImagePull whose response body is the supplied
// stream of JSON progress messages, as the Docker daemon would send it.
func ImagePullStream(body string) func(context.Context, string, client.ImagePullOptions) (client.ImagePullResponse, error) {
	return func(context.Context, string, client.ImagePullOptions) (client.ImagePullResponse, error) {
		return pullResponse{Reader: strings.NewReader(body)}, nil
	}
}

// pullResponse is an ImagePullResponse that reads its body from Reader. Only
// the io.ReadCloser methods PullImage uses are implemented; the embedded
// interface is nil.
type pullResponse struct {
	client.ImagePullResponse
	io.Reader
}

func (r pullResponse) Read(p []byte) (int, error) { return r.Reader.Read(p) }

func (pullResponse) Close() error { return nil }
