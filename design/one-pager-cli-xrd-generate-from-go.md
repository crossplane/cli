# Generating XRDs from Go types

* Owner: Christopher Haar (@haarchri)
* Reviewers: Adam Kasztenny(@adamkasztenny)
* Status: Draft

## Background

The CLI generates XRDs from an example composite resource (`xrd generate`,
the default `--from xr` mode) and from SimpleSchema documents
(`--from simpleschema`). Both are good for getting started, but neither is a
comfortable authoring format for a large API: an example XR can't express
validation, defaults or docs, and SimpleSchema covers only part of OpenAPI.

Teams that come from Kubernetes controller development already know how to
author APIs as Go types with kubebuilder markers, and controller-gen turns
those into CRDs. [crossplane-contrib/xrd-gen][xrd-gen] proved the demand for
the same workflow targeting XRDs. It ships its own `+xrd-gen:` marker
vocabulary and its own `go/ast` parser, which means it reimplements, and has
to keep up with, everything controller-tools already does: type traversal,
schema generation, validation markers, CEL rules, defaults.

## Proposal

Add `--from go` to `crossplane xrd generate`. The positional argument becomes
a Go package directory relative to the project root (with `/...` to recurse).
Every root kind — a type embedding `metav1.TypeMeta` and `metav1.ObjectMeta` —
produces one v2 XRD, written through the same path, `--replace` and `--plural`
logic as the existing modes.

Instead of a custom marker vocabulary and parser, use
`sigs.k8s.io/controller-tools` as a library. Standard kubebuilder markers
drive the schema, names, scope, versions, printer columns and metadata,
exactly as they do for CRDs. The generated CRD is then converted to a v2 XRD:
only `spec` and `status` survive in the schema, the storage version becomes
the referenceable version, and fields Crossplane injects into XR CRDs (derived
from crossplane-runtime's `xcrd` package, e.g. `spec.crossplane` and
`status.conditions`) are stripped with a warning. Only what kubebuilder cannot
express gets a new `+crossplane:xrd:` type-level marker:
`defaultCompositionRef`, `enforcedCompositionRef` and
`defaultCompositionUpdatePolicy`.

The Go types are an authoring format, like SimpleSchema; the generated XRD is
the source of truth. The types are only loaded, never compiled into a
function, so they need no DeepCopy methods — they only have to type-check.
Functions keep importing the generated models from `schemas/`.

Generated XRDs carry an `xrd.crossplane.io/generated-from` annotation naming
their source package. `--check` regenerates in memory and compares
semantically with the files on disk, reporting drift, missing files and
orphans (XRDs whose kind no longer exists in the source package) without
writing anything, for CI and pre-commit hooks. A follow-up can teach
`project build` to run the same check and fail on drift, so a package never
ships an XRD that disagrees with its Go source.

Out of scope: legacy v1 XRDs, claims and `LegacyCluster` scope, DeepCopy
generation, and migration tooling for `+xrd-gen:` markers.

[xrd-gen]: https://github.com/crossplane-contrib/xrd-gen
