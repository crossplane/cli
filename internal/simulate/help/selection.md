These flags choose which composite resources a Composition change reaches, and
how the change prints:

- `--namespace` (`-n`) simulates only composite resources in one namespace.
- `--name` takes `[namespace/]name` and simulates only that composite
  resource. It's repeatable or comma-separated. A bare name pairs with
  `--namespace`, or is cluster scoped without it.
- `--include-pinned` renders every pinned composite resource against the new
  Composition. By default `simulate` skips composite resources with a `Manual`
  composition update policy that `compositionRevisionRef` pins to a
  Composition revision, because they don't adopt a new revision on their
  own. A `Manual` composite resource with no revision yet gets the new one,
  so it's simulated like any other. Even without the flag, `simulate` simulates a
  pinned composite whose revision calls a function the run changes, rendered
  against the revision it's pinned to, so the preview shows what applying
  the change does to it today. With the flag it's rendered against the new
  Composition instead, which previews the composite advancing to it.
- `--analyze-on` sets the smallest Composition change that triggers impact
  analysis: `spec-change` only when the Composition spec changes;
  `any-change`, the default, also when only its metadata changes, which still
  creates a new CompositionRevision that composites re-point to; `always` even
  when the Composition is identical, for a pre-edit convergence baseline.
- `--minimize-composition` collapses each changed Composition to one line in
  `-o diff` output. Errors and Compositions with no changes still print in
  full.

When a run reaches both a claim and its composite resource, it reports the
change under the claim. If it skips the claim because the claim uses the Manual
update policy, but the claim's composite resource pins a revision that calls a
changed function, it reports the change under the composite resource.
