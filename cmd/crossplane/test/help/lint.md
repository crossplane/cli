The `test lint` command validates Crossplane test suite files without running them. It runs offline, and needs no Docker or control plane.

A test suite is a YAML file with a `CompositionTest` or an `OperationTest` of the `test.crossplane.io/v1alpha1` API. `test lint` validates each one against the CRDs of that API, in the same way that `crossplane resource validate` validates resources against CRDs. It finds mistakes such as a typo in a field name, a missing input, or a test case without a name, before you run the tests.

## Test suite files

A `CompositionTest` renders an XR through a Composition, and an `OperationTest` renders an Operation. Each lists test cases, and each test case gives the inputs of `crossplane composition render` or `crossplane operation render`, as a `path` to a file or as inline `raw` content. A relative `path` is relative to the test suite file. For example:

```yaml
apiVersion: test.crossplane.io/v1alpha1
kind: CompositionTest
metadata:
  name: aws-infrastructure
spec:
  tests:
  - name: with-team
    inputs:
      xr:
        path: ../examples/xr.yaml
      composition:
        path: ../apis/composition.yaml
      functions:
        path: ../apis/functions.yaml
```

A file can hold more than one test suite, as separate YAML documents.

### Validation rules

A test suite follows these rules, and `test lint` reports a problem for each one that it breaks:

- The test suite has a `spec`, and `spec.tests` is a list with at least one test case.
- Each test case has a `name`, which isn't blank, and `inputs`. No test case has the name of an earlier one, so a failure names its test case. The later test case is the problem, and `test lint` reports it as `Duplicate value`.
- Each test case has the mandatory inputs: `xr` and `composition` for a `CompositionTest`, and `operation` for an `OperationTest`.
- Each input sets one of `raw` (inline content) or `path` (file location), and not both. A `path` isn't blank.
- A single resource in `raw` is an object.
- A list in `raw` isn't empty, and each entry is an object.
- The test suite has no field that the type doesn't define, so a typo such as `xrdz` is a problem.

`test lint` validates the test suite files themselves. It doesn't verify that the files that the inputs refer to exist, so you can lint test suites before their fixtures exist, and it doesn't validate the content of a `raw` resource, other than that it's an object.

## Lint files and directories

Each argument can be a file, a directory, or `-` for standard input. A file can have more than one YAML document, and `test lint` lints each document on its own. The results come in the order of the arguments.

For a directory, `test lint` lints the files with the extension `.yaml` or `.yml` directly in it. A test directory often has the fixtures of the tests next to the test suites, in subdirectories, so `test lint` searches subdirectories only with `--recursive` / `-r`. Extensions are case-sensitive, so `test lint` skips `A.YAML`. It includes hidden files and directories. It doesn't search for `.json` files, but it lints JSON content in a `.yaml` file, and a file that you name as a target, whatever its extension.

## Read the results

`test lint` prints a line for each document. The line starts with a symbol, names the file the document came from (as you gave it on the command line, or found in a directory you gave, or `-` for standard input), and has the `Kind/name` of the document. Under it, `test lint` lists the test cases of a test suite, and the problems and the reasons, which start with `-`, under what they're about. An empty line separates the documents. For example:

```
[✓] tests/suites.yaml: CompositionTest/first
  [✓] first-case

[x] tests/suites.yaml: CompositionTest/second
  [x] second-case
    - inputs.xr: Invalid value: exactly one of raw or path must be set
  [x] (unnamed test case 2)
    - name: Required value

[x] tests/empty.yaml: CompositionTest/
  - spec.tests: Invalid value: 0: spec.tests in body should have at least 1 items

[?] tests/fixtures.yaml: ConfigMap/fixtures
  - not a test suite

[!] tests/typo.yaml: COmpositionTest/typo
  - wrong kind: COmpositionTest
  - possible test suite: apiVersion is "test.crossplane.io/v1alpha1"
  - possible test suite: kind is "COmpositionTest"

Documents:  5 total, 1 passed, 2 failed, 1 warning, 1 unknown
Test cases: 3 total, 1 passed, 2 failed
```

A problem line is `<field>: <message>`. The field is relative to the test case, and the message is the one that validation gives, without rewording, except for a repeated key, which `test lint` words itself. `test lint` lists a problem of the test suite itself, such as having no test cases, under the test suite. A test suite that has no `metadata.name` appears as `Kind/`, and a test case that has no `name` appears as `(unnamed test case N)`, where N is its place in the list.

- `[✓]` is a test suite, or a test case, that's valid. It never fails the command.
- `[x]` is a test suite, or a test case, that has problems, which `test lint` lists. It always fails the command.
- `[!]` is a warning: it looks like a test suite, but lint can't validate it, so it would go unchecked. It fails the command only with `--error-on-warnings`.
- `[?]` is an unknown document: it isn't a test suite, so there's nothing to lint, such as a Deployment or a Helm template. It fails the command only with `--error-on-unknown`.

The last two lines are a summary that counts the documents and the test cases, and the warnings and the unknown documents when there are some.

## Warnings and unknown documents

A directory of tests can hold anything, such as fixtures, CI workflows and Helm templates, and none of it stops the command. A document that isn't a test suite is unknown `[?]`: there's nothing to lint in it. If it looks like a test suite with a mistake in it, such as a typo in the kind, it's a warning `[!]` instead, because the mistake would go unchecked otherwise. Both list their reasons, and the other documents are still linted.

### Warnings

