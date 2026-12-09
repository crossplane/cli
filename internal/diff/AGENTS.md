# Diff engine code

The [diff engine design] states the engine's principles in §1.2: accuracy over
convenience, errors that fail only their composite, and errors that stay
machine-readable. Changes to `internal/diff/` and its tests follow from them.
The design doc triggers in the "Design Docs" section of
[`CONTRIBUTING.md`](../../CONTRIBUTING.md#design-docs) apply to changes here.

## Code

- Support both Crossplane v1 and v2 composites. Read a composite's Crossplane
  fields at both the v2 `spec.crossplane.*` and the legacy `spec.*` path, as
  `getCrossplaneRefPaths` in `internal/diff/client/crossplane` does. An unset
  `compositionUpdatePolicy` is `Automatic` (`XRUpdatePolicy`).
- Handle empty strings, nil maps and missing fields explicitly. A missing field
  and a malformed one are different cases, and only the first may default.
- Mock the engine's clients in unit tests with the builders in
  `internal/diff/testutils/mock_builder.go`. Extend a builder rather than
  writing a local mock.

[diff engine design]: ../../design/design-doc-diff-engine.md
