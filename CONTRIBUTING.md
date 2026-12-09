# Contributing to the Crossplane CLI

Welcome to the Crossplane CLI, and thank you for your interest in contributing.

Please start by reading the [Crossplane contributing document]. The Crossplane
CLI follows the same guidelines and policies as the core Crossplane project,
including coding style. We also use a similar Nix-based development environment.

In particular, we follow Crossplane's [AI policy]. AI usage is assumed and
encouraged when working on the Crossplane CLI, but please familiarize yourself
with the policy to ensure you are engaging respectfully with the project and its
maintainers. As outlined in the policy, maintainers may summarily close pull
requests and issues that do not meet the guidelines.

The CLI maintainers primarily communicate in the [#sig-cli] channel on Slack.

Topics specific to CLI development are covered below.

## The Command Tree

The Crossplane CLI's command tree follows a noun-first structure. This means all
top-level commands are nouns (`cluster`, `composition`, `dependency`) rather
than verbs (`get`, `list`, `generate`). New commands should be added under the
relevant noun, or a new noun if needed. Please feel free to ask on Slack or
propose a new command in an issue if you aren't sure where a new command should
go.

## kong

We use [kong] as our CLI framework. Each command is defined as a struct, in
which fields become subcommands, positional arguments, or flags. Kong's [struct
tags] can be used to control many behaviors, including validation,
auto-completion, and documentation.

## Command Maturity Levels

We have three maturity levels for commands:

- Generally Available (GA): Stable commands that will not be removed or have
  breaking changes made without considerable notice.
- Beta: Commands that are relatively stable and unlikely to be removed, but may
  have breaking changes made in a subsequent minor version.
- Alpha: Experimental commands that may change significantly or be removed at
  any time.

Alpha and beta commands are marked as such using a custom kong struct tag,
`maturity:"alpha"` or `maturity:"beta"`. These struct tags control two things:

1. Alpha commands are hidden from the help output by default. Users must enable
   showing alpha commands in their CLI configuration file.
2. Alpha and beta commands automatically have notes added to their help text
   indicating the maturity level and what it means.

If a command is not tagged with a maturity level, it will inherit from its
parent in the command tree. This means that if you're introducing a whole tree
of commands into beta, only the parent needs to be tagged. Commands without a
maturity level anywhere in their tree are considered GA.

Note that in the past alpha and beta commands were put under separate command
trees (`crossplane alpha` and `crossplane beta`). We have moved away from this
scheme in order to help keep the command tree and codebase more stable as
commands mature.

## Embedded Documentation

The CLI is self-documenting. Short descriptions for commands and flags should be
added using kong struct tags. Longer help should be returned by each command's
`Help()` method. This help should be formatted using markdown, which we render
in the console using the [glamour] library.

The `crossplane generate-docs` command is used to generate CLI reference
documentation for [docs.crossplane.io]. Markdown returned by each command's
`Help()` is embedded nearly verbatim into this documentation. Please observe the
following guidelines in order to make the docs look as good as possible:

- Don't put a top-level heading on your Markdown-formatted detailed help. An
  appropriate heading will be added automatically in both terminal usage and
  docs generation.
- Use level 2 headings (`##`) and below for sections in your help text. These
  will render correctly in the terminal, and be adjusted as needed by the
  `generate-docs` command to ensure the documentation page is properly
  structured.
- Use inline code and code blocks for commands, flags, arguments, etc. This
  looks good when rendered, and avoids spelling and grammar false positives.

If in doubt about whether your help will look good, you can easily check your
work by generating the docs locally:

```shell
# Clone the docs repository.
git clone https://github.com/crossplane/docs.git
cd docs

# Generate the docs.
crossplane generate-docs -o content/cli/master/command-reference.md

# Build the docs and serve them locally for preview.
hugo serve
```

### The `vale` Linter

The Crossplane documentation uses [vale] to enforce spelling and style
guidelines. This repository includes a CI check that generates documentation and
runs `vale` using the configuration from [crossplane/docs] to ensure that our
generated documentation does not trigger any warnings or errors.

It is sometimes unavoidable to have help text that triggers vale warnings or
errors. For example, the heading for the help section about the `crossplane
config` command includes the word "config" outside a code block, causing vale to
suggest that we replace it with "configuration". For these situations, it is
possible to temporarily disable specific vale rules in two ways:

