# The Diff Engine Behind the `simulate` Commands

* Owner: Jonathan Ogilvie (@jcogilvie)
* Reviewers: Crossplane Maintainers
* Status: Accepted

This document was ported from [crossplane-diff]'s design doc when its diff engine moved into this repository. It
covers the engine's internals: how it renders, compares and reports. The commands that reach it, `crossplane xr
simulate`, `crossplane composition simulate` and `crossplane project simulate`, and their user experience are
designed in [Simulating Changes with the Crossplane CLI](one-pager-cli-simulate.md); this document does not repeat
them.

[crossplane-diff]: https://github.com/crossplane-contrib/crossplane-diff

## 1. Introduction

### 1.1 Purpose

The diff engine computes the differences between Crossplane resources in a set of YAML files and the state they would
produce once applied to a live Kubernetes cluster. This is similar to `kubectl diff`, but with specific enhancements for
Crossplane resources, particularly Composite Resources (XRs) and their composed resources.

The engine lives under `internal/diff/`. It was ported from crossplane-diff by copying, not by importing it:
crossplane-diff imports this repository, so importing it back would be an import cycle. It lives in `internal/` on
purpose, because a `pkg/` package would be a public API commitment. Users reach it only through the `simulate`
commands (`cmd/crossplane/{xr,composition,project}/simulate.go`), which share their flags and run loop in
`internal/simulate/` and add provider plans from diff servers (`internal/diffserver/`) on top of the engine's result.

### 1.2 Guiding Principles

The design prioritizes the accuracy of the diff above all; we decline to proceed in the case of errors or ambiguity,
unless that ambiguity is the result of unknowable information (e.g., a dependency in a later pipeline step on the
`status` of an object rendered in an earlier step which will not be populated until the MR is applied by the provider).

To this end, the design reaches into the cluster _extensively_ for any information that is needed to produce a diff,
including functions, compositions, requirements (including environment configs), current state of the XR and any
downstream resources, and XRDs and CRDs for validation.

There is one exception, however, which is that in order to avoid API throttling, we cache resources on first discovery.

**Accuracy over convenience.** The engine never silently carries on past a failure, and never fills a gap with a guess
that could make the diff wrong. Where it must predict what the cluster would do (a CRD default, a revision name), it
says so: an addition the apiserver could not verify carries a `DryRunInfo` (§6.3.3), and a prediction it cannot make is
a warning rather than a made-up value. A field hidden to keep output readable never decides whether a change exists
(§6.8.2).

**Errors fail the composite, not the run.** An error fails the diff of the XR, claim or Composition it belongs to, and
that composite's result carries none of its diffs: `PerformDiff` attaches a composite's diff tree only when the whole
tree rendered. Other inputs still report their results, so one broken XR does not hide the rest of the run, and the run
exits non-zero for the failure. Errors are logged with the resource they belong to.

**Errors are machine-readable.** The processors return their report together with any error, and the command renders
whatever report it gets back, so under `-o json` or `-o yaml` a run whose every input failed still prints a valid
document. Each error appears in that document's `errors`, as a `result.OutputError` (`internal/diff/result`) mapped to
simulate's `Error`, and is printed once to stderr: `Runner.simulate` returns it and `main` prints it. The exit code
ranks an interruption (130) over a tool error (1) over schema validation (2), and without any of them reports changes
(3) and failing resources (4) as bits. §6.8.2 specifies the contract.

### 1.3 Crossplane v2 Support

The engine supports both Crossplane v1 and v2 resource definitions. A key enhancement in Crossplane v2 is the introduction
of namespaced Composite Resource Definitions (XRDs), which allows XRDs to be scoped to either `Cluster` or `Namespaced`.
It handles both scopes:

- **Cluster-scoped XRDs**: Traditional cluster-wide resources that exist at the cluster level
- **Namespaced XRDs**: Resources that are confined to a specific namespace, providing better isolation and multi-tenancy support

The engine reads namespace information directly from the XRs in the input YAML files. (Before the engine sees them, `xr simulate`
gives a claim or namespaced XR that names no namespace the kubeconfig context's namespace, as `kubectl apply` would,
clears the namespace of a cluster-scoped XR, and rejects an input no XRD defines; see `checkComposites` in
`internal/simulate/inputs.go`.) It then:
- Validates that namespaced resources have appropriate namespace settings
- Propagates the XR's namespace to managed resources that don't specify one
- Enforces scope constraints (e.g., namespaced XRs cannot own cluster-scoped managed resources, except for claims)

### 1.4 Scope

The engine enables users to:

- Preview changes before applying them to a cluster
- Visualize differences at multiple levels: both the XR itself and all downstream composed resources
- Support the full Crossplane composition mechanism, including functions
- Handle resource naming patterns (generateName)
- Detect resources that would be removed

## 2. Background

The Crossplane community has [long desired](https://github.com/crossplane/crossplane/issues/1805) a mechanism to
understand the would-be surface area of proposed changes to Crossplane resources. Platform administrators and
application teams would like the ability to review changes before they are applied, especially in GitOps workflows. This
requirement is particularly critical when working with complex compositions that result in multiple managed resources
being created or updated.

Currently, users lack visibility into how changes to Composite Resources (XRs) or their configurations translate to
changes in the underlying Managed Resources (MRs) and ultimately in the external systems. This makes it challenging to
understand the impact of changes, troubleshoot issues, and confidently apply updates to production environments.

## 3. Goals and Non-Goals

### 3.1 Goals

The diff engine aims to:

1. Provide a clear, familiar way to preview changes that would be made to external resources before they are applied
2. Support GitOps workflows by enabling change review within CI/CD pipelines
3. Enhance the debugging experience when working with complex compositions
4. Provide a familiar experience similar to `kubectl diff` or `argocd app diff` for Crossplane resources

### 3.2 Non-Goals

1. Change the cluster: every write the engine sends the apiserver is a dry run
2. Build a GUI for visualizing differences
3. Provide historical tracking of changes over time

### 3.3 User Personas

The engine is designed with several distinct user personas in mind, each with different needs and permission
levels:

#### 3.3.1 CI/CD Pipeline User

**Primary Persona (Current Focus)**

This persona represents automated CI/CD workflows that run in environments with relatively unrestricted permissions:

- Generates diffs for pull request reviews
- Validates changes before deployment
- Typically runs with service account credentials that have broad read access
- Needs reliable, programmatic output that can be incorporated into reports

The current implementation primarily targets this persona, as it requires expansive permissions to query various cluster
resources needed for accurate diffing.

#### 3.3.2 Composition Developer

This persona represents DevOps engineers and platform administrators who create and maintain compositions:

- Has broad permissions to create and modify XRs and compositions
- Needs visibility into how composition changes affect downstream resources
- Uses `composition simulate` interactively to debug composition issues
- Requires the ability to compare different versions of compositions (particularly Composition Revisions)
- Wants to validate how changes to compositions will impact existing XRs

The composition diff (§6.2) serves this persona: it renders every composite that would adopt the changed Composition's
new CompositionRevision, so a Composition Developer sees how each XR's downstream resources would change before
promoting the new version. Previewing a provider upgrade against what is already in the cluster is designed in the
simulate one-pager, not here.

#### 3.3.3 End-User Developer

This persona represents application developers who consume composite resources:

- Has limited permissions, focused on specific namespaces or resource types
- Wants to understand the impact of changes to their own XRs
- May not have visibility into all dependencies or composition details
- Needs simplified output focused on resources they care about

The current implementation may not fully support this persona due to permission requirements. Future enhancements (see
section 10) will address this by allowing requirements to be supplied on the command line instead of being queried from
the cluster, or may potentially allow proceeding naively in case of insufficient permissions to read downstream objects.

### 3.4 Required Permissions

For the current implementation, the following logical permissions are required:

1. **Read access to Crossplane definitions**:
    - XRDs (CompositeResourceDefinitions)
    - Compositions
    - Composition Functions

2. **Read access to Crossplane runtime resources**:
    - Composite Resources (XRs)
    - Claims
    - Managed Resources (MRs)

3. **Read access to Crossplane configuration**:
    - EnvironmentConfigs

4. **Read access to Kubernetes resources**:
    - CRDs (CustomResourceDefinitions)
    - Resources referenced in Requirements
    - Resources referenced in templates or functions

5. **Read access to resource hierarchies**:
    - Owner references
    - Resource relationships maintained by Crossplane

6. **Dry-run write access on every GVK being diffed** (nothing is ever persisted, but the apiserver authorizes a dry
   run exactly as it would the real request):
    - `patch`, for the dry-run server-side apply against a resource that already exists. **Required, and does not
      degrade**: the diff depends on the apiserver's merge result to detect field removals, so one computed without it
      would be wrong rather than merely less detailed.
    - `create`, for the dry-run create of an addition (`--dry-run-on=all`, the default). **Degrades per-resource**: an
      addition has a usable lower-fidelity fallback (the rendered object), so a missing verb marks that resource and
      warns rather than failing the run. See §6.3.
    - `create` on `selfsubjectaccessreviews`, to disambiguate a 403 — granted to `system:authenticated` by default
      through the built-in `system:basic-user` ClusterRole.

These permissions are needed to accurately render resources, resolve requirements, validate against schemas, and
identify resources that would be removed by changes. For the CI/CD and Composition Developer personas, these permission
requirements are generally not problematic. For the End-User Developer persona, these extensive permissions may be
challenging to obtain in many organizational contexts.

## 4. Integration Test Cases

Yes, these come before the design.  The test cases covered lead to the particular implementation, and so we present them
first as a part of requirements.

To ensure the reliability and correctness of the engine, comprehensive integration tests verify the functionality
across a wide range of scenarios that users may encounter in real-world usage. These test cases serve as both validation
criteria and usage examples, demonstrating the expected behavior of the engine in various situations.

The cases came over from crossplane-diff with the engine. The XR cases are `TestDiffIntegration` in
`cmd/crossplane/xr/integration_test.go` and the composition cases `TestCompDiffIntegration` in
`cmd/crossplane/composition/integration_test.go`; `project simulate` has its own suites in
`cmd/crossplane/project/integration_*_test.go`. A case keeps crossplane-diff's vocabulary (an `xr` case is
`simharness.XRTest`, a `comp` case `simharness.CompositionTest`), and `simharness.RunIntegrationTest`
(`internal/testutils/integration/simharness/`) translates its arguments into `crossplane xr simulate` or `crossplane
composition simulate` flags and runs the real command through kong: `--resource` becomes `--name`, `--include-manual`
becomes `--include-pinned`, and the deprecated `--analyze-unchanged` becomes `--analyze-on=always`. Where this section
names `xr` or `comp`, it means those two commands. Issue numbers (#N) are crossplane-diff's unless they name another
repository. There is no e2e suite: crossplane-diff's `test/e2e`, which ran real Crossplane images, did not come over.
These are integration tests, tagged `//go:build integration`, so `go test ./...` skips them; run them with
`nix run .#integration-test`.

