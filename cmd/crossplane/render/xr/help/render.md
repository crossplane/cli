The `composition render` command shows you what resources a Composition would
create or mutate by running the composition locally and printing its results. It
also prints any changes to the status of the XR. It runs the Crossplane render
engine (either in a Docker container or via a local binary) to produce
high-fidelity output that matches what the real reconciler would produce.

By default, `render` prints only the `status` and `metadata.name` of the XR. For
a deleted XR (with Crossplane v2.5.0 or later) it prints the whole XR as
Crossplane writes it back while deleting it, including its `deletionTimestamp`
and `finalizers`. Use `--include-full-xr` (`-x`) to include the full XR `spec`
and `metadata`.

> **Important:** This command runs composition functions and the Crossplane
> render engine using Docker by default, requiring a working Docker
> installation. See the function annotations and `--crossplane-binary` option
> below to understand how to render without Docker.

## Function runtime configuration

By default, the `render` command pulls and runs Composition Functions using
Docker. You can add the following annotations to each Function to change how
they're run:

| Annotation | Purpose |
| ---------- | ------- |
| `render.crossplane.io/runtime: "Development"` | Connect to a Function running locally, instead of using Docker, for example when developing or debugging a new Function. The Function must be listening at `localhost:9443` and running with the `--insecure` flag. |
| `render.crossplane.io/runtime-development-target: "dns:///example.org:7443"` | Connect to a Function running somewhere other than `localhost:9443`. The target uses gRPC target syntax (for example, `dns:///example.org:7443` or `example.org:7443`). |
| `render.crossplane.io/runtime-docker-cleanup: "Orphan"` | Don't stop the Function's Docker container after rendering. |
| `render.crossplane.io/runtime-docker-name: "<name>"` | Create or reuse a container with the given name. Restart the container if needed. See below for when a run reuses a running container. |
| `render.crossplane.io/runtime-docker-pull-policy: "Always"` | Always pull the Function's package, even if it already exists locally. Other supported values are `Never` or `IfNotPresent`. |
| `render.crossplane.io/runtime-docker-publish-address: "0.0.0.0"` | Host address that Docker should publish the Function's container port to. Defaults to `127.0.0.1` (localhost only). Use `0.0.0.0` to publish to all host network interfaces, enabling access from remote machines. |
| `render.crossplane.io/runtime-docker-target: "docker-host"` | Address that the render CLI should use to connect to the Function's Docker container. If not specified, uses the publish address. |

