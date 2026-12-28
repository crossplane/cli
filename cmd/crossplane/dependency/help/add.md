The `dependency add` command adds a dependency to a Crossplane Project metadata
file and generates language bindings (schemas) for the dependency package's
CRDs.

## Dependency types

Projects support three kinds of dependencies:

- Crossplane packages from an OCI registry (xpkgs).
- Arbitrary CRDs fetched from an HTTP(S) URL or a Git repository, or read from
  a file or directory inside the project.
- Kubernetes core APIs.

An xpkg dependency may be either a runtime dependency (the default) or a
build-time dependency. Runtime dependencies become dependencies of the
Configuration produced by `crossplane project build` or `crossplane project run`
and are thus installed into a cluster with the Configuration. Build-time
dependencies have schemas generated but don't become Configuration
dependencies. Use the `--api-only` flag to add a build-time xpkg dependency.

Non-xpkg dependencies are always build-time dependencies.

Git dependencies fetched over HTTPS can authenticate using `--git-token` and
`--git-username`. Prefer the `CROSSPLANE_GIT_TOKEN` and
`CROSSPLANE_GIT_USERNAME` environment variables to avoid exposing credentials
in shell history. The username defaults to `x-access-token`. Credentials aren't
saved in the project file.

You can specify a local dependency as a path that starts with `./`, `../` or
`file://`; the command treats anything else as a package reference. It resolves
the path against the current working directory, so `../` is only useful when
running the command from a subdirectory of the project. It must resolve to a
location inside the project directory, and the command stores it in the project
file relative to it. If it's a directory, the command uses every CRD (and XRD)
found in it and ignores other files. `crossplane project build` and `crossplane
dependency update-cache` regenerate schemas when the contents change.

## Package metadata files

The command can also add a dependency to package metadata (`crossplane.yaml`) of a Configuration, Provider, or Function.
When `-f` isn't set, it uses `crossplane-project.yaml` in the current directory if present,
otherwise `crossplane.yaml`.
Package metadata only supports runtime xpkg dependencies, which the command adds to `spec.dependsOn`.
Kubernetes, Crossplane, CRD (including local), and `--api-only` dependencies require a project file.
Use `--schemas-dir` to choose the output directory for schemas (default `schemas`), and
`--schema-languages` to generate only some languages (default all).

## Examples

Retrieve the latest available semantic version of `provider-aws-eks`, generate
schemas for its CRDs, and add it to the project as a runtime dependency:

```shell
crossplane dependency add xpkg.crossplane.io/crossplane-contrib/provider-aws-eks
```

Retrieve the latest available version greater than `v1.1.0` of
`provider-gcp-storage`, generate schemas for its CRDs, and add it to the project
as a build-time only dependency:

```shell
crossplane dependency add --api-only 'xpkg.crossplane.io/crossplane-contrib/provider-gcp-storage:>v1.1.0'
```

Generate schemas for the core resources from Kubernetes v1.33.0 and add it to
the project as a build-time dependency:

```shell
crossplane dependency add k8s:v1.33.0
```

Generate schemas for the Crossplane core APIs from Crossplane v2.1.4, for
example Compositions and CompositeResourceDefinitions, and add it to the
project as a build-time dependency:

```shell
crossplane dependency add crossplane:v2.1.4
```

Generate schemas for a specific CRD from an HTTP URL and add it to the project
as a build-time dependency:

```shell
crossplane dependency add https://raw.githubusercontent.com/cert-manager/cert-manager/refs/heads/master/deploy/crds/cert-manager.io_certificaterequests.yaml
```

Generate schemas for CRDs from a specific subdirectory of a git repository and
add it to the project as a build-time dependency:

```shell
crossplane dependency add https://github.com/kubernetes-sigs/cluster-api \
    --git-ref=release-1.11 --git-path=config/crd/bases
```

Generate schemas for CRDs vendored in a directory of the project, or for a
single CRD file, and add them to the project as build-time dependencies:

```shell
crossplane dependency add ./vendor/crds
crossplane dependency add ./vendor/crds/example.com_things.yaml
```
