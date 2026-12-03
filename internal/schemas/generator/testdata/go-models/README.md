This directory is not test data. It holds the go.mod and go.sum we write for
generated Go models (embedded in `go.go`). The go.mod is named `go.mod.tmpl` so
Go tools don't treat this directory as a module. `models.go` is not embedded; it
imports the packages generated models depend on, so `go mod tidy` keeps their
requirements. Run `nix run .#tidy-go-templates` after editing `go.mod.tmpl`.
