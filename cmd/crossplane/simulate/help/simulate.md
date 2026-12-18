This command previews what applying one or more managed resources would do,
without applying anything: which resources it would create, which fields it
would change, and, most importantly, which changes the provider could only
apply by destroying and recreating the external resource.

For each input resource the CLI fetches the live managed resource from the
cluster, if one exists, and asks the provider itself for the verdict: it runs
the provider's package image locally as a diff server (a stateless,
credential-free gRPC service upjet-based providers serve) and sends it the
desired and live state. The provider computes its own diff, so the preview
includes replacement detection, values known only after apply, and redacted
sensitive values. A resource with no live counterpart plans as a create.

This command takes managed resources. To simulate composite resources or
claims, use `crossplane xr simulate`; to simulate Compositions, use
`crossplane composition simulate`; to simulate a project, use
`crossplane project simulate`.

The command connects to the cluster in your current Kubernetes context, or the
one `--context` names. Use `--as`, `--as-group`, and `--as-uid` to simulate as
another user.

You must set `-f` (`--filename`). It names a file, or a directory of YAML
files, of managed resources to simulate. Give a comma-separated list for more;
`-f -` reads standard input.

`--field-manager` and `--server-side` say how to apply the input managed
resources, as `kubectl apply`'s flags of the same names do, so an approximate
plan shows the fields that applying them would remove. Unset, they're inferred
from each one's `managedFields` and `kubectl.kubernetes.io/last-applied-configuration`
annotation, as `crossplane xr simulate` infers them. When the command can't
tell which field manager applies them and falls back to an approximate plan, it
warns on stderr that the removals shown are a best guess from every candidate
field manager's fields and may not match the real apply. The flags also apply to input managed
resources that Crossplane composed.

Which providers run as diff servers comes from the current kubeconfig context
by default: the CLI follows each resource's kind to the provider that
installed it on the cluster, so the preview matches the provider versions
actually serving those resources. --providers overrides that discovery with
a file of Provider manifests (like render takes Function manifests), for
example to preview how a provider version that isn't installed yet would
treat existing resources. The manifests also carry per-provider runtime
annotations (`simulate.crossplane.io/runtime-docker-publish-address` and
`simulate.crossplane.io/runtime-docker-target`) for Docker setups where the
published port isn't reachable on the address the daemon reports.

A provider manifest can also opt out of Docker with
`simulate.crossplane.io/runtime: Development`, like render's per-function
runtime annotation: the CLI connects to a diff server you already run, from
source or under a debugger, at the gRPC target in
`simulate.crossplane.io/runtime-development-target` (default `localhost:9099`,
upjet's default `--address`). The CLI fetches no package for such a provider,
so its manifest declares the API groups its server serves in
`simulate.crossplane.io/runtime-development-api-groups`, comma-separated;
legacy and namespaced (`.m.`) groups are distinct and both need listing.
Resources in those groups route to it unless another provider's package ships
a CRD for their exact kind. A Development provider ignores `spec.package` and
the `runtime-docker-*` annotations, and Docker isn't needed at all when every
provider in the file is one.

Not every provider serves diffs. A provider package declares the capability
in its metadata, and a resource whose provider serves no diff server (or
whose diff server can't compute a diff for it) still appears in the preview
with an approximate client-side comparison, marked [?], rather than failing
the run or dropping out of the preview.

Nothing simulate does writes to the cluster or the cloud: it reads the
cluster with your kubeconfig and RBAC, and the diff servers run locally with
no credentials and no cluster access.

Each run starts its own diff servers, named
`crossplane-diff-server-DIGEST-SUFFIX`, and removes them when it exits.

Diff server startup takes seconds per provider image. In an
edit-simulate-edit loop, annotate a provider manifest with
`simulate.crossplane.io/runtime-docker-cleanup: Orphan` to leave its
container, named `crossplane-diff-server-DIGEST`, running for every later run
with the annotation to share. No run removes it, including a later run without
the annotation, which starts its own server instead. Remove kept containers
with:

```shell
docker rm -f $(docker ps -aq --filter label=simulate.crossplane.io/cleanup=Orphan)
```

If a run exits before it cleans up (for example because of `kill -9`), the next
`crossplane resource simulate` run that starts a diff server container, or
`crossplane composition render` or `crossplane operation render` run, removes
what it left, except kept containers. A run whose providers are all
Development starts no containers, so it doesn't. This doesn't apply to runs
started with `--session-id`, to runs on Windows, or to a different
`DOCKER_HOST`.

The CLI caches provider packages in `--cache-dir`, which defaults to
`$CROSSPLANE_XPKG_CACHE` or the same xpkg cache directory as
`project simulate` and `render`.

The `-o` flag picks the output format:

- `plan`, the default, prints each resource's field-level plan, including
  the resources it leaves unchanged. A resource whose live object isn't
  healthy before apply gets a `⚠` line under its header: `failing` (its Synced
  condition is False), `not ready` (its Ready condition is False) or `paused`
  (it carries the `crossplane.io/paused: "true"` annotation, whatever its
  conditions), with the condition's reason and message. A `Health:` line
  after the `Plan:` line counts them, and doesn't appear when every resource
  is healthy. The CLI cuts messages to one line; `--full-messages` prints them in
  full, wrapped to the terminal width (at most 120 columns; 100 when output
  isn't a terminal) and indented.
- `json` and `yaml` print the same plans as a structured result, for CI and
  other tools, with messages always in full. Each plan with a live object
  carries its `health`: `health.state` is `failing`, `notReady`, `paused` or
  `healthy`, with the `synced` and `ready` conditions the CLI read it from. A
  plan has no `health` when there is no live object, as for a create.
  `summary.health` counts the resources that are `failing`, `notReady` or
  `paused`; `unhealthyComposites` is always 0, because this command takes no
  composite resources.

The command exits with one of these statuses, so a CI pipeline can gate on
the result:

- 0: the simulation succeeded, found no changes, and no resource was failing.
- 1: the simulation failed, including when the CLI couldn't plan a resource
  (its error is in the output).
- 3: the simulation succeeded and found changes: a plan would create,
  update, delete or replace a resource.
- 4: the simulation succeeded, found no changes, and a resource was failing
  (Synced=False) before apply. A resource that's only not ready, or is
  paused, doesn't set it.
- 7: the simulation succeeded, found changes, and a resource was failing:
  3 and 4 combined.
- 80: a flag was unknown or its value wasn't valid, so the command simulated
  nothing.
- 130: something, such as Ctrl+C, interrupted the simulation.

An error wins over what the simulation found: 130 over 1, and either of them
over 3, 4 and 7. Without an error, the status adds 4 for a failing resource
to 3 for changes, so 3 and 7 both mean changes, and 4 and 7 both mean a
failing resource.
