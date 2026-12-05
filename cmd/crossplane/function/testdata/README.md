This directory does not actually contain test data. It contains the templates we
use to generate functions. It is called testdata because the `go` template
contains Go code, and nesting it under `testdata/` prevents Go tools from
treating that code as part of the CLI.
