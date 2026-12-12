The `resource validate` command validates the provided Crossplane resources
against the schemas of the provided extensions (XRDs, CRDs, Providers,
Functions, and Configurations). It uses the Kubernetes API server's validation
library plus other checks such as unknown-field detection, a common source of
difficult-to-debug Crossplane issues.

The `validate` command downloads any Providers or Configurations provided as
extensions, and loads their CRDs before validation. If `--cache-dir` isn't set,
it defaults to `~/.crossplane/cache`. Clean the cache before downloading schemas
with `--clean-cache`.

All validation happens offline using the Kubernetes API server's validation
library, without requiring a Crossplane instance or control plane.

`crossplane resource validate` supports validating:

- A managed or composite resource against a Provider or XRD schema.
- The output of `crossplane composition render`.
- An XRD's [Common Expression Language](https://kubernetes.io/docs/reference/using-api/cel/)
  (CEL) rules.
- Resources against a directory of schemas.

## Validate resources against a schema

When validating against a Provider, the command downloads the Provider package
to `--cache-dir`. Access to a Kubernetes cluster or Crossplane pod isn't
required as `validate` downloads the Provider extracts it locally.

Create a Provider manifest:

```yaml
apiVersion: pkg.crossplane.io/v1
kind: Provider
metadata:
  name: crossplane-contrib-provider-aws-iam
spec:
  package: xpkg.crossplane.io/crossplane-contrib/provider-aws-iam:v2.0.0
```

Provide a managed resource to validate:

```yaml
apiVersion: iam.aws.m.upbound.io/v1beta1
kind: AccessKey
metadata:
  namespace: default
  name: sample-access-key-0
spec:
  forProvider:
    userSelector:
      matchLabels:
        example-name: test-user-0
```

Run validate with both files:

```shell
crossplane resource validate provider.yaml managedResource.yaml
```

## Validate render output

Pipe the output of `crossplane composition render` to `validate` to validate
complete Crossplane resource pipelines, including XRs, Compositions, and
Functions. Use `--include-full-xr` on `render`, and `-` (read stdin) on
`validate`:

```shell
crossplane composition render xr.yaml composition.yaml func.yaml --include-full-xr | \
    crossplane resource validate schemas.yaml -
```

<!-- vale Google.Headings = NO -->
## Validate Common Expression Language rules
<!-- vale Google.Headings = YES -->

XRDs can define
[validation rules](https://kubernetes.io/docs/tasks/extend-kubernetes/custom-resources/custom-resource-definitions/#validation-rules)
in CEL via `x-kubernetes-validations`. `validate` evaluates them:

```yaml
apiVersion: apiextensions.crossplane.io/v1
kind: CompositeResourceDefinition
metadata:
  name: myxrs.example.crossplane.io
spec:
  # ... versions[].schema.openAPIV3Schema:
  #   spec:
  #     x-kubernetes-validations:
  #       - rule: "self.minReplicas <= self.replicas && self.replicas <= self.maxReplicas"
  #         message: "replicas should be in between minReplicas and maxReplicas."
```

## Validate against a directory of schemas

`validate` can also take a directory of schema YAML files to use for
validation. It ignores any files with extensions other than `.yml` or `.yaml`.

```plaintext
schemas/
├── platform-ref-aws.yaml
├── providers/
│   └── provider-aws-iam.yaml
└── xrds/
    └── xrd.yaml
```

```shell
crossplane resource validate schemas/ resources.yaml
```

## Validate using project dependencies

When run inside a project, `validate` also uses the project's dependencies as
schema sources, so there's no need to copy CRDs locally or list packages as
extensions by hand. It autodetects `crossplane-project.yaml` (or a
`crossplane.yaml` package metadata file) in the working directory; use
`--project-file`/`-f` to point at one elsewhere.

Add dependencies with `crossplane dependency add`:

```shell
# A Crossplane package: validated via the package cache.
crossplane dependency add xpkg.crossplane.io/crossplane-contrib/provider-aws-iam:v2.0.0

# CRDs of non-Crossplane operators, from a URL, git repository, or local path.
crossplane dependency add https://raw.githubusercontent.com/CustomResourceDefinition/catalog/main/crds/argoproj.io/appproject_v1alpha1.yaml
crossplane dependency add ./crds
```

Then validate rendered resources against them:

```shell
crossplane composition render xr.yaml composition.yaml --include-full-xr | \
    crossplane resource validate apis/ -
```


## Examples

Validate resources against extensions in extensions.yaml:

```shell
crossplane resource validate extensions.yaml resources.yaml
```

Validate resources in a directory against extensions in another directory:

```shell
crossplane resource validate crossplane.yaml,extensionsDir/ resourceDir/
```

Pin the Crossplane image version used during validation:

```shell
crossplane resource validate extensions.yaml resources.yaml \
  --crossplane-image=xpkg.crossplane.io/crossplane/crossplane:v1.20.0
```

Skip success log lines (only print problems):

```shell
crossplane resource validate extensionsDir/ resourceDir/ --skip-success-results
```

Emit machine-readable results (JSON or YAML) for piping to `jq`, scripts, or
CI systems. The structured payload includes per-resource status and
field-level error details:

```shell
crossplane resource validate extensionsDir/ resourceDir/ --output json | jq .
```

Validate the output of render against extensions in a directory:

```shell
crossplane composition render xr.yaml composition.yaml func.yaml --include-full-xr | \
    crossplane resource validate extensionsDir/ -
```

Use a custom cache directory and clean it before downloading schemas:

```shell
crossplane resource validate extensionsDir/ resourceDir/ --cache-dir .cache --clean-cache
```