Use the standard `DOCKER_HOST`, `DOCKER_API_VERSION`, `DOCKER_CERT_PATH`, and
`DOCKER_TLS_VERIFY` environment variables to configure how this command connects
to the Docker daemon. See the
[Docker environment variables](https://docs.docker.com/engine/reference/commandline/cli/#environment-variables)
reference.

## Cleaning up after a crashed run

If a run exits before it cleans up (for example because of `kill -9`), the next
`composition render` or `operation render` run, or `resource simulate` run
that starts a diff server container, cleans up what it left behind, following
each container's `runtime-docker-cleanup` policy. This doesn't apply to runs
started with `--session-id`, to runs on Windows, or to a different
`DOCKER_HOST`.

If a container named by `runtime-docker-name` already exists:

| Container | What this run does |
|---|---|
| Stopped | Restarts it. On exit it keeps it as long as either run's policy asks (`Orphan` > `Stop` > `Remove`). |
| Running, `Orphan` | Shares it and leaves it running. |
| Running, started by this run | Shares it. |
| Running, `Stop` or `Remove`, started by another run | Fails, because that run stops or removes it when it exits. Use `Orphan` to share a container between runs. |

## Functions referenced by digest

Composition pipeline steps may reference a function by its fully qualified OCI
reference, specified by digest, using `function` instead of `functionRef`:

```yaml
pipeline:
- step: run-a-function
  function: xpkg.crossplane.io/crossplane-contrib/function-dummy@sha256:<digest>
```

Rendering these steps requires Crossplane v2.5.0 or later; `render` returns an
error if `--crossplane-version`, `--crossplane-image`, or `--crossplane-binary`
selects an older version. `render` runs these functions automatically, so they
don't need to appear in the functions file argument. You may omit the functions
file argument entirely when every pipeline step references its function this
way. To configure how a function referenced this way runs (for example to run it
in `Development` mode), add a Function named with its OCI reference to the
functions file, with the annotations described earlier. Annotations set with
`--function-annotations` (`-a`) also apply to these functions.

## Project support

When running `render` in a Crossplane Project (any directory containing a
`crossplane-project.yaml` project metadata file), you may omit the functions
file argument in favor of using function dependencies defined in the project
metadata and embedded functions from the project.

## Configuration package support

The `--project-file` (`-f`) flag also accepts a Configuration package metadata
file (`crossplane.yaml`).
`render` detects the file type automatically from `apiVersion` and `kind`.
When pointing to a Configuration, `render` extracts function dependencies from
`spec.dependsOn` and resolves their version constraints to concrete OCI
references.

## Function context

The `--context-files` and `--context-values` flags pass data to each Function's
`context`. The context is JSON-formatted data.

## Function results

If a Function emits events with statuses, use `--include-function-results`
(`-r`) to print them alongside the rendered resources.

## Observed (mock) resources

`--observed-resources` (`-o`) lets you pass mocked managed resources to the
Function pipeline. `render` treats those inputs as if they were resources
observed in a Crossplane cluster, so Functions can reference and manipulate
them.

The argument may be a single YAML file containing multiple resources or a
directory of YAML files. The schema of the mocked resources isn't validated and
may contain any data.

```yaml
apiVersion: example.org/v1alpha1
kind: ComposedResource
metadata:
  name: test-render-b
  annotations:
    crossplane.io/composition-resource-name: resource-b
spec:
  coolerField: "I'm cooler!"
```

## Deleted composite resources

To render how Crossplane deletes an XR, set `metadata.deletionTimestamp` on the
input XR and pass the composed resources that still exist with
`--observed-resources` (`-o`). `render` runs one reconcile of the deleted XR.

By default Crossplane stops managing a deleted XR and leaves deleting its
composed resources to Kubernetes, so `render` deletes nothing. With
`--enable-function-controlled-deletion`, `render` uses the deletion policy
recorded in the XR's `status.crossplane.deletionPolicy`, or the Composition's
`deletionPolicy` if the XR has none recorded. Legacy XRs always use
`Background`.

| `deletionPolicy` | What `render` does |
| ---------------- | ------------------ |
| `Background` (default) | Deletes nothing, as without the flag. |
| `Foreground` | Deletes the observed composed resources. |
| `Pipeline` | Runs the function pipeline and deletes the observed composed resources it no longer desires. |

Crossplane only deletes composed resources the XR controls. `render` treats
observed resources without a controller reference as controlled by the XR.

Use `--include-deleted-resources` to print the composed resources Crossplane
deleted, as resources of `kind: DeletedResource`.

Deleting an XR can take several reconciles. Crossplane keeps the
`composite.apiextensions.crossplane.io` finalizer on the XR until it's done
deleting it. To render the next reconcile, pass the output of the previous
render as `--observed-resources`. `render` ignores the XR and the documents of
`apiVersion: render.crossplane.io/v1beta1` in it, so to carry the XR forward, for
example a status your functions record, pass the rendered XR as the input XR
too. The output holds what Crossplane applied to the composed resources, without
their status, so add any status your functions read.

Function-controlled deletion requires Crossplane v2.5.0 or later.

## Required (extra) resources

Required resources let a Composition request Crossplane objects on the cluster
that aren't part of the Composition. Pass them with `--required-resources`
(`-e`), a YAML file or directory of YAML files of resources to mock. Use this
with a Function like
[function-extra-resources](https://github.com/crossplane-contrib/function-extra-resources)
or the built-in support in
[function-go-templating](https://github.com/crossplane-contrib/function-go-templating?tab=readme-ov-file#extraresources).

## Examples

Simulate creating a new XR:

```shell
crossplane composition render xr.yaml composition.yaml functions.yaml
```

Simulate updating an XR that already exists:

```shell
crossplane composition render xr.yaml composition.yaml functions.yaml \
  --observed-resources=existing-observed-resources.yaml
```

Simulate deleting an XR using its Composition's deletion policy:

```shell
crossplane composition render xr.yaml composition.yaml functions.yaml \
  --observed-resources=existing-observed-resources.yaml \
  --enable-function-controlled-deletion --include-deleted-resources
```

Pin the Crossplane version used for rendering:

```shell
crossplane composition render xr.yaml composition.yaml functions.yaml \
  --crossplane-version=v2.3.0
```

Use a local crossplane binary instead of Docker:

```shell
crossplane composition render xr.yaml composition.yaml functions.yaml \
  --crossplane-binary=/usr/local/bin/crossplane
```

Pass context values to the Function pipeline:

```shell
crossplane composition render xr.yaml composition.yaml functions.yaml \
  --context-values=apiextensions.crossplane.io/environment='{"key": "value"}'
```

Pass required resources Functions in the pipeline can request:

```shell
crossplane composition render xr.yaml composition.yaml functions.yaml \
  --required-resources=required-resources.yaml
```

Pass OpenAPI schemas for Functions that need them:

```shell
crossplane composition render xr.yaml composition.yaml functions.yaml \
  --required-schemas=schemas/
```

Pass credentials to Functions in the pipeline that need them:

```shell
crossplane composition render xr.yaml composition.yaml functions.yaml \
  --function-credentials=credentials.yaml
```

Override function annotations for a remote Docker daemon:

```shell
DOCKER_HOST=tcp://192.168.1.100:2376 crossplane composition render xr.yaml composition.yaml functions.yaml \
  -a render.crossplane.io/runtime-docker-publish-address=0.0.0.0 \
  -a render.crossplane.io/runtime-docker-target=192.168.1.100
```

Force all functions to use development runtime:

```shell
crossplane composition render xr.yaml composition.yaml functions.yaml \
  -a render.crossplane.io/runtime=Development \
  -a render.crossplane.io/runtime-development-target=localhost:9444
```

Render using functions from a Configuration package metadata file:

```shell
crossplane composition render xr.yaml composition.yaml \
  -f crossplane.yaml
```
