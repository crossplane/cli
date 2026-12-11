# Agent guide

Read [`CONTRIBUTING.md`](CONTRIBUTING.md) before making any change, and follow
it. It covers the command tree, command maturity levels, embedded help, and
keeping the design docs under `design/` in sync with the code. It also links to
the Crossplane contributing guide and [AI policy] this repository follows.

Nested guides add diff engine rules: follow
[`internal/diff/AGENTS.md`](internal/diff/AGENTS.md) when changing
`internal/diff/`, and
[`internal/testutils/integration/AGENTS.md`](internal/testutils/integration/AGENTS.md)
when changing integration tests or their fixtures, including those under
`cmd/crossplane/*/testdata/`.

[AI policy]: https://github.com/crossplane/crossplane/tree/main/AI_POLICY.md