1. If the problem is in detailed Markdown help, use [vale Markdown comments].
2. If the problem is in help generated by kong (command names, flag
   descriptions, etc.), use our custom `novale:"..."` kong tag. This will result
   in a Markdown comment of the form `<!-- vale ... = NO -->` being generated at
   the top of the relevant command's documentation section with a matching `=
   YES` comment at the bottom.

In both cases, please scope vale overrides as tightly as possible and ensure all
rules are re-enabled after the problematic section. Prefer to disable specific
matches rather than whole rules, and rules rather than whole styles.

## Design Docs

The design docs under `design/` are maintained by hand, and drift quickly if
they aren't updated alongside the code. When a change touches behavior that a
design doc describes, update that doc in the same PR, including its diagrams.
Diagrams are inline `mermaid` code blocks, which GitHub renders; there are no
separate diagram files or images to regenerate.

The diff engine behind the `simulate` commands is described in the [diff engine
design]. Before completing a change, check these triggers and update the
matching section and figure:

| Code change | Update |
|---|---|
| Interface in `internal/diff/diffprocessor/` (`DiffProcessor`, `CompDiffProcessor`, `DiffCalculator`, `ResourceManager`, `SchemaValidator`, `FunctionProvider`): added, removed or renamed methods, or changed signatures | §6, the relevant interface block; Figures 1 and 3 |
| New or removed client in `internal/diff/client/` | §5.2.4, §6.9; Figures 1 and 6 |
| Renderer or report model change (`internal/diff/renderer/`, `internal/diff/result/`), or to how `internal/simulate/` presents the report (`result.go`, `report.go`, the `-o` formats and the error contract) | §6.8; Figure 5 |
| New, renamed or removed `simulate` flag (`internal/simulate/flags.go`) or `simulate` command | §8.1 examples; if it sets a `ProcessorOption`, §6.1.2 |
| Package layout: new or removed package under `internal/diff/`, or a moved engine dependency in `internal/simulate/`, `internal/diffserver/` or `internal/containerruntime/` | §12.1 |
| The iterative render loop, eventual-state behavior, or how `RequiredResources` / `RequiredSchemas` are consumed | §9.5.6, especially §9.5.6.2 |
| Behavior change in a domain component without a signature change (for example the schema-validation backend, defaulting, or which errors propagate) | The relevant §6 narrative; if it touches a shared CLI package (`pkg/render`, `pkg/load`, `pkg/validate`), the matching §9.5.x block |
| Workflow change: the `simulate` entry path (`internal/simulate/run.go`), nested-XR handling, the two-phase diff, cleanup semantics, claim handling | §7; Figure 7 |
| Provider plans or diff servers (`internal/simulate/xrplan.go`, `internal/diffserver/`) | The [simulate one-pager]; §6.8 if the report model changes |
| New integration-test category or edge case (`cmd/crossplane/{xr,composition,project}/integration*_test.go`, `internal/testutils/integration/`) | §4 |
| A future-work item ships, or a new follow-up is identified | §10 |
| How fixtures are written or applied in `internal/testutils/integration/` (what the harness derives, a new `Setup` field, the CRD sources) | [The Diff Engine](#the-diff-engine) in this file |

Keep section numbers stable so this table stays accurate. If a section moves,
update this table in the same PR.

## The Diff Engine

The [diff engine design] states the engine's principles in §1.2: accuracy over
convenience, errors that fail only their composite, and errors that stay
machine-readable. Changes to `internal/diff/` and its tests follow from them.

### Code

- Support both Crossplane v1 and v2 composites. Read a composite's Crossplane
  fields at both the v2 `spec.crossplane.*` and the legacy `spec.*` path, as
  `getCrossplaneRefPaths` in `internal/diff/client/crossplane` does. An unset
  `compositionUpdatePolicy` is `Automatic` (`XRUpdatePolicy`).
- Handle empty strings, nil maps and missing fields explicitly. A missing field
  and a malformed one are different cases, and only the first may default.
- Mock the engine's clients in unit tests with the builders in
  `internal/diff/testutils/mock_builder.go`. Extend a builder rather than
  writing a local mock.

### Integration Tests

The integration suites of `xr`, `composition` and `project` run the real
command against an envtest cluster that `integration.Start` sets up from an
`integration.Setup` (`internal/testutils/integration/`). envtest runs no
Crossplane controllers, so a fixture must look like reconciled cluster state.
The harness derives most of that state, and these rules keep the rest true to
a real cluster. Run the suites with `nix run .#integration-test`.

