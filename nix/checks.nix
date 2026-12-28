# CI check builders for Crossplane CLI.
#
# Checks run inside the Nix sandbox without network or filesystem access. This
# makes them fully reproducible but means Go modules must come from the module
# cache pinned by nix/vendor-hashes.nix.
#
# Most checks use buildGoModule with proxyVendor, which makes the full module
# graph available offline (so the sandboxed checkPhase can `go test`/`go
# generate`). This is different from apps, which run outside the sandbox and
# can access Go modules normally.
#
# All checks are builder functions that take an attrset of arguments and return
# a derivation. The actual check definitions live in flake.nix.
{ pkgs, self }:
let
  # Go builders backed by a single shared per-module vendor cache.
  # See nix/go-builders.nix.
  inherit (import ./go-builders.nix { inherit pkgs self; }) buildRoot;
  crossplaneCRDs = import ./crossplane-crds.nix { inherit pkgs; };
in
{
  # Run Go unit tests with coverage
  test =
    { version }:
    buildRoot {
      pname = "crossplane-cli-test";
      inherit version;
      src = self;

      # Runs untagged unit tests only; the integration tests (envtest) run
      # through the integration-test app. CROSSPLANE_CRDS_DIR serves the
      # untagged CRD helper tests in internal/testutils/integration.
      env = {
        CGO_ENABLED = "0";
        CROSSPLANE_CRDS_DIR = crossplaneCRDs;
      };

      dontBuild = true;

      checkPhase = ''
        runHook preCheck
        # Fail tests that read the host's Docker config instead of isolating
        # it; see the test app in nix/apps.nix.
        DOCKER_CONFIG=$(mktemp -d)
        export DOCKER_CONFIG
        echo '{"credsStore":"crossplane-test-no-such-helper"}' >"$DOCKER_CONFIG/config.json"
        go test -covermode=count -coverprofile=coverage.txt ./...
        runHook postCheck
      '';

      installPhase = ''
        mkdir -p $out
        cp coverage.txt $out/
      '';
    };

  # Run golangci-lint (without --fix, since source is read-only)
  goLint =
    { version }:
    buildRoot {
      pname = "crossplane-cli-go-lint";
      inherit version;
      src = self;

      env.CGO_ENABLED = "0";

      nativeBuildInputs = [ pkgs.unstable.golangci-lint ];

      dontBuild = true;

      checkPhase = ''
        runHook preCheck
        export GOLANGCI_LINT_CACHE=$TMPDIR/.cache/golangci-lint
        golangci-lint run
        runHook postCheck
      '';

      installPhase = ''
        mkdir -p $out
        touch $out/.lint-passed
      '';
    };

  # Verify generated code matches committed code
  generate =
    { version }:
    buildRoot {
      pname = "crossplane-cli-generate-check";
      inherit version;
      src = self;

      env.CGO_ENABLED = "0";

      nativeBuildInputs = [
        pkgs.buf
        pkgs.goverter
        pkgs.protoc-gen-go
        pkgs.protoc-gen-go-grpc
        pkgs.kubernetes-controller-tools
      ];

      dontBuild = true;

      checkPhase = ''
        runHook preCheck

        echo "Running go generate..."
        go generate -tags generate .

        echo "Comparing against committed source..."
        for dir in proto apis cluster/crds; do
          if ! diff -rq "$dir" "${self}/$dir" > /dev/null 2>&1; then
            echo "ERROR: Generated code in $dir is out of date. Run 'nix run .#generate' and commit."
            exit 1
          fi
        done

        runHook postCheck
      '';

      installPhase = ''
        mkdir -p $out
        touch $out/.generate-passed
      '';
    };

  # Run shell linters (shellcheck, shfmt)
  shellLint =
    _:
    pkgs.runCommand "crossplane-cli-shell-lint"
      {
        nativeBuildInputs = [
          pkgs.findutils
          pkgs.shellcheck
          pkgs.shfmt
        ];
      }
      ''
        cd ${self}
        find . -name '*.sh' -type f | while read -r script; do
          shellcheck "$script"
          shfmt -d "$script"
        done
        mkdir -p $out
        touch $out/.shell-lint-passed
      '';

  # Run Nix linters (statix, deadnix, nixfmt)
  nixLint =
    _:
    pkgs.runCommand "crossplane-cli-nix-lint"
      {
        nativeBuildInputs = [
          pkgs.statix
          pkgs.deadnix
          pkgs.nixfmt
        ];
      }
      ''
        statix check ${self}
        deadnix --fail ${self}/flake.nix ${self}/nix
        nixfmt --check ${self}/flake.nix ${self}/nix/*.nix
        mkdir -p $out
        touch $out/.nix-lint-passed
      '';
}