- A manifest with a valid `apiVersion` or `kind`, or one valid except for the case, or an `apiVersion` of the group `test.crossplane.io` with another version (`test.crossplane.io/v1beta1`), that isn't a test suite. The valid values are `apiVersion: test.crossplane.io/v1alpha1`, and `kind: CompositionTest` or `OperationTest`. The reasons are a line for each field that's missing or wrong (`missing apiVersion`, `missing kind`, `wrong apiVersion: tests.example.org/v1alpha1`, `wrong kind: COmpositionTest`), then `possible test suite: kind is "COmpositionTest"` for each field that matches.
- YAML that the parser rejects, with a line that declares a test suite: `apiVersion: test.crossplane.io/...`, or `kind: CompositionTest` or `OperationTest` (the value in any case, the key as written). The reasons are `invalid YAML: <the error of the parser>`, and `possible test suite: kind is "OperationTest"`.
- A document that the decoder rejects, such as a `kind` that isn't a string, and that declares a test suite the same way. The reasons are `invalid manifest: <the error of the decoder>`, and a `possible test suite` line for each field that matches.
- A file that the command can't open or split into documents, or a directory that it can't read, inside a target. The other files are still linted. The reason is `cannot read: open tests/a.yaml: permission denied`, the error of the system, unchanged.

A target that you name on the command line must exist and be readable. If it isn't, `test lint` stops before it lints anything, with an error such as `cannot load the test suites: cannot access input source: stat tests/typo: no such file or directory`, and a non zero exit code. `test lint` treats what it finds inside a directory as data: it reports a problem there, but doesn't stop the run.

### Unknown documents

- Any other YAML that the parser rejects, such as a Helm template: `invalid YAML: <the error of the parser>`.
- Any other document that the decoder rejects: `invalid manifest: <the error of the decoder>`.
- A manifest with an `apiVersion` and a `kind`, and neither belongs to the API, such as a `Deployment`: `not a test suite`.
- A list, or a single value: `not a Kubernetes manifest: a list or a single value`.
- A mapping with no `apiVersion`, no `kind`, or neither, and the other doesn't belong to the API: `missing apiVersion` and `missing kind`, one on each line. An `apiVersion` that isn't a string, such as `apiVersion: 5`, is `apiVersion is not a string` and not `missing apiVersion`.
- A directory with no YAML files: `no YAML files found`, and, if it has subdirectories that `test lint` doesn't search, `subdirectories are searched only with --recursive`.
- An empty file, or empty standard input: `no content`.

A reason line is `<label>: <detail>`, or only a label when there is nothing to add. The label is one of those in the preceding lists. The detail of `invalid YAML` and `invalid manifest` is the error of the parser or of the decoder, unchanged, and the one of `invalid manifest` can include a dump of the document. A `possible test suite` line quotes the line of the document that matched, as in the example in Read the results.

## Exit codes

- `0`: `test lint` ran, and found nothing that fails it.
- `1`: `test lint` couldn't run: an error.
- `2`: `test lint` ran, and a test suite has problems: it's `[x]`.
- `3`: `test lint` ran, and found something that isn't a test suite and fails it: with `--error-on-warnings`, a `[!]`, and with `--error-on-unknown`, a `[?]`. It also exits with `3` if it validated no test suite: every result is a `[!]` or a `[?]`, or there are none, even without those options.
- `80`: the command line is wrong: a usage error.

If a test suite has problems and a warning or an unknown document also fails the command, the exit code is `2`. The codes follow the simulate commands, such as `crossplane resource simulate`: `2` is an input that fails validation, and `3` is a result that the command found.

A warning isn't a test, so as with a missing schema in `crossplane resource validate`, it doesn't fail the command by default, as long as `test lint` validated at least one test suite. A run that validated none checked nothing, so it fails. This catches a directory that has no test suites, or a test suite that's too broken to validate. In CI, set `--error-on-warnings` so that a test suite with a mistake in it, or a file in a directory that `test lint` can't open, doesn't pass unchecked.

## Output formats

With `--output text`, the default, the command prints the results as in Read the results. With `--output json` or `--output yaml` it prints structured data, with the names that `crossplane resource validate` uses: a `summary` with the same counts as the last lines (`total`, `valid`, `invalid`, `warnings` and `unknown`), and the `resources`. Each resource has its `source`, `apiVersion`, `kind`, `name` and `status` (`valid`, `invalid`, `warning` or `unknown`), which are empty for a document that isn't a manifest and for a target that `test lint` can't open, its `reasons` if it's a warning or unknown, its `errors`, and its `testCases`. It leaves out `errors`, `reasons` and `testCases` when there are none. Each test case has its `position`, `name` and `status`, and its `errors`. Each error has the same `type`, `field` (the full path), `message` and `value` as in `crossplane resource validate`. The `type` is also `duplicateName` for a test case that has the name of an earlier one.

## Examples

Lint a single test suite file:

```shell
crossplane test lint testcase.yaml
```

Lint several test suites at once:

```shell
crossplane test lint testcases/a.yaml testcases/b.yaml
```

Lint the test suites in a directory:

```shell
crossplane test lint tests/
```

Lint the test suites in a directory and all its subdirectories:

```shell
crossplane test lint -r tests/
```

In CI, also fail on documents that aren't test suites:

```shell
crossplane test lint --error-on-unknown tests/
```

In CI, also fail on what looks like a test suite but lint can't validate:

```shell
crossplane test lint --error-on-warnings tests/
```