**XR and claim CRDs are generated, not written.** For every XRD in a case's
`SetupFiles`, the harness generates the XR and claim CRDs with `CRDsForXRD`, as
Crossplane would. To give an XR a field, add it to the XRD fixture. Don't
declare Crossplane's machinery fields (`compositionRef`, `resourceRefs`,
`spec.crossplane` and so on) in an XRD unless that is what the case tests. The
`crds/` directories under `internal/testutils/integration/testdata/` hold only
plain CRDs no XRD defines, such as the managed-resource stand-ins; the harness
fails if a CRD there is also generated. Crossplane's own CRDs come from
`CROSSPLANE_CRDS_DIR` (`PinnedCrossplaneCRDsDir`), which
`nix/crossplane-crds.nix` fills at the version `go.mod` pins.

**Composed resources go in `CrossplaneManagedResources`.** List each existing
XR with what it composes, using `integration.Composes(xrFile, composed...)`,
or a `HierarchicalOwnershipRelation` for nested XRs. The harness applies each
composed resource under Crossplane's field manager, gives it a controller
reference to the XR, and adds it to the XR's `resourceRefs`, which is what
ownership, adoption and removal detection read. Set `XRDAPIVersion` to
`XRDV1` for a v1 XRD; the harness fails if the apiserver prunes the refs. Put a
composed resource in `SetupFiles` only when it deliberately has no controlling
XR, and say why in a comment. Each file holds one resource.

**The harness derives what Crossplane writes.** Before it creates a fixture,
`crossplaneDefaults.fill` adds what the fixture leaves out: an XR's
`crossplane.io/composite` label, the claim labels on a claim's backing XR, the
same labels on what an XR composes, the `compositionRevisionRef` of an XR that
names a Composition but no revision or revision selector, and a
CompositionRevision's name and hash label. `reconcileCompositionRevisions` then
gives each revision a controller reference to its Composition and creates the
current revision no fixture declares. A value the fixture sets always wins, so
set one only to model a state Crossplane would not leave, such as a Manual XR
pinned to an older revision, and say why in a comment. Don't write a field the
harness would derive with the same value.

**A reconciled XR names its Composition** in `compositionRef`, at the path its
XRD version uses. Give a revision fixture the `crossplane.io/composition-name`
label and no name, and declare one only to model history (an older spec, or a
revision number above 1). An input XR stays as a user would write it: the
harness fills in setup fixtures only.

**Fixtures carry what a real client would add.** Setup fixtures are created as
written, so nothing in the suites carries a field only a client adds, such as
the `kubectl.kubernetes.io/last-applied-configuration` annotation of a
client-side `kubectl apply`. When a code path depends on such a field, declare
it in the fixture, as `original-composition-kubectl-applied.yaml` and
`CompositionAppliedWithKubectlEvaluatesXRs` in `cmd/crossplane/composition`
do. Use `FieldManagerApplies` when the case depends on which manager owns a
field.

**Check access with `RbacRules`.** A `simharness` case that sets them runs the
command again as a user bound to only those rules, and fails if the output
differs from the admin's. `simharness.LeastPrivilegeRules` is the role for the
testdata types.

**Assert machine output.** Prefer `ExpectedStructured`, built with
`simtest.Expect()` (`internal/simulate/simtest`) and run with `OutputFormat:
"json"`, over pinning the human text with `ExpectedOutput`. Pin human text only
in a case about how it renders.

**Orphaned envtest servers are reaped.** A run that times out or is killed
leaves its `kube-apiserver` and `etcd` running. Each integration suite's
`TestMain` calls `integration.ReapOrphanedEnvtest`, which kills the envtest
servers whose parent is PID 1. Call it from any new suite's `TestMain`. Under a
subreaper such as `systemd --user`, orphans are not reparented to PID 1, so it
doesn't see them.

<!-- Named links -->

[Crossplane contributing document]: https://github.com/crossplane/crossplane/tree/main/contributing
[AI policy]: https://github.com/crossplane/crossplane/tree/main/AI_POLICY.md
[#sig-cli]: https://crossplane.slack.com/archives/C08V9PMLRQA
[kong]: https://pkg.go.dev/github.com/alecthomas/kong
[struct tags]: https://pkg.go.dev/github.com/alecthomas/kong#readme-supported-tags
[glamour]: https://pkg.go.dev/github.com/charmbracelet/glamour
[docs.crossplane.io]: https://docs.crossplane.io/latest/cli/command-reference/
[vale]: https://vale.sh
[vale Markdown comments]: https://vale.sh/docs/formats/markdown#comments
[crossplane/docs]: https://github.com/crossplane/docs
[diff engine design]: design/design-doc-diff-engine.md
[simulate one-pager]: design/one-pager-cli-simulate.md
