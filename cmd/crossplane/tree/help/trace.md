The `resource trace` command traces a Crossplane resource (Claim, Composite, or
Managed Resource) to give a detailed view of its relationships and help
troubleshoot compositions.

The command requires a resource type and a resource name:

```shell
crossplane resource trace <resource kind> <resource name>
```

Kubernetes-style `<kind>/<name>` input works too: for example, `crossplane
resource trace example.crossplane.io/my-xr`.

You can further specify the kind as `TYPE[.VERSION][.GROUP]` if needed; for
example, `mykind.example.org` or `mykind.v1alpha1.example.org`.

By default, `crossplane resource trace` uses the Kubernetes configuration at
`~/.kube/config`. Override with the `KUBECONFIG` environment variable.

## Output options

By default, `trace` prints to the terminal as a tree, truncating the `Ready` and
`Status` messages to 64 characters.

Change the format with `-o` (`--output`): `wide`, `json`, `yaml`, `dot` (for
a [Graphviz](https://graphviz.org/docs/layouts/dot/) graph), or
`custom-columns=<spec>` for user-defined columns.

Set a default format once with the CLI configuration file, so you don't have
to pass `-o` every time:

```shell
crossplane config set trace.output wide
```

The `--output` flag always wins over the configured default.

### Wide output

Use `--output=wide` to print the full `Ready` and `Status` messages even when
they exceed 64 characters, and other kind-specific printer columns.

### Custom columns output

Use `--output=custom-columns=<spec>` to choose the columns yourself, in the
style of kubectl's `custom-columns` output: a comma-separated list of
`HEADER:JSONPATH` pairs, each evaluated against every resource in the tree.
The `NAME` column drawing the tree always comes first. For example, to show
each resource's `Responsive` condition and age:

```shell
crossplane resource trace mykind my-res -n my-ns \
  -o 'custom-columns=SYNCED:.status.conditions[?(@.type=="Synced")].status,READY:.status.conditions[?(@.type=="Ready")].status,RESPONSIVE:.status.conditions[?(@.type=="Responsive")].status,AGE:age(.metadata.creationTimestamp)'
```

JSONPath expressions accept the same relaxed syntax as kubectl:
`metadata.name`, `.metadata.name`, `{metadata.name}`, and `{.metadata.name}`
all work. A column prints `<none>` when its expression matches nothing on a
resource, and multiple matches are comma-separated. As in kubectl, dots in a
map key must be escaped, for example
`.metadata.labels.app\.kubernetes\.io/name`. That works in the bracket
notation too, so to extend the `wide` output's `RESOURCE` column, showing
each resource's name in the composition:

```shell
crossplane resource trace mykind my-res -n my-ns \
  -o "custom-columns=KIND:.kind,RESOURCE:.metadata.annotations['crossplane\.io/composition-resource-name']"
```

Beyond kubectl's syntax, wrap an expression in `age()` to render the matched
timestamp as the time elapsed since it, in the style of `kubectl get`'s `AGE`
column: `AGE:age(.metadata.creationTimestamp)` prints `5m` or `2d`, where a
plain `CREATED:.metadata.creationTimestamp` prints the raw timestamp.

To always trace with your own columns, persist the format in the CLI
configuration file:

```shell
crossplane config set trace.output 'custom-columns=SYNCED:.status.conditions[?(@.type=="Synced")].status,AGE:age(.metadata.creationTimestamp)'
```

### Graphviz dot output

Use `--output=dot` to print a textual
[Graphviz dot](https://graphviz.org/docs/layouts/dot/) graph. Pipe to `dot` to
render an image:

```shell
crossplane resource trace cluster.aws.platformref.upbound.io platform-ref-aws -o dot | dot -Tpng -o graph.png
```

## Print ancestors

By default, `trace` only walks down: from a claim to its XR, and from an XR to
the resources it composes. Use `--show-ancestors` to also walk up from the
requested resource: the tree is re-rooted at its topmost ancestor, climbing
controller owner references (a composed resource is owned by its XR) and, at
the top, the claim a legacy XR is bound to. Each ancestor shows only the path
down to the requested resource, not its other children.

This is useful to see the whole hierarchy a managed resource belongs to, or,
combined with `--show-operations`, the operations that applied changes to one
of its ancestors:

```shell
crossplane resource trace mykind my-res -n my-ns --show-ancestors --show-operations=all
```

The flag has no effect when tracing packages.

## Print connection secrets

Use `--show-connection-secrets` to include connection-secret names alongside the
other resources. Secret values are never printed. Output includes the secret
name and namespace.

## Print related operations

The `--show-operations` flag controls the display of operations
(`ops.crossplane.io`) related to each traced resource:

- `none` (default): hide operations.
- `triggered`: show the WatchOperations watching each resource, with the
  Operations they created in response to changes to it as children.
- `all`: also show the Operations that applied changes to each resource,
  grouped under the CronOperation or WatchOperation that created them, if
  any.

Operations aren't part of the resource tree, they only relate to it, so the
default output marks them with an arrow (`├◀`) pointing at the resource they
relate to. The structured output formats include the relation (`watching`,
`triggered` or `applied`) as a `relation` field instead.

The flag has no effect when tracing packages, or when the cluster doesn't
support operations.

## Print package dependencies

The `--show-package-dependencies` flag controls how the display of package
dependencies:

- `unique` (default): include each required package only once.
- `all`: show every package that requires the same dependency.
- `none`: hide all package dependencies.

## Print package revisions

The `--show-package-revisions` flag controls the display of package revisions:

- `active` (default): show only the active revisions.
- `all`: show all revisions, including inactive ones.
- `none`: hide all revisions.

## Examples

Trace a `MyKind` resource named `my-res` in the namespace `my-ns`:

```shell
crossplane resource trace mykind my-res -n my-ns
```

Trace all `MyKind` resources in the namespace `my-ns`:

```shell
crossplane resource trace mykind -n my-ns
```

Wide format with full errors, condition messages, and kind-specific columns:

```shell
crossplane resource trace mykind my-res -n my-ns -o wide
```

User-defined columns, kubectl custom-columns style:

```shell
crossplane resource trace mykind my-res -n my-ns -o 'custom-columns=KIND:.kind,AGE:.metadata.creationTimestamp'
```

Show connection secret names alongside the resources:

```shell
crossplane resource trace mykind my-res -n my-ns --show-connection-secrets
```

Show all operations related to the resources, for example the WatchOperations
watching them and the Operations that changed them:

```shell
crossplane resource trace mykind my-res -n my-ns --show-operations=all
```

Output a Graphviz dot graph and pipe to dot to generate a PNG:

```shell
crossplane resource trace mykind my-res -n my-ns -o dot | dot -Tpng -o output.png
```

Output all retrieved resources as JSON and pipe to jq for color:

```shell
crossplane resource trace mykind my-res -n my-ns -o json | jq
```

Output debug logs to stderr while piping a dot graph to dot:

```shell
crossplane resource trace mykind my-res -n my-ns -o dot --verbose | dot -Tpng -o output.png
```

Watch a resource continuously until its deletion:

```shell
crossplane resource trace mykind my-res -n my-ns --watch
```
