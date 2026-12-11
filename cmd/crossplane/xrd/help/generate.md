The `xrd generate` command creates a CompositeResourceDefinition (XRD) from an
example Composite Resource (XR), a SimpleSchema document, or Go types annotated
with kubebuilder markers, and writes it into the project's APIs directory.

XR is the default input format; pass `--from simpleschema` to generate an XRD
from a SimpleSchema definition, or `--from go` to generate XRDs from Go types.

## Examples

Generate an XRD from an example Composite Resource (XR) and save it under the
project's APIs directory:

```shell
crossplane xrd generate examples/cluster/example.yaml
```

Generate an XRD with a specific plural form, useful when automatic pluralization
is wrong (for example, "postgres"):

```shell
crossplane xrd generate examples/postgres/example.yaml --plural postgreses
```

Generate an XRD and save it to a custom path:

```shell
crossplane xrd generate examples/postgres/example.yaml --path database/definition.yaml
```

Generate an XRD from a SimpleSchema document:

```shell
crossplane xrd generate apis/network/schema.yaml --from simpleschema
```

## Generate from Go types

With `--from go`, the file argument is a Go package directory relative to the
project root (append `/...` to include all packages below it). Every root kind
in the packages — a type embedding both `metav1.TypeMeta` and
`metav1.ObjectMeta` — produces one XRD:

```shell
crossplane xrd generate apis/xmydb/go/v1alpha1 --from go
crossplane xrd generate apis/xmydb/go/... --from go --replace
```

Standard kubebuilder markers drive the schema, names, scope, versions and
metadata, exactly as they do for CRDs. A minimal package looks like this:

```go
// groupversion_info.go
// +kubebuilder:object:generate=true
// +groupName=example.crossplane.io
package v1alpha1
```

```go
// +kubebuilder:object:root=true
// +kubebuilder:resource:scope=Namespaced,categories=crossplane,shortName=mydb
// +kubebuilder:printcolumn:name="VERSION",type="string",JSONPath=".spec.version"
// +crossplane:xrd:defaultCompositionRef=xmydb-aws

// XMyDB is a database cluster.
type XMyDB struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   XMyDBSpec   `json:"spec"`
	Status XMyDBStatus `json:"status,omitempty"`
}

type XMyDBSpec struct {
	// Version of the database engine.
	// +kubebuilder:default="17.2"
	Version string `json:"version"`
}

type XMyDBStatus struct {
	// Address clients connect to.
	// +optional
	Address string `json:"address,omitempty"`
}
```

Fields that only exist on XRDs are set with `+crossplane:xrd:` markers on the
root type:

| Marker | XRD field |
| --- | --- |
| `+crossplane:xrd:defaultCompositionRef=<name>` | `spec.defaultCompositionRef.name` |
| `+crossplane:xrd:enforcedCompositionRef=<name>` | `spec.enforcedCompositionRef.name` |
| `+crossplane:xrd:defaultCompositionUpdatePolicy=Automatic\|Manual` | `spec.defaultCompositionUpdatePolicy` |

The scope defaults to `Namespaced`; use
`+kubebuilder:resource:scope=Cluster` for a cluster-scoped XR. The storage
version (`+kubebuilder:storageversion`, or the only version) becomes the
referenceable version. Fields Crossplane injects into every composite resource
— such as `spec.crossplane` and `status.conditions` — are dropped from the
schema with a warning if the Go types define them.

The Go types are only used to generate the XRD; the generated XRD is the
source of truth. Functions should import the generated models from the
project's `schemas/` directory, not these types. Keeping the authored types
outside function modules (for example `apis/<name>/go/` with its own `go.mod`)
avoids importing them by accident.

Generated XRDs carry an `xrd.crossplane.io/generated-from` annotation naming
their source package. Use `--check` in CI to verify the XRDs on disk are still
in sync with the Go types without writing anything:

```shell
crossplane xrd generate apis/xmydb/go/v1alpha1 --from go --check
```

`--from go` needs the Go toolchain on PATH, and the module holding the types
must have resolvable dependencies (run `go mod download` if loading fails).
