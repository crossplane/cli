The `test lint` command statically validates Crossplane test suite files without executing them. It checks that each file:

* Parses as YAML.
* Has the `apiVersion` and `kind` of a `CompositionTest` or an `OperationTest`, in the `test.crossplane.io/v1alpha1` API.
* Has no fields that the test type doesn't have. A typo in the name of an optional input, such as `xrdz`, is an error.
* Has a non-empty `name` for each test case in `spec.tests`.
* Has all the mandatory `inputs` of each test case, each with exactly one of `.raw` (inline content) or `.path` (file location).

Lint checks the test suite files themselves. It doesn't look at the files that the inputs refer to (`.path`), so you can lint test suites before their fixtures exist.

Each positional argument can be a file or a directory. Directory arguments are scanned for `.yaml` and `.yml` files, and `--recursive` / `-r` also walks their subdirectories. Files and directories whose name starts with a dot, such as `.git`, are skipped, unless you name them as an argument.

## Outcomes

Each file, and each directory that has no YAML file, falls into exactly one category:

* `[✓]` passed: a test suite that passed all the checks.
* `[x]` failed: a test suite with errors. They are listed under it, one for each issue.
* `[!]` warned: a path that can't be used, or that looks like a test suite but has a mistake. See the warnings below.
* `[?]` unknown: nothing for lint to look at. It's a file that isn't a test suite (another API group or kind, or no `apiVersion` or `kind`), or a directory with no YAML file.

A warning is one of:

* The file is in the `test.crossplane.io` API group, but its version or kind isn't a known test type, for example `kind: COmpositionTest`. It's likely a typo.
* The kind is a known test type, but the API group isn't `test.crossplane.io`. It's likely a copy-paste mistake.
* The file can't be read or isn't valid YAML, or the directory can't be read. The message says why.
* `spec.tests` is empty, so the test suite has no test cases. This is a notice, see `--quiet`.

The command exits non-zero when any file fails. Warnings and unknown files don't change the exit code, unless you set `--error-on-warnings` or `--error-on-unknown`. The latter is useful in CI when a directory is expected to hold only test suite files.

`--quiet` hides the unknown files and directories, and the notices. They are still counted in the summary, which says how many are hidden. Failures and the other warnings are always shown.

The results are ordered by status (unknown, warned, failed, then passed), or as they were discovered with `--sort discovery`. The text output ends with a summary of the form `Total: N files, P passed, F failed, W warnings, U unknown`. With `--output json` or `--output yaml`, the output is a summary and the list of test suites, each with its path, status, errors and warnings. It always includes everything, whatever `--quiet` says.

## Examples

Lint a single CompositionTest file:

```shell
crossplane test lint testcase.yaml
```

Lint several test files at once:

```shell
crossplane test lint testcases/a.yaml testcases/b.yaml
```

Lint every test file in a directory (non-recursive):

```shell
crossplane test lint tests/
```

Lint every test file under a directory tree:

```shell
crossplane test lint -r tests/
```

In CI, fail on any warning or unknown file in addition to lint failures:

```shell
crossplane test lint --error-on-warnings --error-on-unknown -r tests/
```
