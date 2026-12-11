# Integration tests

These rules cover integration-test fixtures wherever they live, including
`cmd/crossplane/{xr,composition,project}/testdata/`, not only this directory.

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