Each case runs against its own `envtest` apiserver. Its XR and claim CRDs are not hand-written: as in a real cluster,
they are generated from the XRDs the case applies, by upstream crossplane-runtime `pkg/xcrd` (`ForCompositeResource`,
plus `ForCompositeResourceClaim` for an XRD with `spec.claimNames`), after the XRD manifest is defaulted as the
apiserver would default it. A field an XR or claim needs is therefore added to the XRD fixture alone, and the test CRDs
cannot drift from the shape Crossplane generates (a drifted claim CRD once hid a defaulting bug, #503). Only plain CRDs
that no XRD defines, such as managed-resource stand-ins, live under
`internal/testutils/integration/testdata/{diff,comp}/crds/`; the harness refuses to start if one of them duplicates a
generated CRD. Crossplane's own CRDs (Composition, XRD, Function, …) are installed from the directory
`CROSSPLANE_CRDS_DIR` names, which `nix/crossplane-crds.nix` fetches from the `crossplane/crossplane` tag matching the
`github.com/crossplane/crossplane/apis/v2` version `go.mod` pins, and which `nix run .#integration-test` exports
(`PinnedCrossplaneCRDsDir` fails the test, rather than skip it, when the variable is unset). They are therefore the
same version as the xcrd and render code under test, and a run is reproducible. `nix run .#tidy`, which renovate runs
after a `go.mod` bump, moves the pin with the dependency.

envtest runs no Crossplane controllers either, so what Crossplane writes to existing resources has to come from the
fixtures or the harness, and the ownership-dependent paths (composed-resource lookup by composite, the controller-UID
filter on observed resources, render's check that observed resources are controlled by the XR, removal detection from
the XR's `resourceRefs`) are only exercised if it does (#542). A case lists each existing XR with what it composes in
`crossplaneManagedResources`. The harness creates the XR plainly, server-side applies each composed resource under
Crossplane's composed field manager, gives it a controller ownerReference to the XR's real UID, as
`RenderComposedResourceMetadata` does, and records it in the XR's `resourceRefs`. That reference is what makes a
composed resource removable at all: removal detection, like Crossplane's garbage collector, considers only resources
the composite controls (§6.3.1). A reconciled XR fixture names the composition its case applies in `compositionRef`,
as Crossplane's composite reconciler writes it (#562). Only a direct `compositionRef` resolves a revision (§6.1.1), so a
fixture without one would exercise a path no reconciled XR takes, and a fixture shared by cases with different
compositions is split per composition. The harness writes a nested XR's refs with an Update, as its own reconciler
does, rather than in its parent's composed apply, so a diff of the parent's render does not report them removed. Only
XRs compose: a deeper hierarchy is a nested XR, never a managed resource with `resourceRefs`. Composed fixtures carry
only what `RenderComposedResourceMetadata` and the functions leave: no gotemplating annotation, and a `generateName`
only where the composition names nothing. A composed resource without a controlling XR, such as an orphan being
adopted, is set up as a plain fixture, and only on purpose.

What else Crossplane would have written, the harness derives rather than requires, as it derives XR and claim CRDs
from XRDs: just before it creates each `setupFiles` or `crossplaneManagedResources` fixture, it fills in whatever the
fixture leaves out. An XR gets its own `crossplane.io/composite` label, and a claim's backing XR the claim labels the
claim syncer sets from its `spec.claimRef`; a resource an XR composes (a nested XR included) gets that XR's composite
and claim labels, as `RenderComposedResourceMetadata` copies them. An XR that names
a composition but neither a revision nor a revision selector gets a `compositionRevisionRef` to that composition's
current revision. A CompositionRevision fixture without a name is named and hash-labelled as `NewCompositionRevision`
would name it, from the Composition its `crossplane.io/composition-name` label names and its own spec, labels and
annotations. A value the fixture sets always wins, which is how a case sets up a state Crossplane would not leave: a
stale or pinned revision ref, an ownership takeover, a selector matching nothing. `fieldManagerApplies`, partial
applies under a named manager, and input files are left as written.

The harness also does what the composition revision controller would, since none runs: it gives each revision a
controller reference to its Composition and creates the revision of each Composition's current hash that no fixture
declares. A revision fixture is therefore needed only to model history: an older spec, or a revision number above 1.

envtest runs each case's `kube-apiserver` and `etcd` as children of the test binary, and only a deferred
`Environment.Stop` ends them, which does not run when the binary times out, is killed or is interrupted. Such a run
leaves its servers running, reparented to PID 1, until the next run starts: so that they cannot pile up (#524),
each integration package's `TestMain` then kills every envtest server whose parent is PID 1, using
`integration.ReapOrphanedEnvtest` (`internal/testutils/integration/reaper.go`). A live run's
servers have that run's test binary as their parent, so they are never touched.

The integration test cases cover:

### 4.1 Basic Diff Scenarios

- **New Resource Creation**: Tests that new resources show the correct additive diff output with proper color
  formatting.
- **Resource Modification**: Verifies that changes to existing resources are correctly identified and displayed.
- **Modified XR with New Downstream Resource**: Tests that when an XR is modified in a way that generates new downstream
  resources, both the modification to the XR and the creation of the new resource are properly displayed.
- **Defaulted Fields Owned by Another Manager** (#503): A field the CRD or XRD defaults, which the manifest or
  composition omits, and which another field manager has set to a non-default value in the cluster, is not reported as
  changing — for a composed resource, an XR, a nested XR and a claim. These need real field ownership, so the cases
  server-side apply their setup objects under named managers (`fieldManagerApplies`) rather than creating them, since
  a plain create records only the test client and the apiserver drops `managedFields` supplied on create. Companion
  cases under `--dry-run-on=existing` pin that additions still show their CRD and XRD defaults, predicted locally.
- **XR Defaults Reach the Render**: `XRDDefaultsReachTheRender` has a composition read a v2 XR's and a legacy XR's
  defaulted fields (a user default, and the legacy XR's `spec.compositionUpdatePolicy`) into composed resources, so an
  undefaulted render input shows up as `<no value>`. `XRDDefaultsAppliedBeforeRendering`'s composition renders
  nothing, so it pins only the XR's own dry run. A new v2 XR's `spec.crossplane.compositionUpdatePolicy` is not
  asserted: its CRD defaults the policy only inside an existing `spec.crossplane`, which a new XR's manifest lacks.
- **Claims Defaulted With Their Own CRD**: A new claim omitting every defaulted field shows its own CRD's defaults (a
  user default and `compositeDeletePolicy`, never `compositionUpdatePolicy`), whether the apiserver applies them on
  dry-run create or the lenient `Defaulter` predicts them under `--dry-run-on=existing`; and the composed resource,
  which renders the XR's `tier` and `compositionUpdatePolicy`, shows that render saw the XR CRD's defaults. Both
  CRDs are generated from the XRD fixture with `pkg/xcrd`, so they differ exactly as a cluster's do, which is what
  makes these cases, and the existing claim cases, sensitive to defaulting a claim with its XR's CRD.

### 4.2 Environment Configuration Testing

- **EnvironmentConfig Incorporation**: Tests that environment configurations are correctly incorporated into the diff
  output, showing how environment-specific values affect the rendered resources.

### 4.3 External Resource Dependencies

- **External Resource References**: Verifies that the diff command correctly handles dependencies on resources that are
  referenced but not directly managed by the XR, including:
    - Field values from external ConfigMaps
    - References to external named resources
    - Changes that affect external dependencies

### 4.4 Templating and Functions

- **Go-templating Function**: Tests diffing with templated ExtraResources embedded in go-templating functions, ensuring
  that the diff correctly processes resources generated through templates.
- **Function-sequencer Keeps Existing Resources**: Verifies that a later-stage resource function-sequencer would gate
  (its earlier stage is not Ready) is neither hidden nor reported as removed when it already exists, which holds only
  if the XR's own composed resources reach render as observed state (#259).

### 4.5 Resource Hierarchy and Removal Detection

- **Resource Removal Detection**: Tests that resources which would be removed by a change are correctly identified and
  shown in the diff output.
- **Hierarchical Resource Relationships**: Verifies that parent-child relationships between resources are correctly
  understood, including cascading removal of what a nested XR composes when the nested XR itself would be removed, at
  the v2 `spec.crossplane.resourceRefs` and the legacy `spec.resourceRefs` paths.
- **Composed Resource Deleted Out of Band**: Verifies, for both `xr` and `comp`, that a composed resource the XR still
  references but which no longer exists is left out of the observed state with a warning, rather than silently dropped.
  The fatal case (a child that cannot be read) is unit-tested only, since envtest grants the harness every permission.
- **API Version Change Is Not a Removal**: Verifies, for both `xr` and `comp`, that a composed resource the XR names
  in its `resourceRefs` at `v1beta1`, which the new revision renders at `v1beta2`, is not reported as removed, and
  that a field change rendered alongside the version change is one modification rather than an error (#552).
- **Only Controlled Resources Are Removed**: Verifies, for both `xr` and `comp`, that of the resources an XR's
  `resourceRefs` name and its render no longer desires, only the one it controls is removed. One that another XR
  controls, and one with no controller reference, stay, as Crossplane's garbage collector leaves them (#552).

### 4.6 Resource Naming Patterns

- **Resources with generateName**: Tests that resources using Kubernetes generateName pattern are correctly diffed by
  matching based on owner references rather than exact names.
- **New XR adopting an orphaned generateName resource**: Verifies that a new XR's composed resource, rendered with
  only a `generateName` and observed nowhere, is matched to an existing orphan (no controller reference, in no XR's
  `resourceRefs`) by its `crossplane.io/composite` label and composition-resource-name annotation, and shown as
  modified rather than added under a generated name.
- **New XR with generateName**: Verifies that new XRs using generateName show the appropriate placeholder in the diff
  output, including as the `xrs[]` group identity and the human-readable section header (an XR with no
  `metadata.name` must not produce a nameless group).

### 4.7 Multiple Resource Handling

- **Multiple XRs**: Tests processing multiple input files containing different XRs, ensuring that all changes are
  correctly identified and summarized.
- **Overlapping inputs**: Verifies, through real renders, that an input identical to an earlier one is diffed once
  with a warning; that the same object twice with different content fails both inputs; that a claim passed with its
  backing XR, and a child XR passed with the parent that composes it, are rejected on the managed input; and that two
  distinct XRs composing one fixed-name object fail as contention even when their renderings are byte-identical —
  which depends on real renders carrying the controller reference. Unit tests cover the remaining kinds (disagreeing
  renderings, a shared `generateName`, and a managed input's verdict superseding its own render failure). See §6.8.3.

### 4.8 Composition Selection

- **Composition Selection by Reference**: Tests selecting specific compositions using a direct reference.
- **Composition Selection by Label Selector**: Verifies that compositions can be selected using label selectors.
- **Ambiguous Composition Selection**: Tests that appropriate errors are returned when composition selection is
  ambiguous.
- **Selection Is Not Repeated**: `ExistingXRSelectingItsCompositionKeepsTheClusterCompositionRef` diffs an existing XR
  whose input selects its composition by label, where the selector now matches two compositions. Crossplane selects
  only for a composite with no `compositionRef` and never re-selects, so the XR inherits the cluster's ref (§6.4a) and
  renders the composition it is bound to, rather than failing as ambiguous.
- **Update Policy and Pinned Revisions (`xr`)**: `V2ManualPolicyOmittedRevisionRefStaysPinned` and its v1 twin diff a
  `Manual` XR whose input omits `compositionRevisionRef`; it must render the revision the cluster copy is pinned to, not
  the latest. `ExistingXROmittingRevisionRefRendersWithClusterRef` covers the same inheritance for a template reading the
  revision name (#499). `NewXRUnderManualDefaultingXRDRendersTheRevisionItNames` covers an XRD whose
  `defaultCompositionUpdatePolicy` is `Manual`: the XR is defaulted before its composition is resolved, so a new XR
  naming a revision renders that revision. The default is set on the XRD fixture, and the CRD that declares it is
  generated from that XRD by upstream xcrd, as in a real cluster.
- **Resolved Revision Reaches the Ref (`xr`)**: `AutomaticXRWithLaggingRevisionRefRendersLatestRevisionAndName` diffs an
  unchanged `Automatic` XR whose cluster ref still names the older of two revisions. Crossplane writes the revision it
  selects to the ref before composing, so the composed resource shows the latest revision's template *and* its name
  (#536); before, the latest template rendered with the stale name. `TestDefaultDiffProcessor_DiffSingleResource_RevisionRef`
  pins the write on the render input: a stale ref is overwritten, a missing one is created at the path the composite's
  schema puts it (`spec.crossplane.*`, or `spec.*` for a legacy XR), and an unknown revision leaves the ref as it is.
  `TestDefaultCompositionClient_ResolveCompositionFromRevisions` pins which revision is selected, and
  `TestDefaultCompositionClient_FindMatchingComposition` that its name is returned with the composition.

### 4.9 Claim Handling

- **New Claim Processing**: Tests that new claims are correctly processed, showing both the claim itself and its
  resulting composed resources.
- **Modified Claim Processing**: Verifies that changes to existing claims correctly propagate to their underlying
  resources in the diff output.
- **Claim Revision Sync**: `ManualClaimRendersAgainstItsBackingXRsPinnedRevision` diffs a `Manual` claim whose backing XR
  is pinned to the older of two revisions; both composition resolution and render must use that revision, so the
  composed resource shows the old revision's template *and* its name. `AutomaticClaimOmittingRevisionRefRendersWithBackingXRRef`
  diffs an unchanged `Automatic` claim whose manifest omits the ref the claim syncer copied onto the cluster copy, which
  must show no change (#498). The rules are `syncClaimSpec`'s (§6.4a), unit-tested in `TestSyncClaimSpec`;
  `TestCompositeResolver_Resolve` covers the backing-XR lookup, including a fetch error (fatal, #533) and a
  `resourceRef` naming an XR that does not exist.

### 4.10 Output Formatting and Options

- **Color Output**: Tests that color formatting is correctly applied when enabled.
- **No-color Option**: Verifies that color codes are omitted when the `--no-color` flag is used.
- **Summary Output**: Tests that the summary of changes (added, modified, removed) is correctly generated.
- **Structured Output (JSON / YAML)**: Field-level assertions on `--output json` payloads using the
  `simtest.Expect()` builders (`internal/simulate/simtest/`), which `simtest.AssertStructured` checks against
  simulate's structured result (`simulate.Result`, §6.8.3), mapping crossplane-diff's vocabulary (added/modified/removed
  changes, `xrs[]` and `impactAnalysis[]` entries) onto its resource plans and composites. These let tests assert on
  specific old/new values and on summary counts without depending on ANSI escape sequences. Errors must appear in both
  stderr (printed once, by the command) and the structured output.
- **Typed Validation Failures**: Schema-validation tests use the fluent `WithError` / `WithValidationFailure` /
  `WithFieldError` builder chain to pin specific GVKs, namespaces, statuses, error types (`schema`, `cel`,
  `unknownField`, `defaulting`), and field paths. Message wording is intentionally not asserted so apimachinery
  upgrades can shift phrasing without breaking tests.
- **Unverified-Addition Summary**: Additions whose dry-run create was skipped are summarised as one counted warning
  per GVK + namespace + cause, asserted with `WithWarning` / `WithWarningContext` (including `count`) and on stderr —
  across several `xr` inputs, and through `comp` as one run-wide summary.

### 4.11 Composition Diff Scenarios

The `comp` cases (`composition simulate`) have their own set of integration tests:

- **Affected XR Enumeration**: Verifies that all XRs using the proposed composition are correctly listed.
- **Composition-level Diff**: Tests that the top-level composition diff is rendered alongside per-XR impact.
- **Filtering**: Covers `--namespace`, `--resource [namespace/]name` (simulate's `--name`), and `--include-manual`
  (simulate's `--include-pinned`). The `--resource` preflight (every named ref must match at least one input
  composition) is exercised. Simulate lets a bare `--name` take `--namespace`, so the two are no longer mutually
  exclusive; the remaining error, a namespace-qualified `--name` beside `--namespace`, is unit-tested with
  `CompositionFlags.scope` in `internal/simulate/run_test.go`.
- **Update Policy Handling**: Verifies that `Manual` XRs are excluded by default and included with `--include-manual`,
  and that both v1 (`spec.compositionUpdatePolicy`) and v2 (`spec.crossplane.compositionUpdatePolicy`) are honoured.
- **Revision Selector Handling**: Verifies that an Automatic XR whose `compositionRevisionSelector` does not match the
  diffed composition's labels is surfaced as `filtered` with reason `revision_selector_mismatch`, and that
  `--include-manual` does not re-include it (it would not select the resulting revision). The predicate honours both
  `matchLabels` and `matchExpressions` and both v1/v2 field paths.
- **Unchanged-Composition Skipping**: Verifies that a composition identical to its in-cluster version skips impact
  analysis (marked `ImpactAnalysisSkipped`, exit code 0 even when the fixtures would otherwise report a downstream
  delta), that `--analyze-on=always` (and its deprecated `--analyze-unchanged` equivalent) evaluates the composites anyway,
  and that a difference confined to a masked field still counts as changed so the analysis is not silently skipped — for
  both kinds of mask: the user's `--ignore-paths`, and the comparison's (package `compare`) display-only suppressions (a cluster-only
  `kubectl.kubernetes.io/last-applied-configuration` annotation). The display-only case is covered at both levels: as a
  comparison verdict in `TestDefaultCompDiffProcessor_calculateCompositionDiff`, and end-to-end through the real CLI
  wiring in `TestCompDiffIntegration/CompositionAppliedWithKubectlEvaluatesXRs`, which is what pins
  simulate's `Runner.processorOptions` (`internal/simulate/run.go`) not folding the annotation into `--ignore-paths`
  (see §6.8).
- **Analysis-Trigger Threshold**: `TestChangeScope_triggersAnalysis` pins the `--analyze-on` decision table as a matrix
  of scope against setting, asserting it stays monotonic (anything `spec-change` analyses, `any-change` also analyses,
  `always` analyses everything) and that the zero-value `AnalyzeOn` — reachable by any caller constructing a
  `ProcessorConfig` directly — behaves as the CLI default rather than analysing nothing.
  `TestCompDiffIntegration/AnalyzeOnSpecChangeSkipsMetadataOnlyChange` covers the same threshold end-to-end: a
  metadata-only change under `--analyze-on=spec-change` goes unevaluated, yet `revisionImpact` still reports
  `changeScope: metadata`, `createsRevision: true` and the one composite that would adopt the revision, with exit code 0.
  That pairing is what pins the flag as a cost knob rather than a correctness mode.
- **What a Skip May and May Not Suppress**: `TestDefaultCompDiffProcessor_DiffComposition_ResourceMode/SkipReportsFilterConsequences`
  pins the boundary as a matrix of `--analyze-on` against `--include-manual` against `--resource` (`Scoped`): a skipped
  analysis still reports `AffectedResources.Total`, the per-reason filter counters, and the individual `filtered`
  entries, while withholding only the changed/unchanged/errored verdict. The same cases pin that a Manual composite kept
  by `--include-manual` is not counted in `RepointedComposites`, and is marked `Pinned`, so a run can never report zero
  affected composites beside a non-zero re-point count (issues #478, #479).
  `TestDefaultCompDiffProcessor_DiffComposition/AnalyzeOnSpecChangeStillReportsFilteredComposites` and the
  `SkippedAnalysis*` cases in `TestDefaultCompDiffRenderer_RenderCompDiff` cover the human-readable side, including that
  a skip with nothing filtered still prints the skip note alone.
- **Revision Identity and Seeding**: `TestCompDiffIntegration/RevisionNamePropagatesToComposedResource` is the flagship,
  and the regression test for the whole of issue #474: a metadata-only composition edit (one added label, byte-identical
  spec) whose template reads the CompositionRevision name off the composite and propagates it into a composed resource.
  The rendered output genuinely changes, so the run exits 3 — where before the fix, rendering the composite with its
  *existing* `compositionRevisionRef`, it reported the composite as unchanged with no downstream changes and exited 0.
  Stop `comp`'s composition provider resolving the predicted revision, or the processor writing a resolved revision to
  the ref, and this is what fails. It also pins the two things that keep the result
  readable: `predictedRevisionName` is matched by pattern (`^…-[0-9a-f]{7}$`) rather than literally, so editing the
  fixture is not a test failure, and the composite's own `spec.crossplane.compositionRevisionRef` diff is deliberately
  *absent*. `ClaimRevisionNamePropagatesToComposedResource` is the claim variant: the name must reach the backing XR's
  ref, since the claim's own is never propagated under `Automatic`, and `ClaimRendersWithBackingXRRevisionWhenNothingIsSeeded`
  pins that an unseeded claim renders with the backing XR's current ref rather than none (#498). The claim fixture
  carries the ref the claim syncer copies back under `Automatic`, as a real claim does.
  Underneath it, `TestRevisionIdentity` pins the mirrored `<composition>-<hash[:7]>` derivation exactly, including
  upstream's `>=` truncation guards at both bounds (63 characters for the hash label value, 7 for the name suffix) and
  the `"unknown"` sentinel `Composition.Hash()` returns on a marshal error, which is shorter than either bound.
  `TestDefaultCompDiffProcessor_partitionXRsByUpdatePolicy` (its `wantRepointing`) and
  `TestDefaultCompDiffProcessor_collectXRDiffs_RevisionName` cover which composites the provider resolves to the name
  (a re-pointing one, and a claim through its backing XR; not a `Manual` one, nor one whose selector rejects the new
  revision, and none when it is unpredictable), and that the supplied composites — the cluster's objects — are never
  mutated. `RevisionNameReachesOnlyRepointingCompositesWithIncludeManual` covers the `Manual` case end-to-end: under
  `--include-manual` the Automatic composite's downstream shows the predicted name while a `Manual` composite pinned
  to an older revision renders unchanged. `AutomaticSelectorOnCompositionHash_Kept` pins the other consumer of
  the prediction: a composite whose `compositionRevisionSelector` keys on `crossplane.io/composition-hash` is now kept
  rather than dropped as a selector mismatch. The unpredictable case is covered on both sides of the skip:
  `revisionNamePredictable` is folded into `TestDefaultCompDiffProcessor_calculateCompositionDiff`'s want-struct across
  every case (with `LastAppliedConfigurationPlusRealEdit_StillPredictable` pinning that the guard fires only when the
  annotation is the *sole* delta), and end-to-end by `CompositionAppliedWithKubectlEvaluatesXRs` (evaluated, at the
  default) and `AnalyzeOnSpecChangeSkipsMetadataOnlyChange` (skipped, under `--analyze-on=spec-change`), which both
  assert `predictedRevisionName` absent with `createsRevision` still true; the former also asserts the warning on stderr.
- **Human Revision Messages**: `TestSkippedMessage` and `TestRevisionImpactMessage` close a previously-zero-coverage gap.
  `TestSkippedMessage` pins the strong-vs-weak claim distinction the two skip paths must keep apart (see §6.2 step 3a) —
  which had no coverage at all, so forcing the strong claim for both cases previously passed the whole suite.
  `TestRevisionImpactMessage` pins the evaluated-run line: that it reports the churn *without* naming the revision, that
  it says nothing when no revision is created or when nothing would adopt one, and that it reads identically whether or
  not the name was predictable (the warning on stderr is the right channel for "this could not be checked").
  `TestRenderCompDiff_RevisionImpactLine` pins that the churn is stated exactly once per composition — by one message or
  the other, never both, and by neither for a composition that creates no revision — and that the predicted name's hash
  suffix never reaches human stdout by *any* route.
- **Change-Scope Classification**: `TestDefaultCompDiffProcessor_calculateCompositionDiff` covers the `spec` scope
  alongside its metadata cases — `SpecDifference_ScopeIsSpec` for a plain pipeline edit, and
  `SpecDifferenceMasked_ScopeStillSpec` for the same edit hidden behind `--ignore-paths`, which must not be able to
  downgrade the scope or `--analyze-on=spec-change` would skip a composition that genuinely renders differently.
- **Deletion Handling**: Verifies that an XR carrying a `metadata.deletionTimestamp` is excluded from impact analysis
  with reason `deleting` (counted via `FilteredByDeletion`, and surfaced as a `filtered` impact entry in `--resource`
  mode), that `--include-manual` does not re-include it, and that an explicitly-null `deletionTimestamp` (how
  round-tripped Kubernetes YAML spells "unset") is not mistaken for a deleting XR.
- **Downstream Field Changes**: Asserts field-level old/new values on composed resources of affected XRs.

### 4.12 Nested XRs and Eventual State

- **Nested XR Recursion**: Tests that composed XRs are themselves diffed, with identity preserved across renders by
  fetching observed state. `NestedXRInheritsClusterRevisionRef` pins that a nested XR, rendered from its parent's output
  (which never carries a ref), inherits its cluster copy's `compositionRevisionRef` like a root XR (§6.4a).
- **`--max-nested-depth`**: Verifies the recursion limit short-circuits cleanly — that a cyclic composition terminates
  with a "maximum nesting depth exceeded" error instead of exhausting the stack, that `--max-nested-depth 1` refuses a
  second level of nesting, and that it still accepts a tree exactly one level deep (the bound is inclusive). The unit
  tests drive the guard with a render stub that caps its own recursion, so a regression fails an assertion rather than
  the test binary; integration tests separately drive a real two-kind cycle (`XCycleA` → `XCycleB` → …) through real
  renders for **both** `xr` and `comp`, since `comp` shares the recursion. For `comp`, whose top-level error only
  counts failed composites, they assert the depth message reaches the failing composite's impact entry.
- **Two-phase Diff**: Verifies that resources rendered only by nested XRs are not falsely flagged as removals.
- **`--eventual-state`**: Tests multi-stage compositions (e.g., function-sequencer / `function-conditional`) whose
  full effect requires multiple reconciliation cycles. Each gating composition is covered both for a new XR and for an
  existing XR whose first stage exists but is not Ready yet, which must still reveal the later stage (#564); and an XR
  whose stages are all Ready shows only its real changes.

### 4.13 Claim Edge Cases

- **New Claim with `spec.claimRef`**: Verifies that compositions referencing
  `.observed.composite.resource.spec.claimRef.*` render correctly for new claims (no backing XR yet exists), via the
  synthesised dummy XR.
- **Backing XR Missing or Unreadable**: `TestCompositeResolver_Resolve` pins that a `resourceRef` naming an XR that does
  not exist is synthesized under the ref's name (the XR the claim syncer would create), with a warning, and that any
  other error fetching the backing XR fails the diff (#533).
- **`crossplane.io/composite` Label**: Confirms that diffing a Claim does not show spurious changes to the composite
  label, since Crossplane uses the XR name there even when rendering from a Claim.

### 4.14 Scoped Cluster Access

The diff reads only what its input needs, so a run's cost and its required permissions don't grow with the rest of
the control plane.

- **Least-Privilege Credentials** (`xr` and `comp`): the case runs the command as the cluster admin and then as an
  envtest user bound to a ClusterRole (the case's `rbacRules`) that grants `get`, not `list`, on Crossplane's own types.
  It grants `list` only on CompositionRevisions and composed resources, which are selected by label, and, for `comp`
  without `--resource`, on the composition's XR type. Both runs must print identical JSON.
- **Unrelated XRD Without a CRD**: an XRD the input doesn't use, applied with no generated CRD (the case's
  `unestablishedXRDs`, as for an XRD Crossplane hasn't established yet), leaves the diff unchanged.
- **Name-Scoped `comp` Without Composite List**: `comp --resource` looks composites up by name, so a user who cannot
  list the XR type gets the admin's impact analysis.
- **Missing Function**: a pipeline step naming a Function the cluster doesn't have fails the diff, naming the function
  and the step.

These comprehensive test cases ensure that both subcommands function correctly across the full range of Crossplane
resource types and composition patterns. The implementation described in the following sections is designed to satisfy
all these test cases.

## 5. Architecture Overview

### 5.1 High-Level Overview

Three commands reach the engine, all through `simulate.Runner.Run` (`internal/simulate/run.go`); the
[simulate one-pager](one-pager-cli-simulate.md) covers what each does for the user:

- **`crossplane xr simulate -f FILE…`**: given one or more XR or claim YAMLs, show the changes that would result from
  applying them to the cluster. `Run` hands them to `DiffProcessor.PerformDiff`.
- **`crossplane composition simulate -f FILE…`**: given one or more updated Composition YAMLs, find every XR in the
  cluster that uses each composition and show the impact of the composition change on each, including a top-level diff
  of the composition itself. `Run` hands them to `CompDiffProcessor.DiffComposition`.
- **`crossplane project simulate`**: builds a project's Compositions and functions, then runs them as `composition
  simulate` does, with the project's functions in place of the cluster's (§6.7).

Both processors compare the resources against the current state in the cluster. They share the same per-XR rendering
and diffing machinery: `DefaultCompDiffProcessor` delegates to the same `DiffProcessor` that `xr simulate` uses,
supplying the proposed composition through a `CompositionProvider` callback.

The implementation leverages existing Crossplane and Kubernetes machinery to:

1. Find the appropriate composition for a composite resource (or use the user-supplied one for `composition simulate`)
2. Extract dependency information from composition functions
3. Perform a simulated reconciliation through the render pipeline
4. Use server-side dry-run to determine resource-level changes without applying them
5. Walk the live resource tree to detect resources that would be removed

The XR-diff flow is:

1. Load resources from files or stdin (`simulate.LoadInputs`)
2. For each XR or claim:
    1. Resolve the matching composition
    2. Render the XR through the composition pipeline
    3. While the render reports new `RequiredResources` selectors, resolve them and re-render
    4. Recurse into any nested XRs (subject to `--max-nested-depth`), preserving their identity by fetching their
       observed state from the cluster
    5. Validate the rendered tree against CRD/XRD schemas and enforce scope constraints
    6. Compare against current state in the cluster (server-side dry-run + tree walk)
3. Return the report to `simulate`, which renders it in the format `--output` selects

The composition-diff flow layers on top of this: discover affected XRs in the cluster, optionally filter by namespace
or resource refs, drop XRs with `Manual` update policy unless `--include-pinned` is set, run the per-XR flow above for
each, and aggregate into a `CompDiffOutput`.

Unless `--skip-plan` is set, `simulate` also wires provider diff servers (`internal/diffserver/`) into the engine
through `ProcessorConfig.AfterXRDiff`, so each composite's managed resources are planned against their providers once
its diff succeeds. That layer, and the plan output it feeds, belong to the simulate one-pager.

### 5.2 Architectural Layers

The engine follows a layered architecture with clear separation of concerns. Each layer has specific responsibilities
and depends only on lower layers.

#### 5.2.1 Command Layer

The kong commands that parse arguments and flags and hand them to the simulate runner.

**Key Components:**

- `simulateCmd` in `cmd/crossplane/xr/` and `cmd/crossplane/composition/`, `SimulateCmd` in `cmd/crossplane/project/`:
  load and check the inputs, then call `simulate.NewRunner(...).Run`
- `simulate.Flags` and `simulate.CompositionFlags` (`internal/simulate/flags.go`): the flags the commands share, with
  their validation
- Help text: each command's `help/simulate.md` plus `simulate.Help`

#### 5.2.2 Application Layer

The orchestration layer, `internal/simulate/`, which builds the clients and processors and presents the result.

**Key Components:**

- `simulate.Runner`: Loads the kubeconfig, builds a project's functions, creates the clients, turns flags into
  `ProcessorOption`s, runs a processor, renders its report and sets the exit status
- `client.Clients` (`internal/diff/client/`): The Kubernetes and Crossplane clients, created by `client.New` and
  injected into the processors
- `DiffProcessor`: Orchestrates per-XR diffing (used directly by `xr simulate`, held as a named `xrProc` field on
  `DefaultCompDiffProcessor`)
- `CompDiffProcessor`: Orchestrates composition-impact diffing for `composition simulate` and `project simulate`
- `load.NewExactCompositeLoader` (`pkg/load/`): Loads resources from files, directories or stdin

**Responsibilities:**

- Client initialization
- Process coordination
- Resource loading
- Rendering the report and deriving the exit status
- Cleanup of ephemeral state (Docker function containers, networks)

#### 5.2.3 Domain Layer

The business logic layer, `internal/diff/diffprocessor/` with the comparator and renderers beside it.

**Key Components:**

- `DiffCalculator`: Computes differences between resources (split into non-removal and removal phases for nested XRs)
- `SchemaValidator`: Validates resources against their schemas and enforces scope constraints
- `ResourceManager`: Fetches cluster state and manages owner references
- `CompositeResolver`: Computes the effective composite, what Crossplane would reconcile for an XR or claim
- `RequirementsProvider`: Resolves environment-config and label-selector requirements between render iterations
- `FunctionProvider`: Resolves the function set for a composition, with strategies for caching and registry override
- `compare.GenerateDiff` (`internal/diff/compare/`): Compares two objects into a `ResourceDiff` (cleanup, ignore paths,
  line diff)
- `DiffRenderer` / `CompDiffRenderer` (`internal/diff/renderer/`): Format the `-o diff` output
- `RenderFn`: Renders a composition pipeline; by default the engine-backed `EngineRenderFn` over `pkg/render`

**Responsibilities:**

- Diff calculation
- Resource rendering
- Resource management
- Schema validation
- Requirement processing
- Diff visualization

#### 5.2.4 Client Layer

The infrastructure access layer, `internal/diff/client/`, that interfaces with Kubernetes and Crossplane.

**Key Components:**

- Kubernetes clients (`k8.Clients`, `client/kubernetes/`): `AccessChecker`, `ApplyClient`, `ResourceClient`,
  `SchemaClient`, `TypeConverter`
- Crossplane clients (`xp.Clients`, `client/crossplane/`): `CompositionClient`, `CredentialClient`,
  `DefinitionClient`, `FunctionClient`, `ResourceTreeClient`. `CompositionRevisionClient` is not part of the bundle —
  `DefaultCompositionClient` constructs and owns one internally.
- Core clients (`core.Clients`, `client/core/`): the dynamic, discovery, typed and resource-tree clients the others wrap

**Responsibilities:**

- Kubernetes API interaction
- Crossplane resource access
- Resource conversion
- Type handling
- Dry-run apply and dry-run create
- Authorization checks

#### 5.2.5 External Systems

The actual Kubernetes API server and cluster resources that the engine reads, and Docker, which runs the render and
function containers.

```mermaid
%%{init: {"flowchart": {"defaultRenderer": "elk"}}}%%
flowchart TD
    subgraph CMDL["Command Layer: cmd/crossplane/{xr,composition,project}"]
        CMD["simulateCmd / SimulateCmd"]
        FLAGS["simulate.Flags, CompositionFlags"]
    end

    subgraph APPL["Application Layer: internal/simulate"]
        RUN["simulate.Runner"]
        CLI["client.Clients"]
        DPR[DiffProcessor]
        CDPR[CompDiffProcessor]
        LOAD["load.NewExactCompositeLoader"]
    end

    subgraph DOML["Domain Layer: internal/diff"]
        subgraph PROC["diffprocessor"]
            DIFFCALC[DiffCalculator]
            SCHMVLD[SchemaValidator]
            RESMGR[ResourceManager]
            RESOLV[CompositeResolver]
            REQPRV[RequirementsProvider]
            FNPRV[FunctionProvider]
            RENDER["RenderFn (EngineRenderFn)"]
        end

        CMPR["compare.GenerateDiff"]

        subgraph REND["renderer"]
            DIFFRND[DiffRenderer]
            CDIFFRND[CompDiffRenderer]
            DIFFFRM[DiffFormatter]
        end
    end

    subgraph CLIL["Client Layer: internal/diff/client"]
        subgraph K8SC["kubernetes"]
            APPLY[ApplyClient]
            ACCSS[AccessChecker]
            RESRC[ResourceClient]
            SCHMA[SchemaClient]
            TCONV[TypeConverter]
        end

        subgraph XPC["crossplane"]
            COMP[CompositionClient]
            CREV[CompositionRevisionClient]
            DEFN[DefinitionClient]
            FUNC[FunctionClient]
            CRED[CredentialClient]
            TREE[ResourceTreeClient]
        end

        CORE["core.Clients"]
    end

    subgraph EXTL["External Systems"]
        K8S[Kubernetes API]
        DOCKER[Docker]
    end

    %% Edges join groups, not components: every component in a group
    %% depends on the same groups below it.
    CMDL --> APPL
    APPL --> DOML
    %% client.New constructs every client and the Runner injects them into
    %% the processors, so this one edge covers that reach.
    APPL -->|"injects clients"| CLIL
    DOML --> CLIL
    XPC --> K8SC
    K8SC --> CORE
    CLIL --> K8S
    RENDER --> DOCKER
```
*Figure 1: Layered architecture showing the main components in each layer and the dependencies between layers*

### 5.3 Data Flow

The data flow through the system follows these key steps:

```mermaid
flowchart TD
    A["-f files, directories or stdin"] --> B["simulate.LoadInputs<br/>Unstructured resources"]

    subgraph perXR ["For each XR or Claim"]
        C["CompositeResolver.Resolve<br/>inherit cluster fields, default with CRD"]
        D["Resolve Composition and revision"]
        E["Render with functions"]
        R["RequirementsProvider<br/>extra resources, schemas"]
        V["Validate<br/>schema and scope"]
        N{"Nested XRs?"}
        P1["Phase 1: dry-run apply and<br/>compare.GenerateDiff per resource"]
        P2["Phase 2: detect removed resources"]
        C --> D --> E
        E <-->|"iterate until stable"| R
        E --> V --> N
        N -->|"yes: recurse"| C
        N -->|no| P1 --> P2
    end

    B --> C
    K8S[("Kubernetes API")]
    K8S <-->|"cluster state, XRDs, compositions"| C
    K8S <--> R
    K8S <-->|"server-side dry run"| P1
    K8S <-->|"resource tree"| P2

    P2 --> X["Report: XRReport or CompDiffOutput"]
    X --> O["simulate renders it:<br/>plan, diff, json or yaml"]
    O --> Y["stdout, errors to stderr"]
    O -.-> Z["Cleanup function containers"]
```
*Figure 2: Data flow through the diff engine*

1. **Input Processing**:
    - `simulate.LoadInputs` loads YAML files, directories or stdin into unstructured resources. It loads them with
      `load.WithoutPipelineInputs`: by default `pkg/load` also returns each Composition pipeline step's `input` as a
      manifest of its own, but a step input belongs to its Composition, not to the inputs to simulate.

2. **Processing**:
    - For each Composite Resource (XR) or Claim:
        - Resolve the effective composite (inherit cluster-written fields, default with the XR's CRD)
        - Find the matching composition and its revision
        - Render the XR and composed resources using Crossplane functions
        - Discover and resolve requirements for rendering, iterating until the render is stable
        - Validate the rendered resources against schemas and scope
        - Recurse into nested XRs
        - Phase 1: dry-run apply each resource and compare it with `compare.GenerateDiff`
        - Phase 2: detect resources the composite no longer composes

3. **Output**:
    - The processor returns its report; `simulate` renders it (§6.8.2) and prints the returned error once, to stderr
    - Function containers are cleaned up when the run ends (`CleanupDetached`, §6.7.2)

## 6. Component Design

```mermaid
classDiagram
    class DiffProcessor {
        <<interface>>
        +PerformDiff(ctx, resources, compositionProvider) (*XRReport, error)
        +DiffSingleResource(ctx, res, compositionProvider) (map[string]*ResourceDiff, RenderedResources, error)
        +ResolveComposite(ctx, res) (*Unstructured, error)
        +Initialize(ctx) error
        +Cleanup(ctx) error
    }

    class CompDiffProcessor {
        <<interface>>
        +DiffComposition(ctx, comps, namespace, resources) (*CompDiffOutput, error)
        +Initialize(ctx) error
        +Cleanup(ctx) error
    }

    class DefaultDiffProcessor {
        -credentialClient CredentialClient
        -defClient DefinitionClient
        -schemaClient SchemaClient
        -resourceClient ResourceClient
        -resourceManager ResourceManager
        -compositeResolver *CompositeResolver
        -config ProcessorConfig
        -functionProvider FunctionProvider
        -schemaValidator SchemaValidator
        -renderDefaulter Defaulter
        -diffCalculator DiffCalculator
        -requirementsProvider *RequirementsProvider
        -engineFn *EngineRenderFn
        +Initialize(ctx) error
        +Cleanup(ctx) error
        +PerformDiff(ctx, resources, compositionProvider) (*XRReport, error)
        +DiffSingleResource(ctx, res, compositionProvider) (map[string]*ResourceDiff, RenderedResources, error)
        +RenderToStableState(ctx, xr, comp, fns, id, observed, synthReady) (render.CompositionOutputs, error)
    }

    class DefaultCompDiffProcessor {
        -compositionClient CompositionClient
        -config ProcessorConfig
        -xrProc DiffProcessor
        +DiffComposition(ctx, comps, ns, resources) (*CompDiffOutput, error)
    }

    class ProcessorConfig {
        +MaxNestedDepth int
        +MaxRenderIterations int
        +IncludeManual bool
        +EventualState bool
        +AnalyzeOn AnalyzeOn
        +DryRunOn DryRunOn
        +Applier plan.ApplierFlags
        +ChangedFunctions Set~string~
        +IgnorePaths []string
        +KeepEqualDiffs func
        +XRTimeout Duration
        +AfterXRDiff func
        +FunctionCredentials []corev1.Secret
        +MaxRecvMessageSize int
        +CrossplaneRenderBinary string
        +CrossplaneDockerNetwork string
        +CrossplaneVersion string
        +CrossplaneImage string
        +Logger logging.Logger
        +Progress *Progress
        +Advisories *AdvisoryCollector
        +RenderFunc RenderFn
        +Factories ComponentFactories
    }

    class ComponentFactories {
        +ResourceManager
        +SchemaValidator
        +Defaulter
        +DiffCalculator
        +RequirementsProvider
        +FunctionProvider
        +InputValidator
    }

    class SchemaValidator {
        <<interface>>
        +ValidateResources(ctx, xr, composed) error
        +EnsureComposedResourceCRDs(ctx, resources) error
        +ValidateScopeConstraints(ctx, resource, ns, isClaimRoot) error
    }

    class Defaulter {
        <<interface>>
        +Default(ctx, obj) (*Unstructured, storageVersion string, error)
    }

    class DiffCalculator {
        <<interface>>
        +CalculateDiff(ctx, composite, desired, applier) (*ResourceDiff, error)
        +CalculateNonRemovalDiffs(ctx, xr, desired, applier) (map[string]*ResourceDiff, RenderedResources, error)
        +CalculateRemovedResourceDiffs(ctx, xr, rendered) (map[string]*ResourceDiff, error)
    }

    class ResourceManager {
        <<interface>>
        +FetchCurrentObject(ctx, composite, desired) (*Unstructured, bool, error)
        +UpdateOwnerRefs(ctx, parent, child)
        +FetchObservedResources(ctx, xr) ([]Unstructured, error)
    }

    class CompositeResolver {
        +Resolve(ctx, authored, existing) (EffectiveComposite, error)
    }

    class FunctionProvider {
        <<interface>>
        +GetFunctionsForComposition(ctx, comp) ([]Function, error)
        +Cleanup(ctx) error
    }

    class InputValidator {
        <<interface>>
        +ToRender() []ValidatedInput
        +RecordRender(i, rendered, err)
        +Verdicts(groups) []error
        +RenderOverlaps(groups) []error
    }

    class RequirementsProvider {
        -client ResourceClient
        -logger logging.Logger
        -resourceCache map
        -cacheMutex sync.RWMutex
        +Initialize(ctx) error
        +ResolveSelectors(ctx, selectors, ns) ([]Unstructured, error)
    }

    class XRReport {
        +Groups []XRDiffGroup
        +Errors []OutputError
        +Warnings []OutputWarning
        +HasChanges() bool
    }

    class CompDiffOutput {
        +Compositions []CompositionDiff
        +Errors []OutputError
        +Warnings []OutputWarning
        +HasChanges() bool
    }

    DefaultDiffProcessor ..|> DiffProcessor
    DefaultCompDiffProcessor ..|> CompDiffProcessor
    DefaultCompDiffProcessor --> DiffProcessor : xrProc field
    DefaultDiffProcessor --> ProcessorConfig
    DefaultDiffProcessor --> SchemaValidator
    DefaultDiffProcessor --> DiffCalculator
    DefaultDiffProcessor --> Defaulter : strict, render input
    DefaultDiffProcessor --> ResourceManager
    DefaultDiffProcessor --> CompositeResolver : effective composite
    CompositeResolver --> ResourceManager
    DefaultDiffProcessor --> RequirementsProvider
    DefaultDiffProcessor --> FunctionProvider
    DefaultDiffProcessor --> InputValidator : one per PerformDiff
    DefaultDiffProcessor ..> XRReport : returns
    DefaultCompDiffProcessor ..> CompDiffOutput : returns

    ProcessorConfig --> ComponentFactories

    class compare {
        <<package>>
        +GenerateDiff(ctx, current, desired, logger, Options) (*ResourceDiff, error)
    }

    DiffCalculator --> compare : cleanup, ignore paths, line diff
    DiffCalculator --> ResourceManager
    DiffCalculator --> Defaulter : lenient, additions without a dry run
```
*Figure 3: DiffProcessor architecture showing its subcomponents and their relationships*

### 6.1 DiffProcessor

The `DiffProcessor` is the central component for XR diff. It uses a dependency injection pattern with factories for its
subcomponents. `DefaultCompDiffProcessor` (see §6.2) holds one as a named `xrProc` field and delegates per-XR rendering to it.

#### 6.1.1 Interfaces and Implementation

```go
// DiffProcessor interface for processing resources.
type DiffProcessor interface {
    // PerformDiff processes all resources and returns the report for the command to render; it
    // writes no output itself. The report is non-nil whenever resources were processed, even when
    // the error is not, so the successful XRs' results are still rendered. Its HasChanges is the
    // run's "has diffs" verdict.
    PerformDiff(ctx context.Context, resources []*un.Unstructured, compositionProvider types.CompositionProvider) (*dt.XRReport, error)

    // DiffSingleResource processes one resource and returns its diffs without rendering them, and
    // what its render produced (the unchanged renderings its diffs leave out, which only the
    // render-overlap check consumes, and the live objects health is read from). Used by
    // CompDiffProcessor to drive per-XR diffs.
    DiffSingleResource(ctx context.Context, res *un.Unstructured, compositionProvider types.CompositionProvider) (map[string]*dt.ResourceDiff, types.RenderedResources, error)

    // ResolveComposite returns the composite DiffSingleResource hands its composition provider for
    // res: the defaulted effective composite (§6.4a), which for a claim is its backing XR.
    ResolveComposite(ctx context.Context, res *un.Unstructured) (*un.Unstructured, error)

    // Initialize prepares the processor's providers before the first diff. It fetches no CRDs or
    // XRDs: each is fetched when a resource being diffed needs it.
    Initialize(ctx context.Context) error

    // Cleaner releases resources held by the processor (in particular, Docker function containers
    // started during rendering — without this they leak for the lifetime of the process).
    Cleaner
}

// Cleaner is anything holding resources that CleanupDetached can release. DiffProcessor,
// CompDiffProcessor and FunctionProvider all embed it.
type Cleaner interface {
    Cleanup(ctx context.Context) error
}

// XRReport (in result) is everything a DiffRenderer renders for one xr run.
type XRReport struct {
    Groups   []XRDiffGroup   // one per input, in input order
    Errors   []OutputError   // union: every group's error, overlaps, and the interruption entry
    Warnings []OutputWarning // the run's advisories, sorted, collected after Cleanup
}
```

The processors compute and the command presents (§6.8.2). `simulate.Runner` renders the report in the format its
flags select (`renderXRReport` in `internal/simulate/run.go`), then derives the exit code from the processor's error,
`HasChanges` and whether anything was failing (`Runner.simulate`, via `DetermineExitCode`).

A `CompositionProvider` is `func(ctx, *Unstructured) (types.ResolvedComposition, error)`. `xr simulate` passes a
provider that looks up matching compositions in the cluster (`CompositionClient.FindMatchingComposition`);
`DefaultCompDiffProcessor` passes one backed by the updated composition file under test, so the same per-XR diff machinery serves both flows. The provider is handed the
effective composite, defaulted (§6.4a, §7.1), never the raw input: for a claim, that is its backing XR.

```go
// ResolvedComposition is what a CompositionProvider resolves for one composite (in internal/diff/types).
type ResolvedComposition struct {
    // Composition is the composition to render the composite against.
    Composition *apiextensionsv1.Composition

    // RevisionName is the CompositionRevision Composition comes from. Empty means unknown (a composition
    // with no revisions yet, say), and the composite then keeps the ref it has.
    RevisionName string
}
```

The provider is the one source of truth for which revision applies. Crossplane's composite reconciler resolves a
revision, writes it to the composite's `compositionRevisionRef`, and only then composes (`APIRevisionFetcher.Fetch`
returns the current ref untouched only for a `Manual` composite that already has one; otherwise it sets the ref to the
latest revision, creating it if absent). The processor mirrors that: when `RevisionName` is set it writes it to the
render input's `compositionRevisionRef`, creating the ref if there is none, at the path the composite's schema puts it
(`spec.crossplane.*`, or `spec.*` for a legacy XR; the same schema decision render uses). So a template reading the
revision name sees the revision that rendered it (#536). Only the render input carries it: the dry-run payload stays the
composite as authored (§6.4a), and a name is never made up when the provider does not know one.

- The cluster lookup (`CompositionClient.FindMatchingComposition`) names the revision `resolveCompositionFromRevisions`
  selects for a composite that references its composition by name, which every composite Crossplane has reconciled
  does: under `Automatic`, the latest matching its `compositionRevisionSelector`; under `Manual`, the pinned one, or
  the latest when there is no ref yet. A composition with no revisions, or one chosen by label selector or by type,
  resolves none.
- `DefaultCompDiffProcessor`'s provider names the revision the diffed composition would produce for a composite rendered against it that
  would re-point at that revision (§6.2 step 3a).

The `DefaultDiffProcessor` uses several subcomponents:

- `functionProvider`: Resolves the function set for a given composition (see §6.7)
- `credentialClient`, `defClient`, `schemaClient`, `resourceClient`: Cluster I/O (see §6.9)
- `resourceManager`: The `ResourceManager` (§6.4) that fetches cluster state
- `compositeResolver`: The `CompositeResolver` (§6.4a) that computes the effective composite
- `schemaValidator`: Validates resources against schemas and enforces scope constraints
- `renderDefaulter`: The strict `Defaulter` (§6.5a) that defaults the effective composite
- `diffCalculator`: Calculates differences between resources; holds the lenient `Defaulter` (§6.5a)
- `requirementsProvider`: Handles requirements (env-configs, label selectors) for rendering
- `engineFn`: Set only for the default engine-backed `RenderFunc`, so `Cleanup` can release its Docker network and
  function runtimes; nil when `WithRenderFunc` injects a `RenderFunc`

#### 6.1.2 Configuration

The `ProcessorConfig` structure (`processor_config.go`) holds the configuration, set with `With…` `ProcessorOption`s;
`Runner.processorOptions` in `internal/simulate/run.go` maps simulate's flags onto them. It holds no presentation
settings: `--output`, `--no-color`, `--compact`, `--full-messages` and the output writers reach only the rendering
simulate does itself (§6.8.2).

- `MaxNestedDepth`: Recursion limit for nested-XR diff (`--max-nested-depth`) — the number of levels of nesting
  permitted below the XR the user named. Exceeding it fails the diff (see §7.1).
- `MaxRenderIterations`: Cap on the requirements-discovery loop (`--max-iterations`).
- `IncludeManual`: For composition diffs, also consider XRs whose composition update policy is `Manual`
  (`--include-pinned`).
- `AnalyzeOn`: For composition diffs, the smallest composition change that triggers per-composite impact analysis —
  one of `AnalyzeOnSpecChange`, `AnalyzeOnAnyChange` (the zero value, matching the `--analyze-on` default) or
  `AnalyzeOnAlways` (see §6.2 step 3a). Evaluating a composite costs one function render, so this is a cost knob,
  never a correctness mode: `RevisionImpact` is populated at every setting and composites left unevaluated are marked
  `ImpactAnalysisSkipped`, so no consequence is suppressed — only the amount of work spent looking for a rendered
  effect varies. `--analyze-on` is a plain kong enum with `default:"any-change"`; simulate has no deprecated
  `--analyze-unchanged` alias (the integration harness translates crossplane-diff's into `--analyze-on=always`, §4).
- `ChangedFunctions`: Names functions whose behaviour differs from the cluster's. A composition whose pipeline calls
  one is analysed as at least a metadata-scope change, even if it is otherwise identical. `project simulate` sets it
  to the project's locally built functions whose digest differs from the cluster's (`changedFunctions` in
  `internal/simulate/run.go`).
- `DryRunOn`: Which resources are round-tripped through the apiserver to compute their post-apply form — one of
  `DryRunOnExisting` or `DryRunOnAll` (the zero value, matching the `--dry-run-on` default; see §6.3). The same kind of
  knob as `AnalyzeOn`: each round-trip costs an apiserver call and a permission, and every resource left un-verified is
  marked with a `DryRunInfo` (§6.8.3), so "we did not check" stays distinguishable from "we checked and this is what the
  cluster would store". It is set from `Flags.DryRunOn`, which all three simulate commands share; `WithDryRunOn`
  ignores an empty value so the config default survives.
- `Applier`: Who applies the user-supplied composite resources and claims (`--field-manager`, `--server-side`). Its zero
  value infers it from each one's live managedFields (`plan.ResolveApplier`). It never changes how composed resources
  are diffed.
- `Advisories`: The `*AdvisoryCollector` advisories are raised on and drained from for structured output (§6.8.4). The
  runner passes one collector to both processors of a run, built with the command's stderr, so each advisory is written
  there as it is raised. Unset, each processor builds a collect-only one (`NewAdvisoryCollector(nil)`).
- `Progress`: Receives coarse progress (which composite of how many); simulate shows it on its "Simulating changes"
  spinner line. Nil drops reports.
- `EventualState`: Synthesize composed-resource readiness between render iterations to model the steady state of
  multi-stage compositions (`--eventual-state`).
- `IgnorePaths`: Field paths to suppress from diffs (e.g., status fields known to be reconciler-set).
- `KeepEqualDiffs`, `XRTimeout`, `AfterXRDiff`: The hooks simulate's provider plans use. `XRTimeout` (`--timeout`)
  bounds each composite's diff, which then fails alone; `AfterXRDiff` runs after each composite's diff succeeds, and
  simulate plans its managed resources against the diff servers there; `KeepEqualDiffs` keeps the equal diffs of the
  resources those plans still need.
- `FunctionCredentials`: Secret credentials to pass to functions during rendering (`--function-credentials`).
- `MaxRecvMessageSize`: Max gRPC message size (MB) for render function containers, injected as their
  `MAX_RECV_MESSAGE_SIZE` env var (`--max-recv-message-size`). Zero leaves the function's own default (4MB for
  function-sdk-go); only functions that read the variable honor it.
- `CrossplaneRenderBinary`: Optional path to a local `crossplane` binary to render with (`--crossplane-binary`),
  instead of the Docker engine.
- `CrossplaneDockerNetwork`: Optional Docker network for the render and function containers
  (`--crossplane-docker-network`).
- `CrossplaneVersion`: Optional pinned render version (`--crossplane-version`); the docker engine pulls
  `…/crossplane:<version>` instead of `:stable`. Validated against `MinCrossplaneRenderVersion` (v2.3.4) by
  `Flags.Validate`, and normalized to a `v`-prefixed tag by `NormalizeRenderVersion` inside `NewEngineRenderFn` —
  validation accepts a bare `2.3.4`, but upstream formats the value into the tag verbatim and publishes only
  `v`-prefixed tags.
- `CrossplaneImage`: Optional full render image reference (`--crossplane-image`, e.g. a private mirror). The three
  render backend flags are mutually exclusive (a kong `xor` group on `render.EngineFlags`). Floor-checked by
  `Flags.Validate` whenever its tag parses as a semantic version; a reference with no comparable version draws a
  warning instead.
- `Logger`: Structured logger, propagated to all subcomponents.
- `RenderFunc`: Renders a composition pipeline; defaults to the in-process engine.
- `Factories`: Factory functions for creating subcomponents (used for testing and to swap caching strategies).
  `Factories.Defaulter` (defaulting to `NewDefaulter`) takes a `DefaultingPolicy`; the processor calls it twice, for
  its own strict `renderDefaulter` and for the lenient one it hands to the `DiffCalculator` factory (see §6.5a).
  `Factories.InputValidator` (set with `WithInputValidatorFactory`, defaulting to `NewBundleInputValidator`) creates
  the `InputValidator` for each `PerformDiff` run (see §6.7a). `Factories.FunctionProvider` (set with
  `WithFunctionProviderFactory`) is how simulate layers project functions, image configs and the local registry over
  the cluster's functions (§6.7).

Note: the `--namespace` and `--name` filters of `composition simulate` are call-time parameters to `DiffComposition`,
not processor-wide config; they describe what to include in a single impact analysis run, not how the processor
itself behaves. `CompositionFlags.scope` turns them into a namespace and a list of refs. `xr simulate` doesn't need a
namespace flag — the XR YAML carries its own (§1.3).

### 6.2 CompDiffProcessor

The `CompDiffProcessor` powers `composition simulate` and `project simulate`. Where `DiffProcessor` answers "what changes if I apply this XR?",
`CompDiffProcessor` answers "what changes for every XR currently using this composition if I update it?"

#### 6.2.1 Interface and Implementation

```go
// CompDiffProcessor defines the interface for composition diffing.
type CompDiffProcessor interface {
    // DiffComposition processes composition changes and returns their impact on existing XRs for
    // the caller to render. When `resources` is non-empty, impact analysis is restricted to the
    // named composites, each resolved against every supplied composition by a preflight pass. The
    // output is nil only when the call fails before analysis (a ref relevant to no supplied
    // composition); otherwise it is returned even with an error.
    DiffComposition(ctx context.Context, compositions []*un.Unstructured, namespace string, resources []k8stypes.NamespacedName) (*dt.CompDiffOutput, error)

    Initialize(ctx context.Context) error
    Cleaner
}
```

`DefaultCompDiffProcessor` holds a `DiffProcessor` (as a named `xrProc` field) and a `CompositionClient`, and orchestrates:

1. **Discover affected XRs.** For each input composition: list cluster XRs whose `compositionRef`/`compositionSelector`
   resolves to it. Optional filters: `--namespace` (scope to one namespace), `--name` (limit to specific composite
   names; a bare name takes `--namespace`, see `CompositionFlags.scope`).
2. **Partition by whether the XR would adopt the diffed composition.** `partitionXRsByUpdatePolicy` drops an XR when it
   would not pick up the change. `classifyXR` holds the per-XR rules, evaluated in order: (a) the XR has a
   `metadata.deletionTimestamp` — reason `deleting`; (b) `compositionUpdatePolicy: Manual` (pinned via
   `compositionRevisionRef`) unless `--include-pinned` is set — reason `manual_policy`; or (c) an Automatic XR whose
   `compositionRevisionSelector` does not match the diffed composition's `metadata.labels` — reason
   `revision_selector_mismatch`. Because a CompositionRevision inherits the Composition's labels, the edited composition
   file *is* the prediction of the new revision, so (c) needs no extra cluster fetch. `--include-pinned` governs only
   (b); (a) and (c) stay dropped regardless, since those XRs genuinely would not select the resulting revision.

   Keeping an XR and re-pointing it are separate facts, so `classifyXR` returns an `xrDisposition` rather than just a
   drop-or-keep: a Manual XR kept by `--include-pinned` is marked `pinnedToRevision`, because opting into *analysing* it
   does not unpin it from the revision its `compositionRevisionRef` already names. `partitionXRsByUpdatePolicy` therefore
   returns a `repointing` count alongside `kept`, and it is that count — not `len(kept)` — that feeds
   `RevisionImpact.RepointedComposites`. Conflating the two overstated the field under `--include-pinned` (issue #479).

   Deletion is checked first because it supersedes the policy rules entirely: Crossplane's composite reconciler takes its
   deletion path for such an XR, tearing composed resources down rather than composing them. Rendering it therefore
   yields no composed resources, so any impact analysis for it would be meaningless — and, before this exclusion existed,
   could fail outright and abort the whole run (issue #452).

   Note this reads `metadata.deletionTimestamp` with the standard `unstructured` accessor, unlike
   `compositionUpdatePolicy` and `compositionRevisionSelector`, which use bespoke readers that hard-error on a
   present-but-wrong-typed value. The difference is deliberate: those two are **spec** fields, user-authored and only as
   well-formed as the XRD's schema requires, so a malformed value is reachable and must not be silently defaulted.
   `deletionTimestamp` is apiserver-owned core metadata — not settable on create, always serialized as RFC3339 or absent
   — and both call sites receive only apiserver-sourced objects (`FindComposites` listings and `FetchCurrentObject`
   gets). A defensive reader there would add an unreachable error path threaded through three functions. The timestamp is
   normalized to UTC/RFC3339 for display, since `metav1.Time`'s default rendering is machine-local.
3. **Diff the composition itself.** Compute a top-level diff between the proposed composition and the cluster's current
   version, surfaced as `CompositionDiff`. `calculateCompositionDiff` returns a `compositionComparison` carrying both the
   diff to display (nil when equal) and a `ChangeScope` — `none`, `metadata` or `spec` — recording how much of the
   composition differs *at all*. The two come apart whenever a mask hides the only difference, and only the scope is
   allowed to gate step 3a. The scope is computed by re-running the comparison with every mask lifted (only when the
   masked comparison came back equal — the extra comparison is local, no API calls): `--ignore-paths` cleared, and
   `compare.Options.ForVerdict` set so the comparison's display-only suppressions stop hiding fields too. Both kinds of mask
   can hide a real difference, so neither may decide the verdict; see §6.8.2. `compositionChangeScope` then decides
   whether the difference reaches the spec by comparing the two `spec` subtrees directly. A composition absent from the
   cluster is `spec` by construction — there is no prior spec. When the displayed diff is empty but the scope is not
   `none`, `CompositionDiff.MaskedChangesOnly` is set so the renderer does not announce the composition as unchanged.

   3a. **Skip impact analysis for a change smaller than `--analyze-on`.** The per-XR work — one function render per XR,
   the dominant cost of a composition diff — is skipped when `ChangeScope.triggersAnalysis` says the difference is smaller than the
   user asked to analyse, and `CompositionDiff.ImpactAnalysisSkipped` is set so the renderer and structured output can
   distinguish "not evaluated" from "no affected XRs". At the default (`any-change`) that skips only a composition
   identical in everything Crossplane hashes: any revision it produced would carry the same spec, so no XR renders
   anything differently, and any downstream delta computed here would be caused by something other than this composition
   (drift, convergence lag, or a modeling artifact of the tool), which the tool cannot tell apart. Reporting them would
   attribute cluster state to a change that does not exist, and would also return `ExitCodeDiffDetected` for a
   composition the user did not change. `always` opts back in for the pre-edit convergence-baseline workflow.
   `spec-change` additionally skips a metadata-only difference. Gating on the *displayed* diff instead would mean masking
   a render-relevant path via `--ignore-paths` silently skips the analysis for a composition that genuinely changes the
   rendered output; hence the separate scope. See issues #453 and #472.

   **The skip suppresses work, never a consequence.** Whatever the setting, `CompositionDiff.RevisionImpact` reports what
   applying the composition does to CompositionRevisions — the scope, whether a revision is created, and how many
   composites would adopt it — because that is a mutative consequence of the apply and is independent of whether anything
   renders differently. This is what makes `--analyze-on` a cost knob rather than a correctness mode, and it is the reason
   the flag is acceptable at all: the only thing that varies across settings is how much work is spent looking for a
   rendered effect. It also means the two "skipped" messages the `-o diff` renderer emits (`skippedMessage`) must stay
   distinct. (Plan output pairs its own "Impact analysis skipped." with the revision-impact line, `result.go` in
   `internal/simulate/`, so the same distinction holds there.) An identical composition creates no revision and so genuinely cannot affect anything; a metadata-only skip
   under `spec-change` *does* create a revision and simply was not evaluated. Claiming the first guarantee for the second
   case would assert something the tool never established.

   The same rule governs step 2's output, which is why the skip check sits *after* it. The composites discovered, and
   which of them would not adopt the resulting revision and why, are settled by local reads with no render at all — so
   they are recorded before the early return: `AffectedResources.Total`, the per-reason filter counters, and the
   individual `filtered` impact entries, in either mode. The renderers list those entries only in `--name` mode
   (`CompositionDiff.Scoped`), where the user named those composites and expects to be told what happened to them, and
   otherwise report only the counters (`listedImpacts`). The human renderer mirrors this with
   `renderFilteredUnderSkip`, printed after the skip note. What the skip legitimately withholds is the `changed`/`unchanged`/`errored` verdict about the *kept* composites,
   which is exactly what the renders it did not run would have produced. Returning before step 2's accounting instead
   dropped real filter consequences and let a run report `affectedResources.total: 0` beside
   `revisionImpact.repointedComposites: 1` — a self-contradiction (issue #478).

   **What counts as "identical" is Crossplane's definition, not ours.** `Composition.Hash()`
   (`apis/apiextensions/v1/composition_hash.go`) hashes labels *and* annotations as well as spec, and the revision
   controller creates a revision whenever no existing one's `crossplane.io/composition-hash` label matches. So a
   composition differing only in metadata — most commonly the first client-side `kubectl apply` over an object created by
   SSA, Helm or a controller, which *adds* `last-applied-configuration` — is **not** identical: it produces a new
   CompositionRevision that Automatic composites re-point to. `ChangeScope` therefore mirrors `Hash()`'s scope: such a
   difference is `metadata`, not `none`, and is analysed by default rather than skipped. `ChangeScopeNone` — the only
   scope the default skips — fires only when nothing Crossplane hashes differs, in which case no revision is created and
   nothing can adopt anything.

   Deliberately *not* assumed: that a metadata-only difference renders identically. It usually will, since
   `NewCompositionRevisionSpec` copies the spec verbatim — but the revision's identity is observable from a template.
   Functions receive the whole XR (`AsState` → `xfn.AsStruct`), so a template reading
   `.observed.composite.resource.spec.crossplane.compositionRevisionRef.name` propagates the revision name into a
   composed resource, and that name is `<composition>-<hash[:7]>`. Revisions also inherit the composition's
   `metadata.labels`, which an XR's `compositionRevisionSelector` matches against, so a label-only edit can change which
   revision an XR selects. Predicting render-relevance from the shape of the change is therefore unsound; the render is
   what decides, which is why the analysis runs by default. This is also precisely why `spec-change` is a user judgement
   and not the default: choosing it asserts that none of the user's compositions can observe a revision's identity that
   way. The tool cannot make that assertion on their behalf, but they can — and when they do, `RevisionImpact` still
   records the revision the skipped analysis would have been about, by name, as `PredictedRevisionName`.

   **So the revision's identity is predicted, and rendered with.** Reporting the name is not enough: if a template can
   observe it, the composites have to be *rendered* with the name they would really be pointing at. Rendering them with
   their existing `compositionRevisionRef` — the behaviour before issue #474 — meant a template propagating the revision
   name produced the *stale* one, the resulting composed resource matched the cluster, and a real change was reported as
   no change at all with exit code 0. The default `--analyze-on` setting could not observe its own flagship consequence.
   So `predictRevision` derives the identity from Crossplane's own exported `Composition.Hash()`, and the processor's
   composition provider returns the resulting name as the `RevisionName` of the proposed composition (§6.1.1) for each
   composite that would re-point at it. `cliCompositionRevision` decides that with `classifyXR`, the same rule that
   partitions the composites, applied to the effective composite the provider is handed. The processor writes the
   name to the render input's ref, so it reaches the render but never the dry-run payload. For a claim the effective
   composite is the backing XR: the claim's own ref is never propagated under `Automatic`, so a name seeded onto the
   claim would reach nothing. The cluster's objects are never mutated — the impact analysis and removal detection
   still read identity from them — and only composites that would genuinely re-point are given the name. A
   `Manual`-policy composite surfaced by `--include-pinned` is not one of them: it stays pinned to its own ref, so
   seeding it would render it with a revision it never uses. Nor is an `Automatic` one whose
   `compositionRevisionSelector` rejects the new revision. Either keeps the ref it has.

   The name is the one thing this tool mirrors from upstream rather than calling: the `<composition>-<hash[:7]>`
   derivation lives in `NewCompositionRevision`, inside an `internal/` package, while the hash it consumes comes from
   the exported `Composition.Hash()`. `revisionIdentity` keeps upstream's two truncations and their `>=` guards verbatim
   — 63 characters for the `crossplane.io/composition-hash` label value (Kubernetes' limit on label values), 7 for the
   name suffix — so the degenerate `"unknown"` hash `Hash()` returns on a marshal error yields the same result here as
   it would in the cluster. That hash label is predictable by the same function, and is now stamped into the label set
   an XR's `compositionRevisionSelector` is matched against (`predictedRevisionLabels`); omitting it used to drop a
   composite whose selector keys on it as a selector *mismatch*, with a detail message pointing the user at their own
   composition labels instead.

   **When the name is not predictable, nothing is seeded and the tool says so.**
   `compositionComparison.revisionNamePredictable` is false in exactly one situation: the composition differs from the
   cluster's by nothing but `kubectl.kubernetes.io/last-applied-configuration`. A client-side `kubectl apply` derives
   that annotation's value from the file being applied (kubectl's `GetModifiedConfiguration`) rather than from the
   annotation the file itself carries, so the value the cluster ends up holding — which `Hash()` covers — is a function
   of the user's apply *mode*, not of the file: server-side apply leaves it alone, client-side rewrites it.
   `calculateCompositionDiff` establishes this with one more local comparison: the same mask-lifted view, with that
   single path (`compare.PathLastAppliedConfiguration`) ignored. Ordering matters, because the annotation must stay in
   the comparison that decides `ChangeScope` — it is a real difference and Crossplane hashes it — and be excluded only
   from this narrower question about identity. Before giving up on the name, `lastAppliedDescribes` checks whether the
   cluster's annotation, parsed as JSON, is semantically the file minus that annotation (empty `annotations` treated as
   absent, and only when the file does not carry the annotation itself). If so, a client-side apply recomputes the same
   value, the patch is empty and kubectl writes nothing, and server-side apply leaves it alone — so the composition is
   reported `ChangeScopeNone` with no revision created (issue #500). Otherwise the annotation is stale and a re-apply
   genuinely rewrites it. In that case `PredictedRevisionName` is omitted, the provider resolves no revision, the
   composites are rendered with the refs they have (the pre-#474 behaviour), and a warning says so. The alternative — seeding a name the tool invented
   — would manufacture a downstream diff on a converged cluster for exactly the compositions this feature exists to
   serve. Note what is deliberately *not* claimed when the guard fires: `CreatesRevision` stays true. The delta is real,
   and a stale annotation genuinely would be rewritten and mint a revision; it is only the revision's *identity* that is
   unknowable. (And for a client-side-applied composition carrying other edits too, the guard does not fire: the name is
   predicted from the file as supplied, so the suffix may differ from the eventual one. The change is still detected;
   only the predicted value is imprecise.)
4. **Diff each XR.** Delegate to the `xrProc` `DiffProcessor` via `DiffSingleResource`, supplying a
   `CompositionProvider` that returns the proposed composition for the affected XR's GVK and the cluster's composition
   otherwise (so nested XRs that use a different composition are diffed against their unchanged composition), and the
   predicted revision name for a re-pointing composite. The provider is handed the effective composite, so a claim
   reaches it as its backing XR and is matched by type rather than by its root key.
5. **Aggregate.** Produce a `CompDiffOutput` with composition-level changes, an `XRImpact` entry per XR, and an
   `AffectedResourcesSummary` (changed / unchanged / errored counts).

The processor deliberately does not default its own `RenderFunc` (it routes rendering through `xrProc`),
because `NewEngineRenderFn` allocates a Docker bridge network whose teardown lives on the XR processor's `Cleanup`.

### 6.3 DiffCalculator

The `DiffCalculator` is responsible for calculating differences between resources.

#### 6.3.1 Interface and Implementation

```go
// DiffCalculator calculates differences between resources.
type DiffCalculator interface {
    // CalculateDiff computes the diff for a single resource (the XR itself, or a composed resource).
    // applier says who applies a user-supplied XR or claim (§6.1.2 Applier); nil for composed resources
    // and nested XRs, which Crossplane applies.
    CalculateDiff(ctx context.Context, composite *un.Unstructured, desired *un.Unstructured, applier *plan.Applier) (*dt.ResourceDiff, error)

    // CalculateNonRemovalDiffs computes diffs for everything in the rendered set, returning the diffs and
    // what was rendered (types.RenderedResources, below). Splitting this from removal detection lets nested
    // XRs be processed before any "missing from render" decisions are made (a nested XR may render
    // additional resources that the parent's render does not see).
    // xr is diffed exactly as passed in — for DefaultDiffProcessor, the authored XR (§7.1) — never as rendered.
    CalculateNonRemovalDiffs(ctx context.Context, xr *cmp.Unstructured, desired render.CompositionOutputs, applier *plan.Applier) (map[string]*dt.ResourceDiff, types.RenderedResources, error)

    // CalculateRemovedResourceDiffs identifies the composed resources in the cluster under this XR that
    // Crossplane would garbage collect, given the merged renders, and produces removal diffs for them.
    CalculateRemovedResourceDiffs(ctx context.Context, xr *un.Unstructured, rendered types.RenderedResources) (map[string]*dt.ResourceDiff, error)
}
```

`types.RenderedResources` (in `internal/diff/types`, so the calculator's mock can name it) records each rendered composed
resource under two identities, because its two consumers mean different things by "the same resource":

- its **diff key**, i.e. Kubernetes identity. `InputValidator.RecordRender` receives these (`Keys()`), since two inputs
  reaching one object conflict whatever composed them (§6.7a);
- its **composition resource name** (`crossplane.io/composition-resource-name`), as desired by the composite whose
  render produced it (`AddDesired`/`Desires`, keyed by the composite's version-independent identity). A composition
  resource name is unique only within its composite, so a root XR and a nested XR may both use `bucket`. The composite
  recorded is the one render consumed (`desired.CompositeResource`): for a claim, its backing XR.

**Removal detection matches Crossplane's garbage collector.** In crossplane v2.5.0
(`internal/controller/apiextensions/composite/composition_functions.go`), `ExistingComposedResourceObserver.
ObserveComposedResources` observes each resource in a composite's `resourceRefs`, keyed by its composition resource
name, skipping any another controller owns. `DeletingComposedResourceGarbageCollector.GarbageCollectComposedResources`
then deletes each observed resource whose name is not a key of the desired resources, unless it has no controller
reference. `CalculateRemovedResourceDiffs` applies the same rule. It walks the XR's resource tree, and treats a composed
resource as removed only when its controller reference names the composite it hangs from in the tree (by UID) and that
composite's render no longer desires its composition resource name. A composite that was not rendered, such as a nested
XR being removed, desires nothing, so what it composed is removed with it. With Composition deletion policies enabled
(`WithFunctionControlledDeletion`), Crossplane also skips resources already being deleted and keeps referencing them
until they are gone; the diff does not model this.

Matching is deliberately not by diff key. A resource Crossplane composed at `v1beta1`, which a new revision renders at
`v1beta2`, is still named at `v1beta1` in the XR's `resourceRefs`, so a key match would report it removed. Crossplane
updates it in place. The false removal also contradicted the resource's own modification at `v1beta2`, which made `xr`
refuse to combine the two diffs of one object (#552). The reverse case is an error. If a composite stops rendering one
composition resource name but renders the same object again under another, Crossplane garbage collects the object
before it applies the new rendering, so it would delete the object and create it again. No single diff shows that, so
the XR fails.

The two-phase split (`CalculateNonRemovalDiffs` + `CalculateRemovedResourceDiffs`) is load-bearing: when an XR contains
nested XRs, the parent must finish processing its children before the framework can decide what counts as "removed".
Otherwise nested-only resources would be falsely flagged as removals because they don't appear in the parent's render
output.

The `DefaultDiffCalculator` handles:

- Retrieving current resources from the cluster (via `ResourceManager`)
- Round-tripping the desired state through the apiserver to determine the would-be state
- Comparing current and would-be state via `compare.GenerateDiff`
- Identifying resources that would be removed

```go
func NewDiffCalculator(
    apply k8.ApplyClient,
    access k8.AccessChecker,
    tree xp.ResourceTreeClient,
    resourceManager ResourceManager,
    logger logging.Logger,
    diffOptions compare.Options,
    dryRunOn DryRunOn,
    predictor Defaulter,
    keepEqual func(*un.Unstructured) bool,
) DiffCalculator
```

The `AccessChecker` and `DryRunOn` are constructor parameters rather than post-construction setters, so a calculator
cannot exist in a state where it is about to reach the apiserver without knowing what it is permitted to do. The
`predictor` (a lenient `Defaulter`, §6.5a) is a constructor parameter for the same reason in reverse: it is what the
calculator shows for an addition when it does *not* reach the apiserver. `keepEqual` is `ProcessorConfig.KeepEqualDiffs` (§6.1.2): equal diffs it
matches are kept for simulate's provider plans. The `ProcessorConfig.Factories.DiffCalculator`
factory type carries the same signature. `diffOptions` (from `ProcessorConfig.GetCompareOptions`) carries only
what decides the comparison, `IgnorePaths` and `ForVerdict`; presentation settings stay in `renderer.DiffOptions`, so
the calculator does not depend on the renderer package.

#### 6.3.2 Computing the would-be state

Which request is issued depends on whether the resource exists, because they are different operations, not two modes of
one:

| Case | Request |
|------|---------|
| `current != nil` | Server-side apply, `dryRun=All`, under the field owner read from the existing object's `managedFields` (so the merge matches what Crossplane itself would produce). For the user-supplied XR or claim the owner is its applier's instead (`userApplierFieldOwner`), and a client-side applier is modelled as kubectl's three-way merge patch (`dryRunClientSideApply`). |
| `current == nil`, `DryRunOnAll` | `Create` with `dryRun=All` and `FieldOwnerDefault`. |
| `current == nil`, `DryRunOnExisting` | No request; the rendered object plus locally predicted CRD defaults (§6.5a) is used, marked `DryRunSkipDisabled`. |

Server-side apply cannot serve the addition path at all. `DryRunApply` issues a PUT-shaped request to a named path, and
an addition relying on `metadata.generateName` has no name; SSA has no `generateName` equivalent. `Create` is also the
narrower permission ask (`create` alone, versus `create` + `patch` for a *creating* SSA apply) and the semantically
correct primitive for "plan before apply".

Both paths send a payload prepared by a single `sanitizeForDryRun` helper, which deep-copies the object and drops
`metadata.{resourceVersion,uid,creationTimestamp,generation,selfLink,managedFields,ownerReferences}`. All seven are
either server-assigned or rejected on input, and all seven are stripped from display by `cleanupForDiff` regardless, so
removing them costs nothing in output. Two of them fix real failures on the *existing* path as a side effect: a stale
`resourceVersion` from a user's input file (plausible for anything exported with `kubectl get -o yaml`) makes the
apiserver reject the request on optimistic concurrency, and client-go's dynamic `Apply` refuses outright any object with
`managedFields` populated. `DefaultDiffProcessor` already guarded the XR against both; composed resources had no
equivalent.

A payload is exactly what was rendered — for the XR, what was authored — and never carries locally predicted defaults,
on either path. Under server-side apply every field present in the request claims ownership, so a field defaulted
locally would take over a value another manager set and report a change the real apply would not make (#503). The
apiserver applies its own defaults to what it is sent, on a dry-run create just the same.

Three fields are restored from our side after a successful dry-run create:

- **`ownerReferences`, whenever the rendered object had them.** Stripping them from the request is not the same as
  dropping them from the desired state: the real apply creates the object with its rendered controller reference, and
  render-overlap detection (`InputValidator`, §6.7a) reads that reference to name the XR that would control each
  composed resource. Without the restoration, two XRs contending for one new object would be reported as merely
  producing it differently. Any references the server returned (only a mutating webhook could have added one) are kept
  after the rendered ones.
- **Identity, when the request carried `generateName` and no `name`.** The apiserver runs `names.Generator` in
  `rest.BeforeCreate`, ahead of the dry-run short-circuit at the storage layer, so it invents a random name that would
  make the diff differ on every run. For a *named* resource the server's name is kept, so a mutating webhook that
  rewrites a name still surfaces.
- **`status`, whenever the rendered object had one.** Composition pipelines are allowed to write their own status, so a
  rendered status is authored content. The apiserver contributes nothing to status on create (it is a subresource) and
  returns it empty, so taking the server's value would delete the user's output under the banner of fidelity.

#### 6.3.3 Degrade, report, or fail

An addition that could not be verified falls back to the rendered object with locally predicted CRD defaults (§6.5a)
and carries a `DryRunInfo` saying why. The
calculator raises no warning about it: what to tell a human, and how to group it, is a presentation decision, so the
renderers derive the summary from the `DryRunInfo` on the diffs (§6.8.1 Interfaces, *Summary of unverified
additions*). `DryRunInfo.Detail` is the apiserver's own
`Status().Message`, not the wrapped error, because `ApplyClient` wraps with the resource's name: as a cause, that
would make every resource's summary a distinct warning. A resource the cluster
*refuses* is a finding, not a degradation, and becomes a `SchemaValidationError` via `NewAdmissionRejectionError` —
exit code 2, with a `ResourceValidationFailure` whose single `FieldValidationError` has `Type: "admission"`. The
classification is by status class only, never by message text:

| Outcome of the dry-run create | Handling |
|-------------------------------|----------|
| `nil` | Merge as above; no `DryRunInfo`. |
| `errors.Is(err, ErrUnresolvableGVK)` | Fail (exit 1). Checked **first**, before any status class — see below. |
| `IsInvalid` (422) | Report: cluster rejection. |
| `IsForbidden` (403) | Ambiguous — resolved by `AccessChecker`, below. |
| `IsInternalError` / `IsServiceUnavailable` / `IsTimeout` | Degrade, `DryRunSkipWebhookUnavailable`. |
| `IsAlreadyExists` (409) | Fail (exit 1). `FetchCurrentObject` reported no existing resource, so either its matching logic is wrong or something created the resource underneath us; the diff rests on a false premise either way. |
| anything else | Fail (exit 1). |

`DryRunSkipWebhookUnavailable` is named for its dominant cause but the predicate is broader: it means the apiserver could
not complete the admission chain. `DryRunInfo.Detail` always carries the apiserver's own message, so the specific cause
is never lost.

`ErrUnresolvableGVK` must be tested before anything else in that table, and the reason is that status class alone is not
sufficient to classify these errors — which is the one place the "classify by status class, never by message" rule needs
a carve-out. Both dry-run methods resolve the GVK through discovery themselves (`apply_client.go`), and a discovery 404
for an unserved group/version is `apierrors`-`NotFound`: identical in shape to `NamespaceLifecycle` refusing a resource
whose type is perfectly fine. A discovery 503 or timeout is likewise identical to the apiserver failing admission. So
without the sentinel, an unknown type would be degraded as `namespaceNotFound` and a transient discovery outage as
`webhookUnavailable` — in both cases pointing the user at the wrong root cause, and in both cases *degrading* where the
tool should fail, since a type the cluster does not serve cannot be diffed at all. The client therefore joins a sentinel
onto the resolution failure and the calculator classifies on that, rather than inferring cause from shape.

The gap this closes is narrow but real. Earlier guards catch most unresolvable types:
`removeNamespacesFromClusterScopedResources` runs before diff calculation and fails on any composed resource whose scope
cannot be determined. But scope determination falls back to a **CRD lookup** when discovery fails, whereas `GVKToGVR` is
**discovery-only** — so a CRD whose version is not `served`, or one created moments before discovery caught up, passes
the scope check and reaches the dry run. (`IsCRDRequired` has a related gap, assuming any `*.k8s.io` group other than
`apiextensions.k8s.io` is built-in without consulting discovery, but for composed resources the scope check shadows it.)

The existing-resource path (`classifyApplyFailure`) uses the same rejection classification, and that is a deliberate
behaviour change rather than a side effect. A validating-webhook rejection of an existing resource used to surface as a
plain tool error (exit 1). Had only the addition path been given the new classification, the exit code for one cluster
fact would have come to depend on whether the resource happened to exist already — a fresh asymmetry in the change whose
whole purpose is removing one. It is now exit 2 on both paths.

That path never *degrades*, though: see §3.4 item 6.

A `NotFound` from a dry-run create is classified as a **degradation**, not a rejection, and the reasoning is worth
recording because it is the one place where "the cluster refused this object" is the wrong reading. `GVKToGVR` has
already resolved the resource, so in practice a `NotFound` here is `NamespaceLifecycle` admission reporting that the
target namespace does not exist. A quota or webhook refusal describes the object and will still hold when the user
applies; a missing namespace is a *precondition they are very often about to satisfy in the same apply* — a `Namespace`
and the resources inside it in one `kubectl apply -f ./manifests/` is routine. The engine cannot know whether that
`Namespace` is part of the apply being previewed, so reporting a finding would break a supported workflow over something
that may well not be true by the time it matters. The resource degrades with
`DryRunSkipNamespaceNotFound`, and a consumer that *does* want to treat bootstrap order as a failure can gate on that
`skipReason`.

This was found by crossplane-diff's e2e suite rather than by design review: its `TestDiffConcurrentDirectory` diffs
21 XRs into a namespace that is never created, and the first cut of this feature failed the whole run. This repository
has no e2e suite; the case is covered by `AdditionInMissingNamespaceDegradesRatherThanFailing` in
`cmd/crossplane/xr/integration_test.go`, since envtest's apiserver enforces `NamespaceLifecycle`.

#### 6.3.4 Why a `SelfSubjectAccessReview`, and why lazily

`Forbidden` is overloaded. The apiserver returns 403 from the authorizer when RBAC denies the verb, and equally from
`ResourceQuota` and from any validating webhook that chooses that status. Only the first is an environment limitation to
be degraded past; the others are findings the user needs. Treating every 403 as "degrade" would silently swallow them,
and reading the 403's *message* to tell them apart would rest a correctness decision on unversioned apiserver prose.

So the tool asks the authorizer directly, through `AccessChecker.Can` (§6.9.1). `!allowed` means degrade (nothing was
learned about the resource); `allowed` means the cluster looked at this object and refused it, which is reported. An
`AccessChecker` error is neither: the tool holds a 403 it cannot classify, and says so as a plain error rather than
asserting a finding it has not established or hiding one.

Two properties make this affordable. The review is consulted **lazily** — only once a dry run has actually returned 403
— so the happy path costs no extra calls at all. And answers are **memoized on `{gvr, namespace, verb}`**, so the
unhappy path costs one review per distinct question rather than one per resource. The verb is part of the key because
holding `patch` but not `create` on one GVK is precisely the configuration this feature exists to cope with; reusing one
verb's answer for the other would invert the decision being made.

### 6.4 ResourceManager

The `ResourceManager` handles resource-related operations such as fetching current resources, walking the live resource
tree, and managing ownership references.

```mermaid
classDiagram
    note "Loaders live in pkg/load. simulate's -f inputs load through LoadInputs (internal/simulate/inputs.go), which uses NewExactCompositeLoader with WithoutPipelineInputs"

    class Loader {
        <<interface>>
        +Load() ([]*Unstructured, error)
    }

    class CompositeLoader {
        -loaders []Loader
        +Load() ([]*Unstructured, error)
    }

    class MultiLoader {
        -loaders []Loader
        +Load() ([]*Unstructured, error)
    }

    class FileLoader {
        -path string
        +Load() ([]*Unstructured, error)
    }

    class StdinLoader {
        +Load() ([]*Unstructured, error)
    }

    class FolderLoader {
        -path string
        +Load() ([]*Unstructured, error)
    }

    class YamlStream {
        <<function>>
        +YamlStream(reader) ([][]byte, error)
    }

    class streamToUnstructured {
        <<function>>
        +streamToUnstructured(stream, skipPipelineInputs) ([]*Unstructured, error)
    }

    class LoadInputs {
        <<function>>
        +LoadInputs(paths, validate) ([]*Unstructured, error)
    }

    class SchemaValidator {
        <<interface>>
        +ValidateResources(ctx, xr, composed) error
        +EnsureComposedResourceCRDs(ctx, resources) error
        +ValidateScopeConstraints(ctx, resource, ns, isClaimRoot) error
    }

    class DefaultSchemaValidator {
        -defClient DefinitionClient
        -schemaClient SchemaClient
        -resourceClient ResourceClient
        -logger logging.Logger
        +ValidateResources(ctx, xr, composed) error
        +EnsureComposedResourceCRDs(ctx, resources) error
        +ValidateScopeConstraints(ctx, resource, ns, isClaimRoot) error
    }

    class ResolveResourceScope {
        <<function>>
        +resolveResourceScope(ctx, rc, sc, logger, gvk) (extv1.ResourceScope, error)
    }

    class SchemaValidate {
        <<function>>
        +validate.SchemaValidate(ctx, resources, crds) (*ValidationResult, error)
    }

    CompositeLoader ..|> Loader
    MultiLoader ..|> Loader
    FileLoader ..|> Loader
    StdinLoader ..|> Loader
    FolderLoader ..|> Loader

    LoadInputs --> CompositeLoader : NewExactCompositeLoader
    CompositeLoader --> Loader
    MultiLoader --> Loader

    FileLoader --> YamlStream
    StdinLoader --> YamlStream
    FolderLoader --> YamlStream

    FileLoader --> streamToUnstructured
    StdinLoader --> streamToUnstructured
    FolderLoader --> streamToUnstructured

    DefaultSchemaValidator ..|> SchemaValidator
    DefaultSchemaValidator --> SchemaValidate
    DefaultSchemaValidator --> ResolveResourceScope
```
*Figure 4: Resource loading and validation architecture showing how resources are loaded and validated*

`streamToUnstructured` appends each Composition pipeline step's `input` as a manifest of its own unless told to skip
them, which `crossplane validate` relies on to schema-check function inputs. Simulate's `LoadInputs` passes
`WithoutPipelineInputs`, because a pipeline input is part of its Composition, not a resource to diff: no synthetic
input manifests reach the diff engine.

#### 6.4.1 Interface and Implementation

```go
// ResourceManager handles resource-related operations like fetching, updating owner refs,
// and identifying resources to be removed.
type ResourceManager interface {
    // FetchCurrentObject retrieves the current state of an object from the cluster.
    // Used for both name-based and generateName/label-based lookup.
    FetchCurrentObject(ctx context.Context, composite *un.Unstructured, desired *un.Unstructured) (*un.Unstructured, bool, error)

    // UpdateOwnerRefs ensures all OwnerReferences have valid UIDs (synthesizing dry-run UIDs
    // for resources that don't yet exist).
    UpdateOwnerRefs(ctx context.Context, parent *un.Unstructured, child *un.Unstructured)

    // FetchObservedResources walks the live resource tree under an XR and returns the composed
    // resources that XR controls: those carrying crossplane.io/composition-resource-name whose
    // controller reference, if any, is the XR itself. A nested XR's own children are excluded; they
    // belong to the nested XR's observed set, assembled when it is rendered. Used to preserve the
    // identity of nested XRs across re-renders (so re-rendering doesn't appear to "create" a child
    // XR that already exists). The scoping is mandatory, not tidiness: see §9.5.4. Per-node fetch
    // errors recorded on the tree are not ignored: a NotFound child is skipped with a warning, and
    // any other node error (or any error on the root) fails the call; see §9.5.4.
    FetchObservedResources(ctx context.Context, xr *cmp.Unstructured) ([]cpd.Unstructured, error)
}
```

The `DefaultResourceManager` handles:

- Looking up resources by name
- Looking up resources by labels and annotations (`crossplane.io/composition-resource-name`, claim-name labels) for
  resources rendered with `generateName`
- Walking the resource tree (via `ResourceTreeClient`) to enumerate observed children of an XR
- Managing owner references and synthesizing UIDs for dry-run
- Warning when a resource found by name already belongs to another composite, by comparing its
  `crossplane.io/composite` label with the label the composite's composed resources carry. For an XR that is the XR's
  name. A claim composes nothing itself: Crossplane labels its composed resources with its backing XR's name, so a
  claim is compared by the XR its `spec.resourceRef` names or, when it is not bound yet, by its own name, the name
  `CompositeResolver` gives the backing XR it synthesizes (#534). The composite passed to `FetchCurrentObject` stays
  the claim, because the claim-label lookup and the claim's owner-reference handling need it.

### 6.4a CompositeResolver

The `CompositeResolver` computes the **effective composite**: what Crossplane would actually reconcile for a composite as
supplied, given what the cluster already holds. `ResourceManager` fetches; this decides what the fetched state means. It
is a concrete struct built by `NewDiffProcessor` from the processor's `ResourceManager` and `DefinitionClient`, so it
is tested through those.

```go
type EffectiveComposite struct {
    Authored  *cmp.Unstructured // the input (see SanitizeXR); never modified; the dry-run payload
    Cluster   *un.Unstructured  // Authored's cluster copy, or nil; for a claim, the claim
    Backing   *un.Unstructured  // a claim's backing XR as the cluster holds it, or nil
    Effective *un.Unstructured  // the XR Crossplane would compose, before CRD defaulting
    IsClaim   bool
}

// Composed is the cluster object whose composed resources Effective observes: Backing for a claim, Cluster otherwise.
func (c EffectiveComposite) Composed() *un.Unstructured

func NewCompositeResolver(resources ResourceManager, defs xp.DefinitionClient, logger logging.Logger, advisories dt.Advisories) *CompositeResolver

// Resolve computes the effective composite. existing is Authored's cluster copy when the caller has it already
// (a nested XR found among its parent's observed resources); otherwise Resolve fetches it.
func (r *CompositeResolver) Resolve(ctx context.Context, authored *cmp.Unstructured, existing *un.Unstructured) (EffectiveComposite, error)
```

- **An XR.** Effective is Authored plus, from Cluster, its UID and each of the fields Crossplane writes that Authored
  leaves out: `compositionRef` (the composite reconciler selects it once and never re-selects), `compositionRevisionRef`
  (the reconciler selects it) and `compositionUpdatePolicy` (the apiserver defaults it). Each is copied at whichever of
  the v2 (`spec.crossplane.*`) and v1 (`spec.*`) paths the cluster copy holds it at, and a field Authored sets at either
  path wins, which is how a `Manual` composite is moved to another revision. An apply that omits a field leaves it in
  place, so this is the state the reconcile would see. The UID matters because render keeps an input UID and checks
  observed resources' controller references against it.
- **A claim.** Backing is the XR the claim's `spec.resourceRef` names. A claim with no cluster copy, or one Crossplane
  has not bound yet, gets a backing XR synthesized by upstream's `ConvertClaimToXR`, under the claim's name; a
  `resourceRef` naming an XR that does not exist gets one under the ref's name, with a warning, because that is the XR
  the claim syncer would create. Any other fetch error is fatal (#533). Effective is the backing XR with the claim's spec
  synced in by `syncClaimSpec`, which mirrors upstream's claim syncers (`internal/controller/apiextensions/claim/
  syncer_ssa.go` and `syncer_csa.go`, crossplane v2.5.0) using the same `xcrd` field sets they do: the claim's spec is
  propagated minus the claim's own fields and the XR machinery a claim must not set; `compositionRevisionRef` is
  propagated only when the backing XR's policy is `Manual`, since under `Automatic` the XR controller owns it; and
  `spec.claimRef` is set to the claim. The SSA syncer applies that with its own field manager, so a field the claim no
  longer has leaves the XR, while the fields the XR controller writes (the three above, plus `resourceRefs` and
  `writeConnectionSecretToRef`) survive and are kept from Backing. Not modelled: an XRD's `enforcedCompositionRef`,
  under which the claim's `compositionRef` is not propagated either.

The processor calls it once per composite, before anything reads the composite's composition, revision or policy
(§7.1). A nested XR's cluster copy is the one `ProcessNestedXRs` already found (among its parent's observed resources,
or by its fallback lookup), so it is not fetched again. The `DiffCalculator` still fetches each composite once more for
its own dry run (§6.3). The `compositionRevisionRef` Effective carries is what the composition provider sees, and so
what a `Manual` pin is resolved from; once the provider has resolved a revision, the processor points the render input's
ref at it (§6.1.1), as the reconciler would before composing.

### 6.5 SchemaValidator

The `SchemaValidator` validates resources against their schemas and enforces Crossplane v2 scope rules before diffs are
calculated.

#### 6.5.1 Interface and Implementation

```go
// SchemaValidator handles validation of resources against CRD schemas.
type SchemaValidator interface {
    // ValidateResources validates resources using schema validation.
    ValidateResources(ctx context.Context, xr *un.Unstructured, composed []cpd.Unstructured) error

    // EnsureComposedResourceCRDs ensures we have all required CRDs for validation, fetching them
    // lazily from the cluster the first time a GVK is encountered.
    EnsureComposedResourceCRDs(ctx context.Context, resources []*un.Unstructured) error

    // ValidateScopeConstraints enforces Crossplane v2 scope rules: namespaced XRs cannot own
    // cluster-scoped composed resources (claims are the only allowed cluster→namespace exception),
    // and namespaced composed resources must live in the XR's namespace.
    ValidateScopeConstraints(ctx context.Context, resource *un.Unstructured, expectedNamespace string, isClaimRoot bool) error
}
```

`NewSchemaValidator` takes a `k8.SchemaClient`, a `k8.ResourceClient`, an `xp.DefinitionClient` and a logger. The
`ResourceClient` is there for scope resolution — see §6.5.2.

The `DefaultSchemaValidator` handles:

- Loading CRDs from the cluster on demand: the XR's (or claim's) and each composed resource's, and no others. Nothing
  is loaded when the processor initializes, so an XRD unrelated to the input, or a missing CRD for one, does not affect
  the run, while a missing CRD for the input itself fails it
- Validating resources against those schemas via the upstream `pkg/validate.SchemaValidate` structured API
- Enforcing scope constraints across the rendered tree

`SchemaValidate` returns a `*pkgvalidate.ValidationResult` with typed per-resource records — `ResourceValidationResult`
entries containing `FieldValidationError` records with type tags (`schema`, `cel`, `unknownField`, `defaulting`), field
paths, messages, and offending values. The validator surfaces this structure to callers in two ways:

- A `SchemaValidationError` carries the `*ValidationResult` so error-handling code can inspect typed failures
  programmatically.
- The structured-output renderers expose it on the wire as `OutputError.ValidationFailures` (see §6.8.3), so JSON/YAML
  consumers don't need to parse the human-readable `Message` string.

`ValidateResources` is read-only. `SchemaValidate` deep-copies its inputs and applies CRD defaults to its own copy
before validating, so a field that is both required and defaulted validates without the caller's objects being touched.
They must not be touched: the resources it validates — the authored XR and the rendered composed resources — go on to
become dry-run payloads, and a locally defaulted field in a payload claims ownership of it (§6.3.2, #503). Defaults are
predicted locally only by the `Defaulter` (§6.5a).

Every rendered resource is handed to `SchemaValidate`, including built-in Kubernetes types that have no CRD.
`SchemaValidate` validates those against a scheme it embeds (`kubescheme` plus `apiextensions` and `apiregistration`)
rather than reporting them as `ValidationStatusMissingSchema`, so excluding them would discard real coverage — a
`ConfigMap` with a misspelled `data` key would validate clean. Only a kind that is neither a known built-in nor backed
by a CRD reports a missing schema.

#### 6.5.2 Determining resource scope

Scope determination is shared by `ValidateScopeConstraints` and the XR processor's
`removeNamespacesFromClusterScopedResources`, via the package-level `resolveResourceScope` helper. It returns an
`extv1.ResourceScope` and consults two sources in order:

1. **Discovery** (`ResourceClient.IsNamespacedResource`), which knows every kind the API server serves. This is the
   primary source because built-in types like `Secret`, `ConfigMap` and `Namespace` have no CRD and so cannot be
   resolved from one.
2. **The CRD** (`SchemaClient.GetCRD`), as a fallback for when discovery cannot answer but the kind is a custom
   resource whose CRD is still readable.

If neither source can answer, the diff fails rather than guessing — and the error reports both failures, since
discovery failing for a reason unrelated to the kind (connectivity, RBAC) is worth surfacing rather than leaving hidden
behind the CRD error it causes. This mirrors how `RequirementsProvider` resolves scope for extra-resource selectors.

### 6.5a Defaulter

The `Defaulter` predicts the defaults the apiserver would apply to a resource from its CRD's schema. It never modifies
its input; it returns a defaulted copy.

```go
type Defaulter interface {
    // Default returns a copy of obj with its CRD's defaults applied, and the version that CRD stores
    // obj at when that is not obj's own version ("" otherwise). obj itself is never modified.
    Default(ctx context.Context, obj *un.Unstructured) (defaulted *un.Unstructured, storageVersion string, err error)
}

// DefaultingPolicy says what a Defaulter does with a resource it finds no CRD for.
type DefaultingPolicy int

const (
    StrictDefaulting  DefaultingPolicy = iota // fail
    LenientDefaulting                         // return an unchanged copy
)

func NewDefaulter(sc k8.SchemaClient, dc xp.DefinitionClient, policy DefaultingPolicy) Defaulter
```

It finds an XR's CRD through the XRD that defines it, by name, among the CRDs loaded when the processor initialized;
any other resource's by GVK. A built-in type has none. Defaulting itself is upstream's `clixr.ApplyCRDDefaults`. A CRD
that is found but does not define the resource's apiVersion is an error under either policy.

It has exactly two uses, one per policy:

- **Strict, for the render input.** `DefaultDiffProcessor` defaults the effective composite (§6.4a) before resolving its
  composition and rendering it, so both see the spec Crossplane would: an XRD's `defaultCompositionUpdatePolicy:
  Manual` decides which revision a new XR resolves to. It defaults *after* the cluster's fields are inherited, so that a
  default never overrides a value the cluster holds (a `Manual` policy, say). Rendering without those defaults could
  produce a wrong diff, so a missing XRD or CRD is an error.
- **Lenient, for prediction.** An addition with no apiserver result — `--dry-run-on=existing`, or one of the
  degradations in §6.3.3 (namespace not found, webhook unavailable, forbidden) — is shown defaulted
  (`DefaultDiffCalculator.predictLocally`). This is best effort: built-in types and unknown CRDs come back unchanged,
  and the schema validator, not the `Defaulter`, is the gate on missing CRDs.

What it returns is never sent to the apiserver (§6.3.2), which is also why it is kept out of `SchemaValidator`: the
resources validation sees go on to become payloads.

The prediction covers CRD `default:` values only. It does not model mutating admission or admission plugins, so a
fallback diff can be incomplete. Nor does it model a multi-version CRD's storage version. It defaults against the
requested version only, while the cluster may also apply the storage version's defaults and convert the resource
through it, so the stored object can differ from the diff. That cannot be predicted without the conversion, but it can
be named (#528). `Default` returns the storage version of the CRD it has already resolved whenever that differs from
the requested version. It returns `""` for a built-in type, an unknown CRD, a single-version CRD, or a request at the
storage version, whatever the conversion strategy. `predictLocally` records it as `DryRunInfo.StorageVersion`
(§6.8.3), and the unverified-addition warning notes it (§6.8.1). The strict render-input use discards it, and
defaulting itself is unchanged. It does not prune fields the schema leaves undeclared either, but that cannot show in
a diff: schema validation rejects such a field as an `unknownField` error first.

### 6.6 RequirementsProvider

The `RequirementsProvider` provides extra resources that composition functions ask for via `RequiredResources`. It is a
concrete struct (not an interface) and is owned by the XR processor.

#### 6.6.1 Implementation

The `RequirementsProvider` handles:

- Caching frequently used resources to avoid re-fetching across the iterative render loop
- Fetching resources by name or label selector, scoped to the XR's namespace where appropriate. EnvironmentConfigs are
  fetched like any other required resource: by name with a GET, by label with a scoped LIST. Nothing is prefetched,
  so a run needs no permission to list every EnvironmentConfig in the cluster

**Unmet requirements are non-fatal.** A `matchName` selector that resolves to a NotFound (the referenced resource
doesn't exist) returns `(nil, false, nil)` from `processNameSelector` — no resources, not from cache, no error —
matching how `matchLabels` already handles a zero-match result and how upstream Crossplane treats unmet requirements in
`internal/xfn/required_resources.go`. The function pipeline sees an empty entry for that requirement key — exactly as
it would during real reconcile — and any user-facing diagnostic comes from the function's own conditions/results,
which the engine captures in the final render output. A debug log records the unmet requirement so a user running
with `--verbose` can trace why a composition behaved as if a required resource was missing. All other fetch errors
(RBAC denial, API server unreachable, etc.) still wrap and propagate, aborting the diff.

(Claim-to-XR synthesis for new claims is not a `RequirementsProvider` responsibility — it happens in
`CompositeResolver` (§6.4a) and delegates to upstream's `ConvertClaimToXR`. See §7.1.)

### 6.7 FunctionProvider

The `FunctionProvider` is the seam between the engine and Crossplane composition functions: it resolves which
functions a composition's pipeline runs. Starting, reusing and removing their containers is the render engine's job
(§6.7.2).

#### 6.7.1 Interface and Implementations

```go
// FunctionProvider resolves the function set used by a given composition.
type FunctionProvider interface {
    GetFunctionsForComposition(ctx context.Context, comp *apiextensionsv1.Composition) ([]pkgv1.Function, error)
    Cleaner
}
```

Simulate builds the provider chain in `functionProviderFactory` (`internal/simulate/run.go`), which it hands the
processor with `WithFunctionProviderFactory`; the processor wraps the result once more. Innermost first:

- **`CachedFunctionProvider`**: Lazy-loads functions per composition and caches them by composition name. Composition
  diff renders the same composition many times (once per affected XR), so the cluster is asked for a composition's
  functions once per run. It is safe for concurrent use, and each call returns its own deep copy, because the wrapping
  providers below and the render engine modify the functions they are given; `FunctionClient.GetFunctionsFromPipeline`
  copies out of its cache for the same reason. `FunctionClient` lists no Functions: it GETs each function a pipeline
  names the first time it is asked for, and caches what it finds and what the cluster does not have.
- **`MaterializingFunctionProvider`**: Replaces each function's package with the reference a `PackageMaterializer`
  loaded into the local Docker daemon, so functions whose images exist only in a `crossplane project run` control
  plane's local registry can run (`--local-registry`).
- **`ProjectFunctionProvider`** (twice): Resolves a pipeline step naming one of a project's functions to that project
  function instead of the cluster's. The inner one holds the project's dependency functions, the outer one its
  embedded (locally built) functions, so `ImageConfigFunctionProvider` rewrites only the former.
- **`ImageConfigFunctionProvider`**: Rewrites each function's package with the `ImageConfig` that matches it, as
  Crossplane does when it pulls a package (`--image-configs`, or a project's `imageConfigs`).
- **`EnvInjectingFunctionProvider`**: Added by `NewDiffProcessor` itself, outermost, when `MaxRecvMessageSize` is set.
  It upserts env pairs into each function's `render.crossplane.io/runtime-docker-env` annotation (`MAX_RECV_MESSAGE_SIZE`
  for `--max-recv-message-size`).

Providers only resolve functions; none starts a container, so `CachedFunctionProvider.Cleanup` is a no-op and every
wrapping provider delegates to the one it wraps. `Cleaner` stays on the interface so a provider that does hold
resources can release them: the processor's `Cleanup` calls it before the render engine's.

The providers do not handle Docker networking. `--crossplane-docker-network` (or `CROSSPLANE_DOCKER_NETWORK`, a field
of the embedded `render.EngineFlags`) is the knob for running simulate inside a Docker container (e.g. a GitHub Actions
container job), so that the spawned function containers join the caller's network instead of the default Docker
bridge, where they would be unreachable from the caller. Unset, `Runner.processorOptions` defaults it from the first
project function carrying a `render.crossplane.io/runtime-docker-network` annotation
(`EngineFlags.SetDefaultCrossplaneDockerNetwork`). `NewEngineRenderFn` passes it to `pkg/render`'s docker engine as
`render.EngineFlags.CrossplaneDockerNetwork`. The engine runs the crossplane-render container on that network, and its
`Setup` applies the `render.crossplane.io/runtime-docker-network` annotation to each function before its runtime
starts. Any non-empty value the user has pre-set on a function package is preserved. When the network is unset, the
first `Setup` creates a network for the run (§6.7.2).

#### 6.7.2 Function Containers and Run Ownership

The render engine (`EngineRenderFn`, §9.5.3) wraps a `render.Session` (`pkg/render/session.go`), which starts each
function's container on the first render that needs it and reuses it for every later render in the run. The session
ties everything it creates to the run through a `containerruntime.Run` (`internal/containerruntime/run.go`), so that a
run that dies without cleaning up (SIGKILL, an OOM kill, a second Ctrl+C, a CI runner tearing down the job) does not
leak them for good (crossplane-diff #525):

- **Labels.** The run ID is the session ID, generated by `containerruntime.NewSessionID`: `NewEngineRenderFn` never
  passes `EngineFlags.SessionID`, so simulate's `--session-id` labels only its diff server containers. The docker engine labels its render containers and the `crossplane-render-<suffix>` network it
  creates `render.crossplane.io/session=<run ID>`, beside `render.crossplane.io/managed-by=crossplane-cli`. Each
  engine's `Setup` (`injectSessionAnnotation`) sets the `render.crossplane.io/runtime-docker-session` annotation on
  every function that does not carry one already, which labels its container the same way. `Session.Start` annotates
  a copy of each function, never the caller's. A run's resources are exactly those carrying both labels with its ID;
  the run matches them with Docker label filters.
- **Network.** The docker engine creates its network in its first Setup and removes it in that Setup's cleanup, which
  can only succeed once no container is attached. `Session.Close` therefore stops every runtime first, then runs the
  Setup cleanups in reverse order, then `Run.Release` sweeps the run's leftover session networks and gives up the
  lease. When `--crossplane-docker-network` names the user's network, the docker engine uses it but creates no
  network, and the session does not sweep it, since it carries no session label. The containers on it do, so they are
  removed as usual. The local engine needs no network; its function containers carry the session label too.
- **Liveness.** A run holds an exclusive lock on `<user cache dir>/crossplane/runs/<run ID>.lock`
  (`containerruntime.DefaultLeaseDir`) while it has resources. The kernel drops the lock when the process exits,
  however it exits, so a lease that can be locked belongs to a dead run. This was chosen over labelling resources with
  a PID, host name and process start time because it needs no process table and is immune to PID reuse. It also works
  across processes, other worktrees and the many engines an integration-test binary runs at once, because the lock
  belongs to the open file and not the process. A per-user directory keeps one user's runs from judging another's.
  `render.Session` leases only a generated ID, since two processes sharing a supplied one would rename over each
  other's lease; the engine's ID is always generated.
- **Reaping.** Before it creates anything (`Run.Acquire`, from the session's first Setup), a run takes its lease and
  reclaims every dead run in the directory, following each container's recorded cleanup label: `Orphan` (or an unknown
  value) is left alone, `Stop` is stopped, `Remove` or no label is force removed; networks are removed after
  containers. On exit (`Session.Close`, from `EngineRenderFn.Cleanup`) the run sweeps its own resources the same way,
  then deletes its lease. Every failure is best effort: `NewEngineRenderFn` raises it as an advisory (§6.8.4), the lease
  file is kept so a later run retries, and the diff is not failed. A failed `Start` that may have left a container
  keeps the lease too.

Limitations: a run can only reclaim runs that share its lease directory, so a fresh CI container sharing only the
host's Docker socket leaves an earlier job's resources alone. A lease does not record which Docker daemon its run
used, so a run pointed at a different daemon (`DOCKER_HOST`, `docker context`) finds nothing to remove there and
retires the lease, leaving the dead run's resources on the first daemon. Windows is unsupported, since a file that is
open there cannot be renamed or removed (`lock_windows.go`); no run is reclaimed there.

Simulate's own Docker resources (the provider diff servers, `internal/diffserver/`) use the same `containerruntime.Run`
mechanism under the `simulate.crossplane.io` label domain (`containerruntime.DomainSimulate`), labelled with
`--session-id` when it is set; see `design/one-pager-cli-simulate.md`.

### 6.7a InputValidator

The `InputValidator` validates one `xr simulate` run's input set (`PerformDiff`). It is created per run by an
`InputValidatorFactory`, because it carries that run's state between its stages.

```go
type InputValidator interface {
    // ToRender returns the inputs to render, in input order, with duplicates already dropped.
    // An input with a non-nil Err was rejected before rendering and must not be rendered.
    ToRender() []types.ValidatedInput
    // RecordRender records the render of ToRender()[i]: every resource key it produced and its error.
    RecordRender(i int, rendered map[string]bool, err error)
    // Verdicts returns the final error for each group (indexed like ToRender()), or nil.
    Verdicts(groups []dt.XRDiffGroup) []error
    // RenderOverlaps returns the errors for renders that reach one resource irreconcilably.
    RenderOverlaps(groups []dt.XRDiffGroup) []error
}

type InputValidatorFactory func(advisories dt.Advisories, inputs []*un.Unstructured) InputValidator
```

`ValidatedInput` (a resource and its pre-render rejection, if any) lives in `internal/diff/types` rather than beside the
interface, so `MockInputValidator` in `internal/diff/testutils` can name it without an import cycle — the same reason
`FindCompositesOptions` lives there.

The only implementation, `bundleInputValidator` (`NewBundleInputValidator`, in `diffprocessor/overlap.go`),
treats the inputs as one change set; its rules are described under §6.8.3's grouped view. `PerformDiff` owns only the
wiring: it renders what `ToRender` returns, records each render, and reports `Verdicts` and `RenderOverlaps` errors as
group errors, `errors[]` entries and the returned error. The precedence of a managed-input verdict over that input's own
render failure is the validator's, applied in `Verdicts`.

### 6.8 Rendering and the Report Model

The processors return reports; they never write output. `simulate.Runner` presents a report in the format `-o`
selects (§6.8.2). The engine's renderer layer (`internal/diff/renderer/`) is the human-readable diff behind `-o diff`.
It has two interfaces, one for composite runs and one for composition runs. `-o plan`, `json` and `yaml` are
simulate's own result model, `simulate.Result`, mapped from the same reports.

```mermaid
classDiagram
    class DiffRenderer {
        <<interface>>
        +RenderDiffs(groups, errs, warnings) error
    }
    class CompDiffRenderer {
        <<interface>>
        +RenderCompDiff(output) error
    }
    class DefaultDiffRenderer {
        -logger logging.Logger
        -diffOpts DiffOptions
    }
    class DefaultCompDiffRenderer {
        -logger logging.Logger
        -diffRenderer DiffRenderer
        -opts DiffOptions
    }
    class DiffOptions {
        +Stdout io.Writer
        +Stderr io.Writer
        +UseColors bool
        +Compact bool
        +ContextLines int
        +MinimizeComposition bool
        +Replaced func(*ResourceDiff) bool
        +FullMessages bool
    }
    class XRReport {
        <<returned by PerformDiff>>
        +Groups []XRDiffGroup
        +Errors []OutputError
        +Warnings []OutputWarning
        +HasChanges() bool
    }
    class XRDiffGroup {
        +XR ObjectReference
        +NameGenerated bool
        +Diffs map[string]*ResourceDiff
        +Err *OutputError
        +Health CompositeHealth
    }
    class CompDiffOutput {
        <<returned by DiffComposition>>
        +Compositions []CompositionDiff
        +Errors []OutputError
        +Warnings []OutputWarning
        +HasChanges() bool
    }
    class CompositionDiff {
        +Name string
        +Scoped bool
        +Error *OutputError
        +CompositionDiff *ResourceDiff
        +AffectedResources AffectedResourcesSummary
        +ImpactAnalysis []XRImpact
        +ImpactAnalysisSkipped bool
        +MaskedChangesOnly bool
        +RevisionImpact RevisionImpact
    }
    class XRImpact {
        +ObjectReference
        +ComposedBy *ObjectReference
        +Status XRStatus
        +FilterReason FilterReason
        +FilterDetail string
        +Pinned bool
        +RenderedRevision string
        +Error *OutputError
        +Diffs map[string]*ResourceDiff
        +Health CompositeHealth
    }
    class RevisionImpact {
        +ChangeScope string
        +CreatesRevision bool
        +RepointedComposites int
        +PredictedRevisionName string
    }
    class ResourceDiff {
        +Gvk GroupVersionKind
        +Namespace string
        +ResourceName string
        +DiffType DiffType
        +LineDiffs []Diff
        +Current ResourceViews
        +Desired ResourceViews
        +DryRun *DryRunInfo
    }
    class DryRunInfo {
        +Performed bool
        +SkipReason DryRunSkipReason
        +Detail string
        +StorageVersion string
    }
    class OutputError {
        +ResourceID string
        +Message string
        +ValidationFailures []ResourceValidationFailure
    }
    class OutputWarning {
        +Message string
        +Context map[string]string
        +GroupBy []string
        +FormatWarning() string
    }
    class DryRunWarnings {
        <<functions in package result>>
        +DryRunWarnings(diffSets) []OutputWarning
        +XRDryRunWarnings(groups) []OutputWarning
        +CompDryRunWarnings(output) []OutputWarning
    }
    class Result {
        <<simulate, for -o plan|json|yaml>>
        +Plans []*ResourcePlan
        +Composites []CompositeResult
        +Compositions []CompositionResult
        +Errors []Error
        +Warnings []Warning
        +Notes []string
    }

    DefaultDiffRenderer ..|> DiffRenderer
    DefaultCompDiffRenderer ..|> CompDiffRenderer
    DefaultCompDiffRenderer --> DiffRenderer : reuses per composition
    DefaultDiffRenderer --> DiffOptions
    DefaultDiffRenderer ..> XRReport : renders its fields
    DefaultCompDiffRenderer ..> CompDiffOutput
    XRReport --> XRDiffGroup
    XRDiffGroup --> ResourceDiff
    XRDiffGroup --> OutputError
    CompDiffOutput --> CompositionDiff
    CompositionDiff --> XRImpact
    CompositionDiff --> RevisionImpact
    CompositionDiff --> ResourceDiff
    XRImpact --> ResourceDiff
    ResourceDiff --> DryRunInfo
    DefaultDiffRenderer ..> DryRunWarnings
    DefaultCompDiffRenderer ..> DryRunWarnings
    DryRunWarnings ..> DryRunInfo
    DryRunWarnings ..> OutputWarning
    Result ..> XRReport : FromXRReport
    Result ..> CompDiffOutput : FromCompReport
```
*Figure 5: The diff renderers and the report model they and simulate's result present*

#### 6.8.1 Interfaces

```go
// DiffRenderer handles rendering diffs to output.
type DiffRenderer interface {
    // RenderDiffs formats and outputs diffs, grouped by input XR, to DiffOptions.Stdout. errs is the
    // union of resource processing errors; no renderer writes them to stderr, because the processor
    // returns them to the command, which prints them once. warnings is for structured output only:
    // each warning already went to stderr when it was raised. The one warning derived here instead,
    // the summary of unverified additions, goes to stderr.
    RenderDiffs(groups []dt.XRDiffGroup, errs []dt.OutputError, warnings []dt.OutputWarning) error
}

// CompDiffRenderer renders composition diff results.
type CompDiffRenderer interface {
    RenderCompDiff(output *dt.CompDiffOutput) error
}
```

The output writer is held by the renderer (`DiffOptions.Stdout`, set at construction), not passed in per call.
`RenderDiffs` takes a slice of `dt.XRDiffGroup` rather than a flat diff map so output can be grouped by the input XR
that produced each change (§6.8.3). Each group pairs one input XR/claim's identity with its diff tree (on success) or
its pre-converted `*dt.OutputError` (on failure); the processor builds them in `PerformDiff`, one per input, in input
order. `DefaultDiffRenderer` renders per-XR sections when more than one XR is present; a single XR, and the
composition renderer's identity-less reuse (`identitylessGroups`), render as a flat block.

**Summary of unverified additions.** The renderers derive one kind of warning themselves rather than receiving it: the
advisory that added resources could not be verified against the apiserver (§6.3.3). `DryRunWarnings`
(`result/dry_run_warnings.go`, with `XRDryRunWarnings` and `CompDryRunWarnings` over a composite run's groups and a
composition run's output) groups the diffs' `DryRunInfo` by GVK, namespace, skip reason and `Detail`, and emits one
`OutputWarning` per group with `gvk`, `namespace`, the detail (under `cause`, or `reason` for `forbidden`) and `count`,
the number of distinct resources behind it, in `Context`. Grouping on the detail keeps every distinct cause visible:
the diff output shows no `DryRunInfo`, so the summary is a human's only view of it. `DryRunInfo.StorageVersion` is part
of the group key too. It never splits a group in practice, because one GVK has one CRD, but it guarantees that every
resource a warning counts shares the warning's note. A group with a storage version gets a note appended to its
message ("they are stored at a version other than the one requested, whose defaults and conversion the cluster may
apply but their diffs do not") and a `versions` context key (`"requested v1alpha1, stored v1"`). `disabled` is
summarised only for such a group: the user chose `--dry-run-on=existing`, so its unverified additions are not news,
but the version mismatch is. Its message has no cause key. The summaries are sorted, because diffs arrive in map
order. For a composition run there is one run-wide summary across every composition. `DefaultCompDiffRenderer` reuses
`DefaultDiffRenderer` per composition with identity-less groups, so `DefaultDiffRenderer` summarises identity-bearing
groups only and leaves the run-wide summary to `DefaultCompDiffRenderer`. The non-diff formats derive the same
summary: `FromXRReport` and `FromCompReport` append it to the result's `warnings`, and `Runner.renderPlan` writes it to
stderr after the result (§6.8.2).

A failed XR's diffs are withheld, so no dry-run summary is shown for it: the summary says how far to trust the diffs
that are shown, and the XR's error is reported in `errors` and the command's error; re-running after fixing it gives
the full summary. Carrying a failed XR's unverified additions through to the renderer was considered and rejected: it
would have forced a "partial diffs alongside an error" contract onto `DiffProcessor.DiffSingleResource`, and the
resulting count would be meaningless, since it depends on how far the XR got before failing.

Implementations: `DefaultDiffRenderer` and `DefaultCompDiffRenderer` (built with `NewDiffRenderer` and
`NewDefaultCompDiffRenderer`). Output is colored only when a person reads it, on a terminal and without `--no-color`;
`--compact` shows only changed lines with context, and `--minimize-composition` collapses each changed Composition to
one line.

#### 6.8.2 Output format selection and error contract

The command selects the format; the processors never see it. `--output`/`-o` is one of `plan` (the default), `diff`,
`json` and `yaml` (`internal/simulate/flags.go`). `Runner.renderReport` (`internal/simulate/run.go`) handles both
commands:

- `diff` builds `renderer.DiffOptions` from the flags (`Runner.diffOptions`, starting from `DefaultDiffOptions`), sets
  `DiffOptions.Replaced` from the provider plans when there are any, so a resource the provider would replace says so,
  and renders the report with the engine's renderer. `renderer.OutputFormatDiff` is the only format constant the
  renderer package defines.
- `plan`, `json` and `yaml` map the report onto a `simulate.Result` (`FromXRReport` / `FromCompReport` in
  `internal/simulate/report.go`), merging in the provider plans, and write it with `simulate.NewRenderer`. Its schema
  belongs to simulate, not to the engine; `design/one-pager-cli-simulate.md` covers it.

There is no output schema version: crossplane-diff's `--output-version` and its v1/v2 wire types did not move with the
engine, because simulate's result replaced them.

Errors go to **both** stderr (the processor returns them and the command prints them once, each naming its resource)
and, under `json`/`yaml`, the result's `errors`, so CI/CD pipelines can parse them programmatically. A run whose every
XR fails still emits a valid document carrying its errors. A render failure is joined to the run's error
(`withRenderError`) rather than replacing it.

`--ignore-paths` and the built-in server-side / non-diff-relevant field cleanup (`managedFields`, `resourceVersion`,
`uid`, `generation`, `creationTimestamp`, `selfLink`, `ownerReferences`, `spec.resourceRefs`,
`spec.crossplane.resourceRefs`, `status`, and the annotation
`metadata.annotations[kubectl.kubernetes.io/last-applied-configuration]`) apply uniformly across output formats.

That last annotation is **display-only** suppression (`displayOnlyIgnoredPaths` in `internal/diff/compare`), handled by
the comparison rather than prepended to `IgnorePaths`, so that `IgnorePaths` means exactly "masks the user asked for".
Showing it is useless, since it is a multi-KB serialization of the object itself, but suppressing it from *display* must
not suppress it from a change *verdict*: Crossplane hashes annotations into a composition's identity, so a difference
here produces a new CompositionRevision (see §6.2 step 3a). `compare.Options.ForVerdict` exists for exactly this: it
keeps the display-only fields in the comparison, and the composition processor's change verdict sets it alongside
clearing `IgnorePaths`. The general rule: **a field hidden to keep output readable may never decide whether a change
exists.** Cleanup happens during diff generation (`compare.GenerateDiff`), not in the renderers, and each object is
cleaned at most once: the results are stored on the `ResourceDiff` as `ResourceViews{Raw, Clean}`. `Raw` is the
original object (load-bearing for removal detection and existing-XR reconstruction); `Clean` is the post-cleanup
object. `Clean` is populated only for non-equal diffs, the ones that will actually be rendered. Equal diffs render
nothing, so they retain only `Raw` and leave `Clean` nil (and the raw-deep-equal fast path returns before running
cleanup at all). Simulate's result is built from the `Clean` views too (`FromXRReport` maps them to a plan's before and
after, redacting Secret values), so the machine-readable payload matches what the human diff shows. This matches the
semantic-filter convention used by ArgoCD (`ignoreDifferences`) and Terraform (`ignore_changes`): ignore is applied
once, before output, and is visible in classification, summary counts, and rendered bodies alike. The annotation's
path is exported as `compare.PathLastAppliedConfiguration`, because a second caller has to name the same path and the
two must not drift: the composition processor's revision-name prediction asks whether it is the *only* thing a
composition differs by (§6.2 step 3a).

A composite's own `compositionRevisionRef` needs no suppression, although this engine writes it. The ref the
composition provider resolves (the predicted one for a composition run, §6.2 step 3a) is written only to the render
input (§6.1.1), never to the composite's dry-run payload, which is the composite as authored (§6.4a). So the
composite's diff never shows the engine-written ref; it shows a change to the ref only if the user's own input changes
it. What a re-point does is reported once per composition as `RevisionImpact` (§6.8.3), and anything *derived* from
the ref, such as a composed resource whose template propagates the revision name, shows its diff and flips its
composite to `changed`.

#### 6.8.3 The report model

The model of what a run found lives in `internal/diff/result/` (imported as `dt`), which imports nothing else in
`internal/diff`, so the processors, the renderers, `testutils` and `internal/simulate` all depend on it and on nothing
of each other's:

- the reports the processors return, `XRReport` and `CompDiffOutput`, with the `HasChanges` verdicts that drive the
  exit code, and their parts: `XRDiffGroup`, `ResourceDiff`, `CompositionDiff`, `RevisionImpact`, `XRImpact`,
  `XRStatus`, `FilterReason`, `AffectedResourcesSummary`, and the live health a group or impact carries
  (`CompositeHealth`, `ResourceHealth`);
- the error envelope and the validation-failure types: `OutputError`, `ResourceValidationFailure`,
  `FieldValidationError`;
- `DryRunInfo` and `DryRunSkipReason`, which hang off `ResourceDiff`;
- the advisory channel and envelope, `Advisories` and `OutputWarning` (§6.8.4);
- the derivation of the unverified-additions summary (`DryRunWarnings`, §6.8.1), exported so simulate's result can
  carry the same summary the renderers print.

The JSON tags some of these types carry are not an output contract: simulate maps every field it emits onto its own
types (`simulate.Result`, `CompositeResult`, `CompositionResult`, `Error`, `Warning`, and `plan.Verification` for a
`DryRunInfo`). The fields below are what the engine guarantees to its callers.

- `XRDiffGroup` is the processor→renderer handoff type (input-XR identity, its `Diffs map[string]*ResourceDiff`, a
  pre-converted `*OutputError` and its `Health`). It lives in the leaf `result` package rather than beside the
  `DiffRenderer` interface so `testutils` (which mocks `DiffRenderer`) can reference it without importing `renderer`.
  The pre-converted error (vs. a raw `error`) keeps the conversion, `NewOutputError`, which lives in `diffprocessor`,
  out of the renderer, avoiding a renderer→diffprocessor dependency.
  The identity a group carries is the **effective** name, the one the render pipeline actually uses, not the raw
  input's `metadata.name`. For an XR supplied with only `metadata.generateName` those differ: `SanitizeXR` synthesizes a
  name, but on a deep copy, so the input stays nameless, and two such XRs would be indistinguishable. `PerformDiff`
  therefore resolves the name through `renderName`, the helper `SanitizeXR` itself uses to synthesize it, and renders
  it the way `compare.GenerateDiff` names it (`<generateName>(generated)`), marking it with `NameGenerated`. That is the
  same string the XR carries in its own diff, so the grouped and flat views agree, and no unpredictable synthetic hash
  reaches output.
- **Grouping and the merge.** `XRReport.Groups` holds one complete entry per input. Where two inputs' renders reach one
  resource through one controller, it appears under each entry. Views that list each distinct change once (the human
  diff of several XRs counts them; simulate's `plans` lists each resource once) merge the groups' diff maps, keeping
  one copy of a change identical to one already listed for that resource.
  **The input set is judged first.** A composite run's inputs are one change set, and `PerformDiff` settles overlaps
  that come from the inputs themselves before comparing renders. Identity is group, kind, namespace and name,
  independent of API version; an input with only a `generateName` has none and is not judged. All three stages live in
  `diffprocessor/overlap.go`, behind the `InputValidator` `PerformDiff` drives (§6.7a). `checkInputs` runs before
  rendering: an input semantically identical to an earlier one is dropped with a warning (a fat-fingered command line,
  or CI enumerating one file twice, has one clear intent), and the same object twice with different content is an input
  error on both, since applying both leaves whichever is applied last, and input order (often a glob's) is not intent.
  `rejectManagedInputs` runs after rendering and rejects an input another input manages, since applying both gives it a
  second writer: an XR in another input's rendered key set (which, unlike its diffs, includes unchanged resources),
  i.e. a nested XR supplied with its parent; and an XR bound to a claim input, read from either side of the binding
  (the claim's `spec.resourceRef`, or the XR's `spec.claimRef` or `crossplane.io/claim-name`/`claim-namespace` labels)
  in the raw input or the cluster copy its own diff carries. Crossplane's claim syncer applies the backing XR with
  `ForceOwnership`, and a parent's composition applies its children the same way. That verdict replaces the managed
  input's own render failure, which is moot and often a symptom of the same mistake. Rejected inputs fail
  individually; unaffected inputs still get their diffs.
  The remaining merge is lossless in every successful run, which is what `renderOverlapErrors` guarantees. A diff key
  is `apiVersion/kind/namespace/name` with no owning-XR component, so two input XRs that render the same resource
  produce the same key and the merge keeps only one. Whether that loses anything is decided by who would control the
  resource, read from the rendered (or, for a removal, current) object's controller reference and compared by group,
  kind and name, never UID, which a render synthesizes afresh for an XR that does not yet exist:
    - **Different controllers: contention.** Crossplane's server-side apply refuses to add a second controller
      reference, so the first XR to create the object keeps it and every other fails to reconcile it. No diff
      predicts that, however alike the renderings.
    - **One controller or none, identical renderings** (compared by diff type and `Clean` views, which
      `cleanupForDiff` has stripped of `ownerReferences` and `uid`). One change reached twice: merged, not reported.
    - **One controller or none, differing renderings: disagreement.** Defensive: the ordinary causes are rejected as
      input errors first.
    - **Two inputs sharing a `generateName`: indistinguishable**, checked first. Both render under one synthesized
      placeholder name, so their resources collide here though the API server would name them apart; merging
      identical renderings would report one XR's changes for two.
  Each reported collision adds a global `OutputError` whose message states that kind's cause, and fails the run
  (`ExitCodeToolError`). The check is format-independent, and the result is still emitted, carrying the error. A
  collision whose every entry is `DiffTypeEqual` is not reported: equal diffs are excluded from every rendered view, so
  the merge loses nothing observable.
  Entries are matched on the resource's version-independent identity (group, kind, namespace, name), not on the
  diff key itself: served versions are views of one stored object, so two XRs rendering it at two API versions
  produce two keys yet still contend (crossplane-diff #506). Renderings at different versions never compare identical,
  so such an overlap lands on contention or disagreement. The overlap within one XR (its composition rendering the same
  object twice, under two composition resource names or at two API versions) never reaches this check, because the
  per-XR diff map would collapse or split it; `CalculateNonRemovalDiffs` fails that XR instead (crossplane-diff #505),
  since Crossplane applies both renderings with one field manager in no fixed order and no single diff predicts the
  result. Because a composition run diffs each affected XR through the same calculator, it fails such an XR too. Nor
  does a resource whose API version a new revision changes: removal detection matches what an XR composed to its
  render by composition resource name (§6.3.1), so the old version is not reported as a removal beside the new one
  (crossplane-diff #552).
- `CompDiffOutput`: the composition report: `Compositions []CompositionDiff` (one entry per input composition), plus
  top-level `Errors []OutputError` for failures that could not be attributed to a single composition, and `Warnings`.
- `CompositionDiff`: per-composition entry: `Name`, optional `Error *OutputError` (built by `comp_processor` with
  `NewOutputError` and `ResourceID` `Composition/<name>`), optional `CompositionDiff *ResourceDiff` (the composition's
  own diff against its in-cluster version), `AffectedResources AffectedResourcesSummary`, `ImpactAnalysis []XRImpact`
  (every affected composite: the filtered ones first, as `filtered` entries), `Scoped` (the composites were the ones
  `--name` named rather than discovered; the human renderer lists the `filtered` entries only when it is set, and in
  default discovery reports them only through the `AffectedResources` counters, so presentation is the renderer's
  decision while the processor hides no data), `ImpactAnalysisSkipped` (the composites were deliberately not evaluated
  because the change was smaller than `--analyze-on` asked to analyse, which distinguishes "not evaluated" from "none
  found"), `MaskedChangesOnly` (the composition differs only in fields excluded from the rendered diff, so an absent
  composition diff must not be read as "unchanged"), and `RevisionImpact`. `ImpactAnalysisSkipped` does **not** imply
  an empty `ImpactAnalysis`: the filtered composites are established locally and are recorded either way (§6.2 step
  3a), so they are present here as `filtered` entries while `ImpactAnalysisSkipped` is true.
- `RevisionImpact`: what applying a composition does to CompositionRevisions and the composites tracking them,
  independent of whether anything renders differently: `ChangeScope` (one of `"none"` / `"metadata"` / `"spec"`),
  `CreatesRevision`, `RepointedComposites` (the composites that would adopt the resulting revision: those not excluded
  by update policy, revision selector, or deletion, *and* not pinned to a specific revision by a `Manual`
  `compositionUpdatePolicy`; `--include-pinned` asks for such a composite to be **evaluated**, which does not make it
  adopt anything, since Crossplane keeps honouring its `compositionRevisionRef`), and `PredictedRevisionName` (what
  that revision would be called, `<composition>-<hash[:7]>`, derived from Crossplane's exported `Composition.Hash()`;
  empty when the name is not predictable, see §6.2 step 3a). It is set whenever the composition was compared,
  **including** when `ImpactAnalysisSkipped` is true: that is the point of it, and it is what keeps `--analyze-on` a
  cost knob rather than a correctness mode (§6.2 step 3a). It is left zero for a composition carrying an `Error`, where
  the comparison never completed, and `RevisionImpact.Determined()` (a non-empty scope) tells the two apart: simulate's
  result omits an undetermined impact rather than assert `createsRevision: false` about an apply the engine never
  evaluated (crossplane-diff #479). It is deliberately a typed per-composition field rather than a warning: revision
  churn is a fact a CI consumer may want to gate on, and warnings are neither attributed to a composition nor intended
  for gating (§6.8.4), so a flat warning could not say which of several compositions creates a revision. Note
  `RepointedComposites` counts composites that *re-point*, which is not the same as composites whose rendered output
  changes; re-pointing alone usually renders identically.
  `PredictedRevisionName` is what makes a downstream change interpretable when it does not: a composed resource whose
  template reads the revision name shows a diff with no other visible cause (the composite's own ref is never shown
  changing, because it is written only to the render input, §6.8.2), and this names the cause. It is populated even
  when `CreatesRevision` is false, where it names the existing revision the composites already track: the same name by
  construction, since an unchanged composition hashes to the same value. The human renderer deliberately does *not*
  print the name (`revisionImpactMessage` reports the churn without it): the suffix is a hash of the composition's
  content, so printing it would make otherwise-stable output churn on every composition edit, and it buys a human
  nothing because the diff body already shows the value wherever it actually propagates. Simulate's result carries it
  as `predictedRevision`.
- `CompositionDiff.HasChanges`: what drives the changes exit code for a composition run: a non-equal composition
  diff, or at least one `XRImpact` with status `changed`. `RevisionImpact` is deliberately **excluded**. A composition
  whose only difference is in masked fields creates a CompositionRevision but has nothing to show and nothing rendering
  differently, and a GitOps loop re-applying the same manifests would otherwise fail its diff gate on every run. A
  consumer that does want to gate on revision churn reads `revisionImpact.createsRevision` instead.
- `AffectedResourcesSummary`: counts across the impact analysis: `Total`, `WithChanges`, `Unchanged`, `WithErrors`,
  and three filter counters: `FilteredByPolicy` (XRs dropped because of a `Manual` `compositionUpdatePolicy`),
  `FilteredBySelector` (XRs dropped because their `compositionRevisionSelector` does not match the diffed
  composition's labels), and `FilteredByDeletion` (XRs dropped because they are being deleted). Split by reason so the
  breakdown survives even in default-discovery mode, where the human renderer does not list the individual `filtered`
  impacts.
- `XRImpact`: per-XR entry inside `ImpactAnalysis`: embeds `corev1.ObjectReference` (apiVersion/kind/name/namespace),
  and carries `ComposedBy` (the parent of a nested XR), a `Status`, a `FilterReason` (meaningful only when
  `Status == "filtered"`), an optional human-readable `FilterDetail` (the failed selector for
  `revision_selector_mismatch`, the `deletionTimestamp` for `deleting`, and for `manual_policy` the revision the
  composite stays pinned to, `compositionRevisionRef: <name>`, when it names one; the human line for `manual_policy`
  omits it), `Pinned` (an evaluated composite that would not adopt the resulting revision because its Manual policy
  pins it; the complement of what `RevisionImpact.RepointedComposites` counts among the evaluated composites),
  `RenderedRevision` (the revision a pinned composite was rendered against), an optional `Error *OutputError`, an
  optional `Diffs map[string]*ResourceDiff` of downstream changes, and its live `Health`. `comp_processor` builds
  `Error` once with `NewOutputError` (so `ValidationFailures` survive) and lists the same value in the top-level
  `Errors`. As with `XRDiffGroup`, the pre-converted error keeps `NewOutputError` out of the renderer.
- `XRStatus`: enumeration: `"changed"`, `"unchanged"`, `"error"`, `"filtered"`. The filtered *outcome* is divorced
  from its *cause*, which is carried separately in `FilterReason` so the reason set can grow without expanding the
  status enum.
- `FilterReason`: enumeration explaining an `XRStatusFiltered`: `"manual_policy"` (Manual update policy;
  `--include-pinned` re-includes), `"revision_selector_mismatch"` (`compositionRevisionSelector` does not match the
  diffed composition's labels), and `"deleting"` (the XR has a `metadata.deletionTimestamp`). `--include-pinned`
  re-includes only `manual_policy`; the other two XRs genuinely would not select the resulting revision. Simulate maps
  them onto its own `CompositeReason` values (`manualPolicy`, `revisionSelectorMismatch`, `deleting`, and `unknown` for
  a reason it does not recognize).
- `DryRunInfo`: optional on a `ResourceDiff`, recording that this resource's desired state did **not** go through the
  apiserver, and why: `Performed`, `SkipReason` (one of `"disabled"` / `"forbidden"` / `"webhookUnavailable"` /
  `"namespaceNotFound"`, §6.3.3) and `Detail` (the cluster's own explanation: the `SelfSubjectAccessReview`'s reason,
  or the apiserver's error message). `StorageVersion` is set only when the resource's CRD stores it at a version other
  than the requested one, whose defaults and conversion the local prediction does not model (§6.5a). Simulate copies it
  onto the resource's plan as `dryRun` (`plan.Verification`).

  It is a pointer **set only in the degraded case**: absence means the desired state did reach the apiserver. One
  deliberate exception, documented on the type: removal diffs never carry it, because `CalculateRemovedResourceDiffs`
  builds them straight from cluster state and there is no desired state to preview, so absence reads as "nothing was
  skipped" rather than as a positive fidelity guarantee for a resource that was never a candidate. `Performed` is
  therefore always `false` whenever the struct is present, which is redundancy on purpose: it keeps the value
  self-describing, and leaves room to set it unconditionally later.

  The warning summarised from it (§6.8.1) is the human channel and does not replace this one: an `OutputWarning` has
  no resource anchor, so it cannot tell a pipeline *which* additions were degraded.
- `OutputWarning`: non-fatal advisory envelope, carried on both reports as `Warnings`. Carries a `Message` plus an
  optional `Context map[string]string` holding the key/value pairs from the emitting call site, so machine consumers
  read individual values instead of parsing prose, and an unserialized `GroupBy` naming the context keys that identify
  a family of related advisories (§6.8.4). It has no `ResourceID` counterpart to `OutputError`'s: warnings originate
  below the point where the user-supplied input that led there is known, so anchoring information lives in `Context`
  under whatever key the call site used. `FormatWarning` renders the stderr line, sorting context keys so output is
  byte-stable across runs.

  Warnings are emitted twice, stderr for humans and the result's `warnings` for machines, whereas an error is returned
  to the command, which prints it once, and also goes in the result. Two further differences: they never affect the
  exit code (a consumer gating on failure reads `errors`), and the stderr half is written when the warning is *raised*
  rather than at render time. Emitting at render time would lose any warning raised during a run that fails before
  rendering, and would report warnings out of chronological order with the work that produced them.
  `DiffRenderer.RenderDiffs` therefore ignores the warnings it is passed. The exception is the summary of unverified
  additions, which can only be built once the diffs exist and is derived at render time (§6.8.1).
- `OutputError`: the error envelope both reports use. Carries:
    - `ResourceID`: which user-supplied input the diff was processing (one entry per batched run)
    - `Message`: human-readable error string
    - `ValidationFailures`: optional `[]ResourceValidationFailure`, populated when the error originated from schema
      validation *or* from an apiserver dry-run rejection. Lets machine consumers inspect typed failures without
      parsing `Message`. `SchemaValidationError` carries the two in separate fields, `Result` for a
      `pkgvalidate.ValidationResult` from upstream's validator and `Failures` for rows the engine built itself,
      because synthesising a `ValidationResult` for an admission rejection would mean inventing a `FieldErrorType`
      value upstream does not define. `NewOutputError` prefers explicit `Failures` over `Result`; in practice only one
      is ever set.
- `ResourceValidationFailure`: per-resource view inside `ValidationFailures`. Mirrors upstream
  `pkg/validate.ResourceValidationResult` (apiVersion / kind / name / namespace / status), but is owned by the engine
  so its schema can evolve independently of upstream's. `Status` surfaces `"invalid"` and `"missingSchema"`; valid
  entries are filtered out so consumers iterating `ValidationFailures` see only failure rows.
- `FieldValidationError`: single field-level error inside `ResourceValidationFailure.Errors`. Carries `Type`
  (`"schema"` / `"cel"` / `"unknownField"` / `"defaulting"` / `"admission"`), `Field` (JSONPath, when locatable),
  `Message`, and `Value` (typed: string, number, bool, or struct). The first four are upstream's values, produced by
  local validation; `"admission"` (`diffprocessor.FieldErrorTypeAdmission`) is the engine's and means the apiserver
  refused the resource during the dry run. It shares the field deliberately: to a consumer asking "why won't the
  cluster accept this?" it is the same kind of answer, and the row's shape is indistinguishable from one
  `validationFailuresFromResult` would have produced, including its `Status`, which reuses upstream's
  `ValidationStatusInvalid` rather than a literal. An `"admission"` row has no `Field` or `Value`: the apiserver
  reports one rejection, not a field list. It is likewise the only `Type` whose human-readable rendering carries no
  `[<type>]` suffix, since that suffix is produced by the local validator's per-resource block formatter, which an
  admission rejection never passes through.

`ResourceID` and `ValidationFailures` are intentionally complementary: `ResourceID` anchors the failure to a specific
batched input, while `ValidationFailures` enumerates every resource (the input itself plus any composed resources)
that failed validation under that input. They overlap on Kind+Name when the input itself is among the failing
resources, deliberately, so consumers iterating `ValidationFailures` never miss an XR-level rejection.
`ValidationFailures` is `nil` for non-validation paths (scope check, tool errors, IO errors).

#### 6.8.4 Advisories

An advisory is something the user should know that does not fail the diff: an ownership takeover, a resource being
deleted, a credential secret that could not be fetched, Docker resources left behind. Advisories have a typed channel
of their own, `dt.Advisories` (in `result`), with one method:

```go
type Advisories interface {
	Raise(w OutputWarning)
}
```

A component that can discover an advisory takes a `dt.Advisories` alongside its `logging.Logger`: the resource manager
and composite resolver, the input validator, the render engine (which raises its `render.Session`'s Docker cleanup
problems, through `render.WithWarn`), and the processors themselves. The logger is for tracing only, `Info` and `Debug`
alike, and never reaches the user except under `--verbose`. In crossplane-diff advisories were once `logger.Info` calls
that a logger decorator turned into warnings, which made every `Info` user-visible output and let a library handed
the logger raise warnings nobody chose; the typed channel removes that coupling.

`AdvisoryCollector` (in `diffprocessor`) is the implementation. `Raise` writes the advisory's `WARNING` line to stderr
immediately and collects the `OutputWarning` for structured output. It is safe for concurrent use. The label shown to
a human is `WARNING`, not `INFO`, deliberately: an operator reading `INFO: applying this diff will assume ownership`
would under-weight it.

`Runner.Run` (`internal/simulate/run.go`) constructs the collector once per run, with `NewAdvisoryCollector`, and
`Runner.processorOptions` hands that one instance to both processors with `WithAdvisories`. Every consumer must share
the one collector, or structured output would report a different set of advisories from the one stderr printed.

**Identity and deduplication.** The collector keeps one entry per distinct `(message, context)` pair; a byte-identical
repeat is dropped from *both* channels. This is a property of the collector rather than of any one call site, because
the duplication it prevents is structural: several warning sites sit inside loops the caller chose, and
`resolveFunctionCredentials` in particular runs once per XR while the condition it reports (an unfetchable credential
secret) is a property of the *composition*. Without dedup, one such secret on a composition affecting thirty XRs
yields thirty identical stderr lines and thirty identical `warnings` entries. A repeat identical in message and
context carries no information the user has not already been given, so collapsing it loses nothing; warnings that are
legitimately per-occurrence keep firing because their context differs: `resource_manager.go`'s ownership-theft
advisory names the composed resource, so each resource is its own entry. The rule this imposes on a new advisory site
is one it should follow anyway: **put what distinguishes one occurrence from another in the context**, since context
is what a machine consumer reads. `warningKey` renders the message and each sorted context pair with `%q` so a value
containing the separators cannot forge another warning's identity (`{"a": "b=c"}` and `{"a=b": "c"}` are distinct).

**Families.** An advisory raised once per resource can still flood stderr. One that sets `GroupBy` belongs to a family
identified by its message and those context pairs: the collector streams the family's first member to stderr and only
collects the rest, and `Summarize`, which `Runner.Run` defers, writes one line per family saying how many similar
advisories were withheld. Structured output keeps every member.

**Order.** `AdvisoryCollector.Advisories` returns the collected advisories sorted by `warningKey` (message, then sorted
context), not in the order they were raised. Raising order depends on scheduling once XRs are diffed concurrently
(crossplane-diff #579), and output must not; sorting by the identity key also keeps two runs that raise the same
advisories byte-identical. The stderr line is still written when an advisory is raised. Simulate's result appends the
unverified-addition summaries after the sorted list.

**Draining late advisories.** An advisory only reaches structured output if it is raised before the processor reads
the collected slice into its report. Teardown is the awkward case: the processor's `Cleanup` can raise the
leftover-container advisory (from the render engine's session, §6.7.2). Both processors therefore release resources
(`CleanupDetached`) immediately *before* reading the collected advisories into the report they return, which the
command then renders. They do this on a context that keeps the run context's values but drops its cancellation
(`context.WithoutCancel`), bounded by `CleanupTimeout`, so an expired `--timeout` cannot make teardown fail fast and
report a container leak that is not real.

The same detachment is what makes teardown survive Ctrl+C (crossplane-diff #515). `main` (`cmd/crossplane/main.go`)
binds a context that `signal.NotifyContext` cancels on the first SIGINT or SIGTERM, and the processors' per-XR timeout
contexts descend from it. So a signal makes the run context fail with `context.Canceled`, while an expired `--timeout`
fails with `context.DeadlineExceeded`; that is how the two are told apart (`diffprocessor.Interrupted`, evaluated
before the run's own cancel, which also yields `Canceled`). The cancelled run still renders: both processors append an
`errors` entry saying the run was interrupted (`withInterruption`), and `Runner.simulate` reports `ErrInterrupted` in
place of the cancelled calls it caused; `main` exits 130 for an interrupted run, which outranks every other exit code.
A second signal makes `main` exit 130 immediately, which may leave function containers behind for the next run to
reclaim (§6.7.2). `Runner.simulate`'s deferred `CleanupDetached` remains, and remains necessary: it covers the paths
that return before any rendering happens (initialization failure, cancellation). `Cleanup` is idempotent, so running
in both places is safe: the second call finds nothing to remove and raises nothing.

### 6.9 Kubernetes and Crossplane Clients

The client layer (`internal/diff/client/`) wraps the Kubernetes API for the engine. `client.New`
(`internal/diff/client/client.go`) builds the whole set from one `rest.Config`: `core.NewClients` creates the shared
dynamic, discovery, typed and resource-tree clients and the discovery-backed REST mapper, and the `kubernetes` and
`crossplane` packages wrap them. `simulate.Runner.Run` calls it once per run and initializes the Crossplane clients
(`Clients.Initialize`) before the processor starts.

```mermaid
classDiagram
    class Clients {
        <<client.Clients>>
        +Core *core.Clients
        +K8sClients kubernetes.Clients
        +XpClients crossplane.Clients
        +Initialize(ctx, logger) error
    }
    class CoreClients {
        <<core.Clients>>
        +Dynamic dynamic.Interface
        +Discovery DiscoveryInterface
        +Mapper RESTMapper
        +Tree *xrm.Client
        +Kube kubeclient.Interface
    }
    class K8sClients {
        <<kubernetes.Clients>>
        +Access AccessChecker
        +Apply ApplyClient
        +Resource ResourceClient
        +Schema SchemaClient
        +Type TypeConverter
    }
    class XpClients {
        <<crossplane.Clients>>
        +Composition CompositionClient
        +Credential CredentialClient
        +Definition DefinitionClient
        +Function FunctionClient
        +ResourceTree ResourceTreeClient
    }
    class ApplyClient {
        <<interface>>
        +DryRunApply(ctx, obj, fieldOwner) (*Unstructured, error)
        +DryRunCreate(ctx, obj) (*Unstructured, error)
        +DryRunPatch(ctx, obj, patch) (*Unstructured, error)
    }
    class AccessChecker {
        <<interface>>
        +Can(ctx, gvk, namespace, verb) (bool, string, error)
    }
    class ResourceClient {
        <<interface>>
        +GetResource(ctx, gvk, namespace, name) (*Unstructured, error)
        +ListResources(ctx, gvk, namespace) ([]*Unstructured, error)
        +GetResourcesByLabel(ctx, gvk, namespace, sel) ([]*Unstructured, error)
        +GetGVKsForGroupKind(ctx, group, kind) ([]GVK, error)
        +IsNamespacedResource(ctx, gvk) (bool, error)
    }
    class SchemaClient {
        <<interface>>
        +GetCRD(ctx, gvk) (*CustomResourceDefinition, error)
        +GetCRDByName(ctx, name) (*CustomResourceDefinition, error)
        +IsCRDRequired(ctx, gvk) bool
        +GetAllCRDs() []*CustomResourceDefinition
    }
    class TypeConverter {
        <<interface>>
        +GVKToGVR(ctx, gvk) (GVR, error)
        +GetResourceNameForGVK(ctx, gvk) (string, error)
    }
    class CompositionClient {
        <<interface>>
        +Initialize(ctx) error
        +FindMatchingComposition(ctx, res) (ResolvedComposition, error)
        +ListCompositions(ctx) ([]*Composition, error)
        +GetComposition(ctx, name) (*Composition, error)
        +FindComposites(ctx, comp, opts) ([]*Unstructured, error)
    }
    class CompositionRevisionClient {
        <<interface>>
        +GetCompositionRevision(ctx, name) (*CompositionRevision, error)
        +GetLatestRevisionForComposition(ctx, name, selector) (*CompositionRevision, error)
        +GetCompositionFromRevision(rev) *Composition
    }
    class DefinitionClient {
        <<interface>>
        +Initialize(ctx) error
        +GetXRDForClaim(ctx, gvk) (*Unstructured, error)
        +GetXRDForXR(ctx, gvk) (*Unstructured, error)
        +IsClaimResource(ctx, res) bool
    }
    class FunctionClient {
        <<interface>>
        +GetFunctionsFromPipeline(ctx, comp) ([]Function, error)
    }
    class CredentialClient {
        <<interface>>
        +FetchCompositionCredentials(ctx, comp) (CredentialFetchResult, error)
    }
    class ResourceTreeClient {
        <<interface>>
        +Initialize(ctx) error
        +GetResourceTree(ctx, root) (*Resource, error)
    }

    Clients --> CoreClients
    Clients --> K8sClients
    Clients --> XpClients
    K8sClients --> ApplyClient
    K8sClients --> AccessChecker
    K8sClients --> ResourceClient
    K8sClients --> SchemaClient
    K8sClients --> TypeConverter
    XpClients --> CompositionClient
    XpClients --> DefinitionClient
    XpClients --> FunctionClient
    XpClients --> CredentialClient
    XpClients --> ResourceTreeClient
    CompositionClient --> CompositionRevisionClient : owns
    CompositionClient --> DefinitionClient
    CompositionClient ..> ResourceClient
    DefinitionClient ..> ResourceClient
    DefinitionClient ..> TypeConverter
    FunctionClient ..> ResourceClient
    CredentialClient ..> ResourceClient
    ApplyClient ..> TypeConverter
    AccessChecker ..> TypeConverter
    ResourceClient ..> TypeConverter
    SchemaClient ..> TypeConverter
    ApplyClient ..> CoreClients
    AccessChecker ..> CoreClients
    ResourceTreeClient ..> CoreClients
```
*Figure 6: Kubernetes and Crossplane client architecture showing the interfaces and how they are wired*

#### 6.9.1 Kubernetes Clients

The `kubernetes` package (`internal/diff/client/kubernetes/`):

- `ApplyClient`: the dry-run round-trips. `DryRunApply` is a server-side apply under a given field owner, for a
  resource that already exists. `DryRunCreate` is `Create` with `dryRun=All`, for an addition. `DryRunPatch` is a JSON
  merge patch of an existing object, for an input applied client-side, the way `kubectl apply` patches a custom
  resource (§6.3.2). `DryRunCreate` and `DryRunPatch` take no field owner and use `FieldOwnerDefault`
  (`crossplane-simulate`): a brand-new object has no `managedFields`, so `GetComposedFieldOwner` has nothing to read,
  and a merge patch removes what it nulls whoever sends it. Errors are wrapped with crossplane-runtime's
  `errors.Wrapf`, which implements `Unwrap`. That is load-bearing, because callers discriminate outcomes with
  `apierrors.IsInvalid` / `IsForbidden` / `IsAlreadyExists` / `IsInternalError` / `IsServiceUnavailable` / `IsTimeout`,
  all of which reach the apiserver's `APIStatus` through `errors.As`.
- `AccessChecker`: answers `Can(ctx, gvk, namespace, verb) (allowed bool, reason string, err error)` by creating a
  `SelfSubjectAccessReview` through the typed client (`core.Clients.Kube`). `SelfSubjectAccessReview` rather than
  `SubjectAccessReview` because `create` on `selfsubjectaccessreviews` is granted to `system:authenticated` by default
  via the `system:basic-user` ClusterRole, so the check needs no permission of its own; it also reflects the *whole*
  authorizer chain (RBAC, webhook, node), not only RBAC. `resourceAttributes` are expressed in plural-resource terms,
  so the GVK is resolved through `TypeConverter` first (itself memoized). Answers are memoized on
  `{gvr, namespace, verb}`. The mutex is released across the API call, so two goroutines racing a cold key may both
  issue the review. That is benign, since they compute the same answer, and preferred to holding a lock across network
  I/O. `verb` is a `types.Verb`, a named string, so transposing it with the adjacent namespace argument is a compile
  error. It does not prevent an empty verb, which is left to tests: both call sites pass a constant. A
  `status.evaluationError` forces `allowed = false` with the cause folded into `reason`, because a wrongly *allowed*
  answer converts an RBAC denial into a reported cluster rejection, a false finding, whereas a wrongly denied one only
  costs fidelity on one resource. A denial with no reason gets one, since the reason is shown to the user.
- `ResourceClient`: gets and lists resources through the dynamic client, resolves the served GVKs of a group and kind,
  and reports a type's scope.
- `SchemaClient`: CRD lookups and scope detection. `GetCRD` and `GetCRDByName` GET a CRD the first time it is asked
  for and cache it; a CRD found not to exist is cached too, so it is fetched at most once per run, while any other
  failure is not cached. `GetAllCRDs` returns the CRDs fetched so far, which is what `SchemaValidate` validates
  against.
- `TypeConverter`: GVK to GVR resolution and resource-name lookup, discovery-backed and memoized.

#### 6.9.2 Crossplane Clients

The `crossplane` package (`internal/diff/client/crossplane/`):

- `CompositionClient`: finds and fetches Compositions, and finds the composites a composition reaches
  (`FindComposites`). `NewCompositionClient` constructs and owns a `CompositionRevisionClient` internally (it is not
  part of `crossplane.Clients`); callers don't wire a revision client directly. Its `Initialize` discovers the served
  Composition versions and lists no Compositions. It fetches them on demand: a `compositionRef` by name with a GET, a
  `compositionSelector` with a LIST of the compositions carrying its labels, and, for a composite that names neither,
  every composition with one LIST the first time one is needed. It caches what it finds and the names the cluster does
  not have, so a run needs no permission to list every Composition unless one of its composites is matched by type
  alone.
- `CompositionRevisionClient`: fetches CompositionRevisions and selects the effective revision for an XR. Under an
  Automatic `compositionUpdatePolicy`, `DefaultCompositionClient.resolveCompositionFromRevisions` selects the latest
  revision whose labels match the XR's `compositionRevisionSelector` via
  `GetLatestRevisionForComposition(ctx, name, selector)` (a nil selector means latest overall). If the selector
  matches no revision, the diff fails rather than silently rendering against a non-matching revision.
- `DefinitionClient`: fetches XRDs and resolves XR/claim relationships. It lists no XRDs when it initializes. An XRD
  is named `<plural>.<group>` of the XR type it defines, so it finds an XR type's XRD with one GET of that name, the
  plural coming from discovery. For a claim type it GETs the claim's CRD, which Crossplane names the same way, and then
  the XRD that is the CRD's controller. Only a claim CRD with no controller (applied by hand rather than generated by
  Crossplane) makes it list every XRD, once per run. It caches each type's XRD, and the types no XRD defines, and
  returns copies, so finding a type's XRD needs no permission to list XRDs.
- `FunctionClient`: fetches, by name and on demand, the Function package definitions a composition's pipeline names.
- `CredentialClient`: fetches the Secrets a composition's pipeline steps reference as function credentials
  (`FetchCompositionCredentials(ctx, comp) (types.CredentialFetchResult, error)`). The result separates the secrets
  actually read from the cluster (`Secrets`) from the referenced secrets that do not exist (`Absent`, deduplicated:
  one entry per secret, not per referencing step). A `NotFound` is recorded in `Absent` and the fetch continues, since
  an absent secret may be injected at runtime or supplied via `--function-credentials`; **every other failure is
  returned as an error**. A Forbidden, a transport failure or an undecodable payload means the credential may exist
  and be relevant but could not be read, so rendering without it would emit a diff that silently does not reflect
  what the cluster would do: an accuracy failure, not an advisory (§1.2). The client raises no advisory of its own:
  whether an absent secret is a problem depends on `ProcessorConfig.FunctionCredentials`, which only
  `DefaultDiffProcessor.resolveFunctionCredentials` can see. `CredentialFetchResult` lives in `internal/diff/types`
  rather than the client package for the same reason as `FindCompositesOptions`: so mocks in `internal/diff/testutils`
  can implement the interface without an import cycle.
- `ResourceTreeClient`: walks parent/child resource relationships in the cluster, through crossplane's resource-tree
  client (`core.Clients.Tree`).

## 7. Key Workflows

```mermaid
sequenceDiagram
    participant Cmd as xr / composition / project simulate
    participant Runner as simulate.Runner
    participant Clients as client.Clients
    participant Proc as DiffProcessor / CompDiffProcessor
    participant Engine as render engine and functions
    participant K8s as Kubernetes API
    participant Planner as XRPlanner (diff servers)
    participant Out as renderer or simulate.Result

    Cmd->>Cmd: LoadInputs(-f), or build the project
    Cmd->>Runner: Run(sigCtx, Inputs)
    Runner->>Runner: docker.Check, load credentials, restConfig, build
    Runner->>Clients: client.New(restCfg)
    Runner->>Runner: NewAdvisoryCollector, processor options
    opt plans not skipped
        Runner->>Planner: planOptions: start or route diff servers
    end
    Runner->>Clients: Initialize
    Clients->>K8s: discover served versions
    Runner->>Proc: Initialize
    Proc->>K8s: requirements provider setup
    alt composite resources or claims
        Runner->>Runner: checkComposites
        Runner->>Proc: PerformDiff(xrs, FindMatchingComposition)
    else Compositions
        Runner->>Proc: DiffComposition(comps, namespace, names)
        Proc->>K8s: find affected composites
    end
    loop each composite
        Proc->>K8s: resolve effective composite, composition, revision
        Proc->>K8s: fetch observed resource tree
        loop until requirements are stable
            Proc->>Engine: render
            Engine-->>Proc: desired state, requirements
            Proc->>K8s: fetch required resources and schemas
        end
        Proc->>Proc: validate, recurse into nested XRs
        Proc->>K8s: dry-run apply, create or patch each resource
        Proc->>K8s: walk tree for removals
        opt plans not skipped
            Proc->>Planner: AfterXRDiff(diffs)
            Planner-->>Proc: provider plans
        end
    end
    Proc->>Engine: CleanupDetached
    Proc-->>Runner: XRReport or CompDiffOutput, error
    Runner->>Out: renderReport (diff, or plan, json, yaml)
    Runner->>Proc: deferred CleanupDetached
    Runner-->>Cmd: error or silent exit code
```
*Figure 7: Call sequence from a simulate command through the diff engine*

### 7.1 Composite Resource Workflow

This is the path of `crossplane xr simulate`, and of every affected composite in a composition run (§7.2).

1. The command (`cmd/crossplane/xr/simulate.go`) loads the `-f` inputs with `simulate.LoadInputs` and calls
   `simulate.Runner.Run`, which builds the clients and processor (Figure 7) and rejects any input no XRD defines as a
   composite or claim (`checkComposites`).
2. `DiffProcessor.Initialize` prepares the requirements provider.
3. For each input XR or claim:
    - The `CompositeResolver` (§6.4a) computes the effective composite: the input over its cluster copy (UID,
      `compositionRef`, `compositionRevisionRef`, `compositionUpdatePolicy` where the input omits them) or, for a
      claim, its backing XR with the claim's spec synced in. This runs first, because everything after it that reads
      the composite's composition, revision or update policy must agree on them.
    - The effective composite is defaulted by the strict `Defaulter` (§6.5a). Inheriting comes before defaulting, so a
      default never overrides what the cluster holds.
    - The `DiffProcessor` resolves the matching composition, and the revision it comes from, from that defaulted
      effective composite (or, in a composition run, takes the proposed one supplied via the `CompositionProvider`,
      with the predicted revision for a composite that would re-point at it). A `Manual` composite therefore resolves to
      the revision it is pinned to, whether the pin is in the input or only in the cluster, and an XRD-defaulted
      `Manual` policy applies to a new XR.
    - When a revision was resolved, the render input's `compositionRevisionRef` is pointed at it, creating the ref if
      there is none, as Crossplane's composite reconciler does before composing (§6.1.1). An `Automatic` composite whose
      ref lags a newer revision is therefore rendered from that revision and sees its name (crossplane-diff #536).
    - The processor keeps three views of the XR. The **authored** XR is the input as written, plus a synthesized name
      for a `generateName`-only XR and, for a nested XR, its cluster identity; it is never modified, and it is what is
      validated and dry-run applied (for a claim, the claim itself). The **render** XR is the defaulted effective
      composite (for a claim, its backing XR, never the claim); it is what render consumes. The **predicted** view is a
      lenient-defaulted copy of an addition, used only where no apiserver result exists (§6.3.3). The UID matters
      because render keeps an input UID and checks observed resources' controller references against it. Nothing
      render adds to the XR is carried into the payload: render adds only `resourceRefs` and `status`, both of which
      `cleanupForDiff` strips.
    - For a claim, the backing XR is the one its `spec.resourceRef` names. A brand-new or unbound claim gets a synthetic
      backing XR from upstream's `ConvertClaimToXR`, which uses the XRD's authoritative `spec.names.kind`, pins the XR
      name to the claim's name (cleaner diff output than the upstream default suffix), and carries a synthesized
      `spec.claimRef` plus the claim's annotations and `crossplane.io/claim-name` / `crossplane.io/claim-namespace`
      labels. A `resourceRef` naming an XR that does not exist is synthesized the same way under the ref's name, with a
      warning; any other error fetching the backing XR fails the diff. `syncClaimSpec` builds the backing XR's spec the
      way the claim syncer does (§6.4a), and defaulting with the XR's CRD then restores the XR's defaults. Rendering from
      the backing XR produces composed resources with correct `crossplane.io/composite` labels. Only the XR that render
      consumes is defaulted with the XR's CRD. The claim is defaulted with its own CRD: by the apiserver on a dry run,
      or by the lenient `Defaulter` when an addition is predicted locally. That CRD carries the XRD's user schema
      defaults plus the claim-only machinery defaults of crossplane-runtime's `xcrd.CompositeResourceClaimSpecProps`, so
      it differs from the XR's (`CompositeResourceSpecProps`): only the XR's CRD defaults `compositionUpdatePolicy`,
      and only the claim's defaults `compositeDeletePolicy`. Defaulting a claim with its XR's CRD would therefore put
      fields in its payload that applying the claim never adds. Conversely `syncClaimSpec` strips
      `compositeDeletePolicy` from the backing XR only; the claim's payload keeps it.
    - If the composed XR already exists in the cluster (for a claim, its backing XR),
      `ResourceManager.FetchObservedResources` walks its resource tree to assemble the observed set that render is
      given. A failure here is fatal: downstream an empty observed set is indistinguishable from "this XR genuinely has
      no composed resources yet", so continuing would report every existing composed resource as a creation.
    - It calls `RenderToStableState` (see §9.5.6.2), which iteratively renders the composition pipeline, resolves any
      `RequiredResources` selectors via the `RequirementsProvider`, and re-renders until the requirement set stabilises
      (or the eventual-state criterion is met under `--eventual-state`).
    - For any nested XRs in the rendered output, the processor finds each one's cluster copy among the parent's
      observed resources (falling back to a `ResourceManager` lookup), gives the nested XR that copy's name and
      Crossplane labels (`preserveNestedXRIdentity`, which is all its payload needs), and recurses with the copy as the
      nested XR's known cluster state, so the `CompositeResolver` inherits from it without fetching it again (subject to
      `--max-nested-depth`). The current nesting depth is threaded through `diffSingleResourceInternal` into
      `ProcessNestedXRs`, which is what makes the bound effective: `--max-nested-depth N` permits N levels of nesting
      below the XR the user named, and a composed XR at level N+1 is a hard error rather than a silently truncated
      subtree. The bound is checked only for composed resources that are themselves XRs, so a tree exactly N levels
      deep is accepted. Without it a composition cycle (XR-A composes XR-B composes XR-A) has no stopping condition.
    - The processor strips namespaces from cluster-scoped composed resources
      (`removeNamespacesFromClusterScopedResources`, a workaround for an upstream gap; see §9.5.6.3).
    - The `SchemaValidator` validates the authored XR and the rendered composed resources, without modifying them, and
      enforces scope constraints (`ValidateScopeConstraints`).
    - `DiffCalculator.CalculateNonRemovalDiffs` computes per-resource diffs for the entire (possibly nested) tree, each
      against the apiserver's view of the desired state: a dry-run apply for a resource that already exists, a dry-run
      create for an addition (§6.3.2). A resource the dry run could not reach falls back to rendered output plus
      locally predicted CRD defaults (§6.5a) and is marked; one the cluster refuses fails the XR.
    - Once the whole tree has been processed, `DiffCalculator.CalculateRemovedResourceDiffs` identifies the resources
      Crossplane would garbage collect: each composed resource in the cluster that the composite it hangs from in the
      resource tree controls, and whose composition resource name that composite's render no longer desires (§6.3.1).
      Nested XRs' renders are merged into their parent's before this runs, so each nested XR's resources are matched
      against its own render. A resource rendered at a new API version is therefore updated in place, not removed.
      Removals are built straight from cluster state and never carry a `DryRunInfo`: there is no desired state to
      preview.
    - When provider plans are on (no `--skip-plan`), the `AfterXRDiff` hook simulate installs
      (`XRPlanner.AfterXRDiff`, `internal/simulate/xrplan.go`) sends the XR's managed resources to the providers' diff
      servers, under the same per-XR timeout. Its plans are simulate's, not the engine's; the one-pager covers them.
4. `PerformDiff` releases its resources (`CleanupDetached`), then returns the `XRReport`: every input's group, the union
   errors and the collected advisories. `Runner.renderXRReport` renders it in the `-o` format (§6.8.2), merged with the
   provider plans, and `Runner.simulate` turns the outcome into the error or exit code.
5. `Cleanup` tears down any function containers and networks created during rendering. Without it, Docker resources
   outlive the run. If the process dies before `Cleanup` runs, the next run reclaims what it left behind before
   starting any containers of its own (§6.7.2).

### 7.2 Composition Workflow

This is the path of `crossplane composition simulate` (Composition files, with the cluster's functions) and
`crossplane project simulate` (a project's Compositions, with its functions built locally, §6.7.1).

1. The command loads the proposed composition(s) with `simulate.LoadInputs`, or `project simulate` builds the project,
   and calls `simulate.Runner.Run`.
2. `CompDiffProcessor.Initialize` initializes the delegated XR processor (`xrProc`).
3. For each input composition:
    - List XRs in the cluster that resolve to this composition (`compositionRef` or `compositionSelector`). Optional
      filters: `--namespace` and `--name [namespace/]name`, a bare name pairing with `--namespace`. When `--name` is
      supplied, a preflight pass (`preflightResourceRefs`) ensures every named ref is relevant to at least one input
      composition; otherwise the call fails before any rendering happens.
    - Drop XRs that would not adopt the change: any XR with a `metadata.deletionTimestamp` (always: Crossplane is
      tearing it down, so it will never adopt the resulting revision); `compositionUpdatePolicy: Manual` (unless
      `--include-pinned`); or an Automatic XR whose `compositionRevisionSelector` does not match the diffed
      composition's labels (always, since it would not select the resulting revision). Dropped XRs carry a
      `FilterReason` (`deleting` / `manual_policy` / `revision_selector_mismatch`).
    - Calculate the composition's own diff against the cluster's current version, and classify how much of it differs as
      a `ChangeScope` (`none` / `metadata` / `spec`), evaluated with every display mask lifted. Report the resulting
      `RevisionImpact` (scope, whether a revision is created, how many composites would adopt it, and what that
      revision would be called, `PredictedRevisionName`, derived from Crossplane's exported `Composition.Hash()` as
      `<composition>-<hash[:7]>`), which happens regardless of what follows.
    - If that scope is smaller than `--analyze-on` asked to analyse, stop here for this composition and mark
      `ImpactAnalysisSkipped`. By default (`any-change`) that means only an identical composition: any revision it
      produced would carry the same spec, so nothing would render differently. `--analyze-on=spec-change` also stops for
      a metadata-only difference, which does create a revision, so the human-readable message says so rather than
      claiming nothing could change. `--analyze-on=always` never stops here. Stopping suppresses only the renders below:
      the composites discovered and the `FilterReason` breakdown from the drop step above cost nothing to establish, so
      they are reported before stopping (`AffectedResources` always, plus the individual `filtered` entries when
      `--name` scoped the run).
    - For each remaining XR, run the composite workflow above, using a `CompositionProvider` that returns the proposed
      composition for the affected XR's GVK and the cluster's composition for any nested XRs of a different kind. With
      the proposed composition it returns the predicted revision name for every composite that would actually re-point
      (not one pinned by a `Manual` `compositionUpdatePolicy`, which adopts nothing), so that a composition template
      reading `.observed.composite.resource.spec.crossplane.compositionRevisionRef.name` renders the value it would
      really get rather than the stale one. The processor writes it to the render input's ref (for a claim, the backing
      XR's), so it reaches render but never the dry-run payload. No name is returned, with a warning, when it is not
      predictable (§6.2 step 3a). Anything derived from the name is shown.
4. Aggregate per-XR results into a `CompDiffOutput` (composition diff, `XRImpact` list and
   `AffectedResourcesSummary`), release resources, add the collected advisories, and return it.
   `Runner.renderCompReport` renders it in the `-o` format; a render failure is joined to the processor's error
   (`withRenderError`), so neither is lost.

### 7.3 Resource Rendering Workflow

1. The `DiffProcessor` calls the render function with the XR, composition, function set, and any requirements gathered
   so far.
2. The render function executes the composition pipeline:
    - It sets up the initial state with the XR
    - It executes each function in the pipeline
    - It returns the desired state with the XR, composed resources, and `RequiredResources` / `RequiredSchemas`
      selectors describing what additional inputs the functions need on the next pass
3. The `DiffProcessor` resolves any new requirements via the `RequirementsProvider` and reruns the render function if
   the requirement set grew. Under `--eventual-state` it additionally synthesizes Ready conditions on the observed state
   of every rendered composed resource between iterations to model multi-stage compositions (§9.5.6.2).
4. The rendered resources are validated and used for diff calculation.

## 8. Implementation Details

### 8.1 Basic Usage

The engine has no command of its own. Three simulate commands reach it, and the
[simulate one-pager](one-pager-cli-simulate.md) covers what they do for the user and the provider plans they add:

```
crossplane xr simulate          -f FILE...   # composite resources and claims, against the cluster's Compositions
crossplane composition simulate -f FILE...   # proposed Compositions, against the composites that use them
crossplane project simulate     [-f crossplane-project.yaml]   # a project's Compositions, functions built locally
```

Like `kubectl diff`, each:
1. Reads its inputs from files, directories or stdin (`-f -`)
2. Processes every input: `xr simulate` diffs each XR or claim against the cluster; `composition simulate` and
   `project simulate` run impact analysis for each Composition independently and aggregate the results into one report
3. Shows the changes applying the inputs would make

`-o` selects the output. `plan` (the default) and the structured `json` and `yaml` formats are simulate's
(§6.8.2); `-o diff` is the engine's own human-readable diff (§8.2), which this section's examples use.

`xr simulate` examples:
```
# Show the changes applying an XR would make
crossplane xr simulate -o diff -f xr.yaml

# Read from stdin
cat xr.yaml | crossplane xr simulate -o diff -f -

# Several files
crossplane xr simulate -o diff -f xr1.yaml -f xr2.yaml

# Compact diffs with minimal context
crossplane xr simulate -o diff --compact -f xr.yaml

# Limit nested-XR recursion
crossplane xr simulate -o diff --max-nested-depth 3 -f xr.yaml

# Show steady state for compositions that need several reconciliation cycles
crossplane xr simulate -o diff --eventual-state -f xr.yaml

# Only dry-run resources already in the cluster, so no 'create' permission is needed. Added
# resources then show rendered output rather than what the apiserver would store, and the
# report says so. Default is 'all'. On every simulate command.
crossplane xr simulate -o diff --dry-run-on=existing -f xr.yaml

# Raise render function containers' gRPC max receive size (MB) for very large XRs
crossplane xr simulate -o diff --max-recv-message-size 16 -f xr.yaml

# Pin the crossplane render version (minimum v2.3.4) for reproducible diffs
crossplane xr simulate -o diff --crossplane-version v2.3.4 -f xr.yaml

# Render from a mirrored or air-gapped image reference instead of :stable
# (its tag is floor-checked too; a digest-pinned or floating-tag reference warns instead)
crossplane xr simulate -o diff --crossplane-image my-registry.example.com/crossplane/crossplane:v2.4.0 -f xr.yaml
```

The render backend is selected by three mutually exclusive flags from `pkg/render`'s `render.EngineFlags`
(`pkg/render/engine.go`), which `simulate.Flags` embeds: `--crossplane-version` (pulls `…/crossplane:<version>`),
`--crossplane-image` (a full image reference) and `--crossplane-binary` (a local binary). When none is set, the docker
engine pulls `…/crossplane:stable`.

Both version-bearing flags are validated against `diffprocessor.MinCrossplaneRenderVersion` (v2.3.4) in
`simulate.Flags.Validate`, which kong calls while parsing, so a bad value fails before any build or cluster work:
`--crossplane-version` through `ValidateMinRenderVersion`, and `--crossplane-image` through `ValidateMinRenderImage`,
which floor-checks the reference's tag whenever it parses as a semantic version. A reference whose version is not
comparable (pinned by digest, tagged with a floating name, or carrying no tag) is accepted rather than refused, because
that is the shape the mirrored and air-gapped registries the flag exists for take. Such references instead raise
`UncomparableRenderImageWarning` on the advisory channel (§6.8.4), from `NewEngineRenderFn`, so a programmatic
`WithCrossplaneImage` caller gets the same advisory as a CLI user.

`NewEngineRenderFn` resolves the reference the engine will pull with `pkg/render`'s `render.CrossplaneImageFromFlags` and
keeps it, so `staleRenderBackendHint` can name the offending image: a backend predating the `crossplane internal render`
subcommand fails with a bare `unexpected argument internal` kong usage error, so that error is *augmented* (never
replaced) with a re-pull hint naming the resolved reference. This case matters disproportionately because upstream
pulls the render image only when it is absent, so a locally cached `:stable` never refreshes.

`composition simulate` examples (`project simulate` takes the same selection flags):
```
# Show the impact of a composition change on every XR using it
crossplane composition simulate -o diff -f updated-composition.yaml

# Impact analysis for several compositions in one run
crossplane composition simulate -o diff -f comp1.yaml -f comp2.yaml

# Restrict impact analysis to one namespace
crossplane composition simulate -o diff -f updated-composition.yaml -n production

# Restrict to specific composites by [namespace/]name; a bare name pairs with -n
crossplane composition simulate -o diff -f updated-composition.yaml --name production/my-xr --name other-xr

# Also include XRs whose update policy is Manual
crossplane composition simulate -o diff -f updated-composition.yaml --include-pinned

# Collapse each changed composition's own diff to a single change-marker line, keeping the affected
# XRs and their downstream diffs (human-readable output only; json and yaml keep full detail)
crossplane composition simulate -o diff -f updated-composition.yaml --minimize-composition

# Evaluate affected composites even for a composition identical to the cluster's (skipped by
# default, since it would render nothing differently)
crossplane composition simulate -o diff -f unchanged-composition.yaml --analyze-on=always

# Only evaluate composites when the composition's spec changes, skipping the render-per-composite
# cost for a metadata-only edit (which still creates a CompositionRevision, reported either way
# in the revision impact)
crossplane composition simulate -o diff -f updated-composition.yaml --analyze-on=spec-change
```

The engine flags are declared once on `simulate.Flags` (`internal/simulate/flags.go`), which every simulate command
embeds; the selection flags (`-n`, `--name`, `--include-pinned`, `--minimize-composition`, `--analyze-on`) are on
`simulate.CompositionFlags`, which only `composition simulate` and `project simulate` embed. `--dry-run-on` is
`default:"all" enum:"existing,all"`, so an invalid value fails at parse time.

`xr simulate` has no `--namespace` flag: namespaced XRs carry their own namespace in YAML, and that namespace flows
through render, validation, dry-run apply and requirement resolution. A claim or namespaced XR with no namespace gets the
kubeconfig context's namespace, as `kubectl apply` would (`checkComposites`). The `--namespace` flag of `composition
simulate` scopes which existing XRs are considered, not which namespace XRs render in.

### 8.2 Output Format

The output will follow familiar diff format conventions. There will be a standard mode and a compact mode:

```
+++ Resource/new-resource-(generated)
+ apiVersion: nop.crossplane.io/v1alpha1
+ kind: NopResource
+ metadata:
+   annotations:
+     cool-field: I'm new!
+     crossplane.io/composition-resource-name: nop-resource
+     setting: value1
+   generateName: new-resource-
+   labels:
+     crossplane.io/composite: new-resource
+ spec:
+   forProvider:
+     conditionAfter:
+     - conditionStatus: "True"
+       conditionType: Ready
+       time: 0s

---
--- XNopResource/removed-resource-downstream
- apiVersion: diff.example.org/v1alpha1
- kind: XNopResource
- metadata:
-   name: removed-resource-downstream
- spec:
-   coolField: goodbye!
-   parameters:
-     config:
-       setting1: value1
-       setting2: value2

---

~~~ Resource/to-be-modified
  apiVersion: diff.example.org/v1alpha1
  kind: XNopResource
  metadata:
    name: to-be-modified
- spec:
-   oldValue: something
+ spec:
+   newValue: something-else
---

Summary: 1 added, 1 modified, 1 removed
```

The diff output will be colorized by default (can be disabled with `--no-color`), and supports a compact mode with the
`--compact` flag that shows minimal context around changes.

```
###### modifications, compact with 2 lines of context:

~~~ Resource/to-be-modified
  metadata:
    name: to-be-modified
- spec:
-   oldValue: something
+ spec:
+   newValue: something-else
---

```

## 9. Design Considerations

### 9.1 Dependency Injection and Inversion of Control

The design uses dependency injection extensively, which makes the code testable and modular. The engine's components
are interfaces, built by constructors and assembled through functional options:

```go
// internal/simulate/run.go, Runner.Run
clients, err := client.New(restCfg, logger)
...
opts := append(c.processorOptions(advisories, logger, creds, fns, digests, pkgs.ICs, materializer),
    dp.WithChangedFunctions(changed...), dp.WithXRTimeout(c.Timeout), dp.WithProgress(progress))
...
xrProc := dp.NewDiffProcessor(clients.K8sClients, clients.XpClients, opts...)
proc := dp.NewCompDiffProcessor(xrProc, clients.XpClients.Composition, opts...)
```

The processors depend on the client interfaces (§6.9), never on the concrete types, and every behaviour a caller may
want to vary arrives as a `ProcessorOption` (`internal/diff/diffprocessor/processor_config.go`): the render function,
the dry-run scope, the applier, the advisory channel, the per-XR timeout, and the `AfterXRDiff` hook simulate's
provider plans hang from. This lets tests inject fakes through the same seams (`internal/diff/testutils`), keeps the
layers' boundaries clear, and keeps `Runner.Run` free of construction detail it does not own.

The kong commands themselves stay thin: each `simulateCmd.Run` loads its inputs and calls `simulate.NewRunner(...).Run`
with them. The `simulate.Hooks` the integration harness sets replace only what a command takes from its environment
(the kubeconfig, terminal detection and the provider plan router), so the tests run the real command.

### 9.2 Caching

Several components use caching to improve performance, particularly for frequently accessed resources. This represents
a trade-off between performance and accuracy, as the cache may not always reflect the latest state of the cluster. It is
the only time in the design where we knowingly sacrifice some accuracy because we worry about API throttling in the case
of large changes.

### 9.3 Error Handling

Errors are propagated up the call stack and wrapped with context to make debugging easier. We short-circuit the diff
if a specific XR fails to diff, but we continue processing other XRs. This allows the user to see all the diffs that
were successful, even if one or more has failed; however any failure is enough to mark the command as failed.

### 9.4 Logging

A structured logger is injected throughout the components, allowing for detailed logs with context. The CLI's global
`--verbose` flag binds a development zap logger (`cmd/crossplane/main.go`); without it the logger is a no-op. What the
user sees by default is therefore the returned errors and the advisories the `AdvisoryCollector` writes to stderr
(§6.8.4), not log lines.

### 9.5 Integration with Existing Crossplane CLI Components

The engine leverages several components from the Crossplane CLI, which promotes code reuse and keeps behaviour
consistent across commands. It was ported into this repository by copying rather than importing: crossplane-diff
imports this module, so importing back would be a cycle. It lives under `internal/` on purpose, since `pkg/` would
commit to a public API.

#### 9.5.1 Resource Loading

The simulate commands load their `-f` inputs with the shared loader in `pkg/load` (imported as `ld`), which other CLI
commands, such as `crossplane resource validate`, also use:

```go
// internal/simulate/inputs.go
func LoadInputs(paths []string, validate func(*un.Unstructured) error) ([]*un.Unstructured, error) {
	// Pipeline step inputs are part of their Composition, not resources of
	// their own.
	loader, err := ld.NewExactCompositeLoader(paths, ld.WithoutPipelineInputs())
	...
}
```

The loader provides:
- Consistent handling of YAML files, directories, and stdin
- Splitting of multi-document YAML files
- Standardized error handling for resource loading

By default the loader also returns each Composition pipeline step's input as a manifest of its own
(`streamToUnstructured` in `pkg/load/loader.go`), so `validate` can check the inputs against their schemas. Simulate
opts out with `WithoutPipelineInputs`, since an input is part of its Composition and not a resource to diff.

#### 9.5.2 Schema Validation

The command integrates with Crossplane CLI's structured validation API at `pkg/validate.SchemaValidate`:

```go
// SchemaValidate is the structured-result API: it returns a
// *ValidationResult that callers inspect directly.
result, err := pkgvalidate.SchemaValidate(ctx, resources, v.schemaClient.GetAllCRDs())
if err != nil {
    // No resourceID at this layer — the validator validates a batch of resources
    // and doesn't know which input the failure traces back to. Callers
    // (DiffProcessor / CompDiffProcessor) wrap with the resourceID at their layer.
    return NewSchemaValidationError("", "schema validation setup failed", err)
}
if rerr := pkgvalidate.ResultError(result, true); rerr != nil {
    return NewSchemaValidationError("", formatValidationErrors(result), rerr).WithResult(result)
}
```

This validation:
- Ensures resources conform to their CRD schemas (and CEL rules) via `pkg/validate.SchemaValidate`
- Returns typed `FieldValidationError` records (no stdout-parsing) that flow into `SchemaValidationError.Result` and,
  for structured output, into `OutputError.ValidationFailures`
- Treats missing schemas as a failure via `pkgvalidate.ResultError(result, true)`, preserving the historical
  error-on-missing-schemas semantic
- Shares validation rules with other Crossplane tools that consume the same `pkg/validate` package
- Reduces code duplication and maintenance burden

Validation does not default the caller's resources. `SchemaValidate` defaults its own copy before validating, and a
defaulting failure is reported as a `FieldErrorTypeDefaulting` entry in the structured result rather than failing the
call. Local defaulting is the `Defaulter`'s alone (§6.5a), via `clixr.ApplyCRDDefaults`: strictly for the XR render
consumes, and leniently for an addition with no apiserver result.

**What local defaulting does and does not cover**, since it defines the boundary the §6.3.2 dry-run create closes.
Every dry-run payload is sent undefaulted, so wherever the apiserver is asked, all defaulting is the apiserver's. Where
it is not asked, the lenient `Defaulter` supplies CRD `default:` values, and per its contract passes through any
resource for which `IsCRDRequired` is false or whose CRD cannot be found: **built-in Kubernetes types**. Their
defaults, and mutating-admission output for any type, are only observable by sending the object to the apiserver —
which is what §6.3.2 does.

#### 9.5.3 Resource Rendering

The engine's render path is wrapped behind a `RenderFn` (`type RenderFn func(ctx, log, in RenderInputs)
(render.CompositionOutputs, error)`) injected into `ProcessorConfig`. The default implementation, `EngineRenderFn`,
delegates to this repository's render machinery (`pkg/render`); tests can swap in fakes through the same seam.

```go
// Perform render — RenderInputs is the engine's own input struct (defined in
// internal/diff/diffprocessor/render_engine.go), distinct from pkg/render's inputs
// because the engine needs to carry extra context the upstream API doesn't model
// directly (XRD for scope-aware composite-schema selection; observed/required resources
// for the iterative requirements loop; function credentials from the credential client).
output, renderErr := p.config.RenderFunc(ctx, p.config.Logger, RenderInputs{
    CompositeResource:   xr,
    Composition:         comp,
    Functions:           fns,
    FunctionCredentials: functionCredentials,
    ObservedResources:   observed,
    RequiredResources:   slices.Collect(maps.Values(requiredResources)),
    XRD:                 xrdForRender,
})
```

This rendering layer:
- Ensures consistent composition processing through upstream Crossplane render code
- Handles the same function execution pipeline as Crossplane itself
- Processes requirements consistently via the iterative `RenderToStableState` loop (§9.5.6.2)
- Maintains compatibility with the Crossplane rendering mechanism
- Carries the XRD so the upstream binary can pick the right composite schema (Legacy v1 / Modern v2) for the input XR's
  GVK, making dry-run apply succeed and the rendered desired state comparable against cluster state
- Owns the run's Docker resources: it hands the engine the run's ID as its session ID, so every container and network
  the engine creates is labelled with the run, and reclaims dead runs' leftovers before it starts anything (§6.7.2)
- Is safe for concurrent renders (#579). Its mutex guards only function startup (`startFunctions`: the engine's `Setup`,
  starting the new functions' runtimes, and the bookkeeping of what is running at which address) and `Cleanup`; it is
  never held across `engine.Render`, so renders run in parallel. A function that concurrent renders both need is
  started once: the second caller waits on the mutex, then finds it running. Startup has to be serialized anyway,
  because `pkg/render`'s docker engine `Setup` is not safe for concurrent use (its first call records the network it
  creates). The rest of the processor is safe for concurrent `DiffSingleResource` calls too: every lazily filled
  cache is mutex-guarded (composition, revision, XRD, CRD, access-review, GVR, requirements and function caches).
  `AdvisoryCollector.Advisories` sorts what it returns (§6.8.4), so concurrent work raising advisories in a different
  order does not change the output

#### 9.5.4 Resource Tree Evaluation

The engine reuses the resource tree evaluation of `crossplane resource trace`: its `ResourceTreeClient`
(`internal/diff/client/crossplane/resource_tree_client.go`) wraps the same `pkg/resource/xrm` client that
`cmd/crossplane/tree` uses.

```go
// Try to get the resource tree (diff_calculator.go)
resourceTree, err := c.treeClient.GetResourceTree(ctx, xr)
```

This shared functionality:
- Traverses resource relationships consistently
- Identifies composed resources with the same logic as other commands
- Uses the same parent-child relationship model
- Enables accurate identification of resources to be removed

The tree is not handed to render as-is. A tree walk descends into nested XRs, so it also reaches their children
(the top XR's grandchildren), which are controlled by the nested XR rather than the one being rendered. The render
binary from v2.3.4 onwards rejects any observed resource whose controller reference names a different XR ("has a
controller ref but is not controlled by the XR"). So `FetchObservedResources` keeps only resources the rendered XR
controls (`extractComposedResourcesFromTree`). This couples the observed set to the minimum render version
(`MinCrossplaneRenderVersion`): an unscoped set would fail the render of any existing XR whose nested XRs already have composed
resources in the cluster. Removal detection
is unaffected, because it does its own unfiltered tree walk and never consumes the observed set.

The upstream tree client never fails as a whole: `GetResourceTree` always returns the tree, and a child whose fetch
failed is recorded as a node carrying an `Error` and an object holding only the GVK, name and namespace it was
referenced by. Lacking the composition-resource-name annotation, such a node would otherwise be filtered out exactly
like a resource that is legitimately not composed, and the diff would report a resource that exists as an addition
(#495). `extractComposedResourcesFromTree` therefore checks each node's error before filtering:

- `NotFound` on a descendant (matched with `apierrors.IsNotFound`, so through wrapping) means the resource really is
  absent, typically deleted out of band. It is skipped and a warning naming it is raised through the advisory channel.
  The warning's context omits the XR, so a nested XR's grandchild, walked once for the top XR and again for the nested
  XR, collapses into one warning.
- Any other node error (Forbidden, timeout, transport) fails `FetchObservedResources` with an error naming the
  resource and wrapping the cause. Callers already treat that as fatal for the XR; for a composition run, and for
  `xr simulate` with several inputs, the other XRs are still diffed.
- An error on the root fails it whatever the type, `NotFound` included. The root is the XR handed to the tree client,
  not something it fetched, so an error there means the tree is unusable, and skipping it would leave the empty
  observed set this whole check exists to rule out.

The removal walk does not repeat the check. It runs only for an XR whose observed set was fetched first from the same
live tree, so a non-`NotFound` node error has already failed the diff, and a `NotFound` node is correctly not a
removal: the resource is already gone.

#### 9.5.5 Benefits of Component Reuse

Leveraging these existing components provides several advantages:

1. **Consistency**: Ensures the engine behaves consistently with other Crossplane CLI commands
2. **Maintainability**: Reduces duplication and centralizes fixes in shared components
3. **Reliability**: Utilizes battle-tested code paths that are already in use
4. **Development Efficiency**: Accelerates development by building on existing foundations
5. **Feature Parity**: Ensures that improvements to shared components benefit multiple commands

This approach of building on existing components aligns with software engineering best practices of code reuse and
modular design, while ensuring the engine integrates seamlessly into the broader Crossplane CLI.

#### 9.5.6 Modifications to Existing Components and Integration Challenges

While leveraging existing components provides numerous benefits, it also required some modifications to ensure they meet
the needs of the engine. Some of these have since been upstreamed.

##### 9.5.6.1 Render Output Contract

Earlier versions of crossplane-diff carried a custom `render.Outputs` struct with an added
`Requirements map[string]fnv1.Requirements` field. Since then, the CLI's render output has gained native support for
requirements discovery. The engine consumes `github.com/crossplane/cli/v2/pkg/render` (`pkg/render/render.go`)
directly:

```go
// CompositionOutputs contains all outputs from the render process.
type CompositionOutputs struct {
    // The rendered XR
    CompositeResource *ucomposite.Unstructured
    // The rendered MRs derived from the XR
    ComposedResources []composed.Unstructured
    // Function results (not render results)
    Results []kunstructured.Unstructured
    // The Crossplane context object
    Context *kunstructured.Unstructured
    // Resource selectors that functions asked the orchestrator to resolve before the next render iteration
    RequiredResources []*fnv1.ResourceSelector
    // Schema selectors that functions asked the orchestrator to resolve before the next render iteration
    RequiredSchemas   []*fnv1.SchemaSelector
}
```

Note that the field is now `RequiredResources` (a slice of selectors), not the per-function map of `Requirements` the
engine previously carried. `RequiredSchemas` is also a new addition the engine consumes when functions need CRD
schemas at render time.

##### 9.5.6.2 Iterative Render to Stable State

The engine drives an iterative render loop to discover and fulfil function requirements (and, optionally, to model
multi-stage compositions reaching steady state). The current implementation is a method on `DefaultDiffProcessor`:

```go
// RenderToStableState iteratively renders the composition pipeline until either:
//   - the requirements set stabilises (synthesizeReady=false, the default), or
//   - every rendered composed resource is observed Ready and no new requirements appear
//     (synthesizeReady=true, used by --eventual-state).
//
// Between iterations it resolves any new RequiredResources via the RequirementsProvider and,
// when synthesizeReady is true, synthesises Ready=True conditions on observed composed resources
// so that downstream pipeline stages gated on readiness can advance.
func (p *DefaultDiffProcessor) RenderToStableState(
    ctx context.Context,
    xr *cmp.Unstructured,
    comp *apiextensionsv1.Composition,
    fns []pkgv1.Function,
    resourceID string,
    observedResources []cpd.Unstructured,
    synthesizeReady bool,
) (render.CompositionOutputs, error)
```

The loop is bounded by `MaxRenderIterations` (configurable via `--max-iterations`). The default-mode termination
criterion is "no new requirements were discovered on this iteration". The eventual-state criterion is that nothing
would change once every composed resource is Ready: no new requirements were discovered, and every resource the
iteration rendered is already observed with `Ready=True`. Both modes share the same body, with the `synthesizeReady`
flag selecting between them.

Under eventual state, an iteration that does not meet the criterion builds the next render's observed state with every
rendered composed resource Ready (`synthesizeReadyObserved`):

- A rendered resource that is **not observed yet** enters as rendered, with `Ready=True` added.
- A rendered resource that **is observed but not Ready** keeps its observed copy, with only its Ready condition
  replaced. The rest of its status is real cluster state a composition may read (`status.atProvider`, say), which the
  rendered copy lacks. This is the case of an existing XR whose first stage is still provisioning: Crossplane creates
  the next stage once it becomes Ready, so stopping here, as the loop did until #564, under-reports the diff.
- A rendered resource that is **already Ready** is left exactly as observed, so synthesis is idempotent and an XR
  whose composed resources are all Ready is stable after one render. Observed resources the render did not produce
  are left untouched. The observed set holds only resources the XR controls (see `extractComposedResourcesFromTree`),
  so nothing else is ever made Ready.

Synthesized Ready reaches only the next render's observed state. The caller's observed resources (which nested-XR
identity lookup reuses) are never modified, and the diff is computed from the final render's output against the
cluster, so a synthesized condition is never part of a dry-run payload or a cluster-state comparison.

The loop terminates for any composition with finitely many composed resources. Requirements only accumulate, and an
eventual-state iteration that discovers none but is not yet stable makes at least one more rendered resource Ready;
synthesis never takes Ready away. A composition that keeps producing new resources hits `MaxRenderIterations` and
fails with the "did not stabilize" error.

##### 9.5.6.3 Composed-Resource Namespace Handling

Crossplane's render pipeline (`composite.RenderComposedResourceMetadata`, in crossplane's
`internal/render/composite`, which `crossplane internal render` shares with production) propagates the XR's namespace
onto every composed resource without checking the resource's scope. For namespaced XRs that compose a mix of namespaced and cluster-scoped
resources, this would put a namespace on cluster-scoped resources that don't accept one. The engine compensates with
`removeNamespacesFromClusterScopedResources`: after rendering, it inspects each composed resource's CRD scope and
strips the namespace from those flagged `Cluster`. Once upstream gains scope-aware propagation, this workaround can be
removed.

## 10. Future Enhancements

Several potential enhancements could be made to the engine. (Items crossplane-diff listed here that have since
shipped, such as additional output formats, persona-targeted machine-readable output and composition runs' namespace and
name filtering, have been removed. So has diffing provider changes, which simulate's provider plans now cover; see the
[simulate one-pager](one-pager-cli-simulate.md).)

1. **File Output**: Add a flag to write diffs to a named file rather than stdout. (The structured output formats already
   make this straightforward via shell redirection.)
2. **Diff Against Composition Revisions**: Part of this exists. A `Manual` `xr simulate` input whose
   `compositionRevisionRef` names another existing revision renders against that revision, which previews moving the
   composite from one revision to another (§6.4a; `V2ManualRevisionUpgradeDiff` in `cmd/crossplane/xr`). A composition
   run reports what applying the Composition does to its revisions as `RevisionImpact` (§6.8.3), and honours each
   composite's `compositionRevisionSelector` (§6.9.2). What is left is a way to diff against a named
   CompositionRevision rather than a Composition file: `composition simulate` takes only Compositions, so previewing
   every composite of a Composition moving to a given revision still means writing each composite's input.
3. **Diff Against Unreleased Schemas**: Diffing against Compositions not yet applied to the cluster has shipped.
   `composition simulate` diffs Composition files against the composites that use them, and `project simulate` does the
   same with a project's built Compositions and embedded functions (§5.1). Rendering composite files against a
   Composition the cluster does not have yet is open in crossplane/cli#601 (`--resource-file`). XRDs still come from
   the cluster, so diffing against a changed or new XRD, such as one a project defines, is left.
4. **Selective Diff**: Allow diffing only specific resources or resource types within an XR's composed tree.
5. **Integration with Policy Tools**: Evaluate the produced diffs against compliance rules (OPA, Kyverno, etc.).
6. **Web UI Visualization**: For complex differences.
7. **Save/Export Diffs**: For review or documentation purposes (could compose with item 1).
8. **Shared Client Layer**: The engine's client abstractions (`internal/diff/client`, §6.9) duplicate some of what
   other CLI commands do to load resources and build Kubernetes clients. `resource simulate` already builds its
   clients from them; commands outside simulate, such as `xpkg install` and `cluster top`, still build their own.
   Moving them where those commands can use them would reduce that duplication.
9. **Command-line Requirements**: Support providing requirements directly on the command line instead of querying the
   cluster, reducing permission requirements for the End-User Developer persona.
10. **Local Rendering Mode**: Support a mode where rendering is performed without accessing the cluster for all
    dependency resolution, using only locally available information and command-line inputs. This has considerable
    overlap with the existing functionality of `crossplane composition render`.
11. **Targeted Permission Sets**: The engine already reads only what its input needs, so a run works with `get`
    rather than `list` on most of Crossplane's types (§4.14). What is left is publishing the permission set each
    command needs, for example as a ClusterRole, so restricted environments can grant least privilege without reading
    the tests.
12. **Function Container Reuse Across Invocations**: The render engine reuses each function's container across XRs
    in a single run, and the run removes it on exit (§6.7.2). A daemon-mode could reuse them across runs.
13. **Higher-Fidelity Local Defaulting**: Where an addition gets no apiserver result, the lenient `Defaulter` (§6.5a)
    applies CRD `default:` values for the requested version only. When a multi-version CRD stores another version,
    the cluster may also apply that version's defaults and convert through it, which can make the prediction wrong
    rather than merely incomplete. Today the addition's warning names the storage version (#528). Defaulting against
    the storage version as well, where conversion is `None`, is a possible follow-up once the apiserver's behaviour has
    been verified.
14. **Fuller Claim Sync**: `syncClaimSpec` (§6.4a) mirrors the claim syncer's spec rules but not two others. An XRD's
    `enforcedCompositionRef` stops the claim's `compositionRef` from being propagated, and the syncer also copies the
    claim's labels and annotations (minus `*.kubernetes.io` keys) onto the backing XR. An existing backing XR is
    rendered with the labels and annotations it has in the cluster, so a template reading one the claim has just
    changed sees the old value.
15. **Wider Reclamation of Dead Runs' Resources**: The run reaper (§6.7.2) only sees runs that share its cache
    directory and does not run on Windows. Reclaiming across CI containers that share one Docker daemon would need the
    lease to live where every client can reach it, or a liveness signal Docker itself can observe.

These enhancements would expand the utility of the engine and make it more accessible to all user personas.

## 11. Alternatives Considered

1. **External diffing tool**: Keeping the engine in a separate tool. This is where it started: crossplane-diff was a
   standalone `crossplane-diff` binary that imported this module's render, load, validate and resource tree packages.
   Moving the engine into the CLI lets simulate put its diffs and the providers' plans in one report and keeps one copy
   of the render path's behaviour. It was copied rather than imported, because crossplane-diff imports this module and
   importing back would be a cycle.

2. **Server-side diffing**: Implementing diffing functionality server-side in Crossplane controllers. While this would
   potentially be more accurate and efficient, it would be more complex to implement and require changes to both the
   server and the CLI. Isolating our changes to the CLI reduces the blast radius significantly.

## 12. Project Structure and Implementation

### 12.1 Package Layout

The engine sits under `internal/diff/`, with the simulate commands and the code around it alongside:

```
cmd/crossplane/
├── xr/simulate.go                 # `crossplane xr simulate`: loads XRs and claims, calls simulate.Runner
├── composition/simulate.go        # `crossplane composition simulate`: loads Compositions
└── project/simulate.go            # `crossplane project simulate`: builds the project's functions
internal/
├── simulate/                      # Runner (run.go), flags, input checks, the json/yaml/plan Result,
│                                  #   provider plans (xrplan.go) and diff server lifecycle
├── diffserver/                    # Runs provider packages as local diff servers and routes to them
├── containerruntime/              # Run ownership of labelled containers and networks;
│                                  #   reaps dead runs' (§6.7.2)
├── diff/
│   ├── diffprocessor/             # DiffProcessor, CompDiffProcessor, diff calculator, schema validator,
│   │                              #   defaulter, resource manager, composite resolver, requirements
│   │                              #   provider, function providers, render engine, applier,
│   │                              #   AdvisoryCollector (advisory channel)
│   ├── client/
│   │   ├── client.go              # Clients: client.New and Initialize
│   │   ├── core/                  # Initializable, InitializeClients
│   │   ├── kubernetes/            # ApplyClient (DryRunApply / DryRunCreate / DryRunPatch),
│   │   │                          #   AccessChecker (SSAR-backed), ResourceClient, SchemaClient,
│   │   │                          #   TypeConverter
│   │   └── crossplane/            # Composition, CompositionRevision, Definition, Function,
│   │                              #   Credential and ResourceTree clients
│   ├── compare/                   # GenerateDiff: structured ResourceDiff between two objects,
│   │                              #   cleanup and ignore paths (compare.Options)
│   ├── renderer/                  # DiffRenderer and CompDiffRenderer, the -o diff output
│   ├── result/                    # The report model: XRReport, CompDiffOutput, ResourceDiff,
│   │                              #   OutputError, verdicts, dry-run warnings
│   ├── ref/                       # [namespace/]name composite refs for --name
│   ├── types/                     # Shared types (CompositionProvider, ResolvedComposition, etc.)
│   └── testutils/                 # Mock builders and mocks used by the engine's tests
└── testutils/integration/         # envtest cluster, fixtures, the orphaned-envtest reaper,
    └── simharness/                #   and the harness that runs crossplane-diff's cases (§4)
pkg/
├── render/                        # The render machinery the engine calls (EngineFlags, CompositionOutputs)
├── load/                          # The -f loader (§9.5.1)
└── validate/                      # SchemaValidate (§9.5.2)
```

### 12.2 Key Implementation Features

1. **No Command of Its Own**: The engine is reached only through `crossplane xr simulate`, `crossplane composition
   simulate` and `crossplane project simulate`, which share one `simulate.Runner`. The XR path diffs input XRs and
   claims against the cluster; the composition path runs impact analysis for proposed Compositions. Both share the
   same per-XR rendering and diffing core.
2. **Crossplane v2 Support**: Full support for both v1 and v2 XRDs, including namespaced composite resources (§2).
3. **Structured Output**: JSON and YAML (`-o json`, `-o yaml`), and the default `plan` output, are simulate's
   `Result` (§6.8.2), carrying the engine's report together with the providers' plans.
4. **Integration Testing**: Integration tests run against `envtest` (much faster than full e2e) through the real
   commands (§4), with structured assertions that avoid ANSI golden-file fragility.

### 12.3 Namespace Handling Implementation

- **Automatic Detection**: Detects XRD scope (Cluster vs Namespaced) from resource definitions.
- **Input Namespaces**: A claim or namespaced XR with no namespace gets the kubeconfig context's namespace, and a
  cluster-scoped XR's namespace is cleared, as `kubectl apply` would (`checkComposites`, `internal/simulate/inputs.go`).
- **Namespace Propagation**: Crossplane's render (`composite.RenderComposedResourceMetadata`) propagates the XR's
  namespace onto composed resources during rendering; the engine does not duplicate that logic.
- **Cluster-scoped Cleanup**: `removeNamespacesFromClusterScopedResources` runs after rendering and strips namespaces
  from any composed resource whose CRD is `Cluster`-scoped, a workaround for that propagation, which would otherwise
  leave cluster-scoped resources with an unwanted namespace (see §9.5.6.3).
- **Scope Validation**: `SchemaValidator.ValidateScopeConstraints` enforces namespace rules (e.g., namespaced XRs
  cannot own cluster-scoped managed resources except Claims).
- **Cross-namespace Protection**: Prevents invalid cross-namespace resource references.
- **Test Coverage**: The integration cases cover legacy (v1) cluster-scoped, v2 cluster-scoped and v2 namespaced XRs.

## 13. Conclusion

The diff engine lets the simulate commands show what applying Crossplane resources would change in a cluster before
they are applied. The layered architecture with clear separation of concerns makes the code modular, testable, and
maintainable.

The extensive use of interfaces and dependency injection allows for easy customization and testing. The caching
mechanisms improve performance for frequently accessed resources.

The comprehensive test coverage ensures that the engine correctly handles the wide variety of scenarios users may
encounter, from simple resource modifications to complex composition hierarchies with external dependencies.

While the current implementation primarily targets the CI/CD Pipeline User persona due to its permission requirements,
the design is flexible enough to evolve and better support other personas in the future. The planned enhancements
outlined in this document will gradually expand accessibility to Composition Developers and End-User Developers by
reducing permission requirements and providing more targeted functionality.

## 14. List of Figures

1. Figure 1: Layered architecture showing the main components in each layer and the dependencies between layers
2. Figure 2: Data flow through the diff engine
3. Figure 3: DiffProcessor architecture showing its subcomponents and their relationships
4. Figure 4: Resource loading and validation architecture showing how resources are loaded and validated
5. Figure 5: The diff renderers and the report model they and simulate's result present
6. Figure 6: Kubernetes and Crossplane client architecture showing the interfaces and how they are wired
7. Figure 7: Call sequence from a simulate command through the diff engine
