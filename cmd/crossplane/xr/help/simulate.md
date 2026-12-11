The `xr simulate` command previews how applying changed composite resources or
claims would change a cluster. It renders each one with the Composition the
cluster selects for it and the functions installed in the cluster, and shows
the difference from what's in the cluster. It doesn't change the cluster.

> **Important:** Although it doesn't change the cluster, this command needs
> `create` and `patch` permission on the resources it renders. It checks each
> rendered resource with a server-side dry-run request, and Kubernetes
> authorizes a dry-run request like a real one. It also needs read access to
> the cluster's Crossplane resources, and Docker to run functions. Use `--as`,
> `--as-group`, and `--as-uid` to simulate as another user.

The command connects to the cluster in your current Kubernetes context, or the
one `--context` names.

You must set `-f` (`--input`). It names a file, or a directory of YAML files,
of composite resources or claims to simulate. Give a comma-separated list, or
repeat it, for more; `-f -` reads standard input. Every resource in them
must be a kind an XRD in the cluster defines as a composite resource or claim;
to simulate a Composition, use `crossplane composition simulate`, to simulate a
project, use `crossplane project simulate`, and to simulate managed resources
directly, use `crossplane resource simulate`. The command simulates a claim as
its composite resource, and lists its result under the claim's name. It
simulates a claim or namespaced composite resource with no `metadata.namespace`
in the current context's namespace, as `kubectl apply` would.

The command renders each one with the Composition Crossplane would select for
it: its XRD's `enforcedCompositionRef`, then its `compositionRef`, its
`compositionSelector`, its XRD's `defaultCompositionRef`, then the only
Composition of its type. A `compositionSelector` with no labels skips the
`defaultCompositionRef`, as in Crossplane; Crossplane then picks any Composition
of the type at random, so the simulation needs it to be the only one. A
`compositionSelector` label with an empty value matches only a Composition
carrying that label empty, as a Kubernetes label selector does. The command reads
the composite's fields where its XRD's scope puts them: only under `spec` for a
`LegacyCluster` XRD, as a v1 XRD is, otherwise under `spec.crossplane`, then
`spec`.

Functions come from the cluster. `--cache-dir` sets where the CLI caches
provider package contents.

