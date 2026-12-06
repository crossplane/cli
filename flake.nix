# New to Nix? Start here:
#   Language basics:  https://nix.dev/tutorials/nix-language
#   Flakes intro:     https://zero-to-nix.com/concepts/flakes
{
  description = "Crossplane CLI";

  inputs = {
    nixpkgs.url = "github:NixOS/nixpkgs/nixos-26.05";
    nixpkgs-unstable.url = "github:NixOS/nixpkgs/nixpkgs-unstable";
  };

  outputs =
    {
      self,
      nixpkgs,
      nixpkgs-unstable,
    }:
    let
      # Set by CI to override the auto-generated dev version.
      buildVersion = null;

      # Platforms we build Go binaries for.
      goPlatforms = [
        {
          os = "linux";
          arch = "amd64";
        }
        {
          os = "linux";
          arch = "arm64";
        }
        {
          os = "linux";
          arch = "arm";
        }
        {
          os = "linux";
          arch = "ppc64le";
        }
        {
          os = "darwin";
          arch = "arm64";
        }
        {
          os = "darwin";
          arch = "amd64";
        }
        {
          os = "windows";
          arch = "amd64";
        }
      ];

      # Systems where Nix runs (dev machines, CI).
      supportedSystems = [
        "x86_64-linux"
        "aarch64-linux"
        "x86_64-darwin"
        "aarch64-darwin"
      ];

      # Semantic version for binaries. Uses buildVersion if set by CI, otherwise
      # generates a dev version from git metadata.  (self ? shortRev tests if
      # the attribute exists - clean commits have shortRev, uncommitted changes
      # have dirtyShortRev.)
      version =
        if buildVersion != null then
          buildVersion
        else if self ? shortRev then
          "v0.0.0-${builtins.toString self.lastModified}-${self.shortRev}"
        else
          "v0.0.0-${builtins.toString self.lastModified}-${self.dirtyShortRev}";

      # Helpers for per-system outputs.
      forAllSystems = f: nixpkgs.lib.genAttrs supportedSystems (system: forSystem system f);
      forSystem =
        system: f:
        f {
          inherit system;
          pkgs = import nixpkgs {
            inherit system;
            overlays = [
              (_final: prev: {
                # Allow use of pkgs.unstable.<package-name> to pull individual
                # packages from nixpkgs-unstable.
                unstable = import nixpkgs-unstable {
                  inherit (prev.stdenv.hostPlatform) system;
                };
              })
            ];
          };
        };

    in
    {
      # Build outputs (nix build).
      packages = forAllSystems (
        { pkgs, ... }:
        let
          build = import ./nix/build.nix { inherit pkgs self; };
        in
        {
          default = build.binary { inherit version; };
          release = build.release {
            inherit
              version
              goPlatforms
              ;
          };
          # Vendor-dependency derivation, used by `nix run .#tidy` to refresh
          # the hash in nix/vendor-hashes.nix.
          crossplane-vendor = build.vendor.root;
          # Crossplane's CRDs, used by `nix run .#tidy` to refresh the hash in
          # nix/crossplane-crds.nix. Wrapped in a derivation because that file
          # evaluates to a path inside the fetched source, and packages must be
          # derivations; building it fetches (and hash-checks) that source.
          crossplane-crds = pkgs.runCommand "crossplane-crds" { } ''
            ln -s ${import ./nix/crossplane-crds.nix { inherit pkgs; }} $out
          '';
        }
      );

      # CI checks (nix flake check).
      checks = forAllSystems (
        { pkgs, ... }:
        let
          checks = import ./nix/checks.nix { inherit pkgs self; };
        in
        {
          test = checks.test { inherit version; };
          generate = checks.generate { inherit version; };
          go-lint = checks.goLint { inherit version; };
          shell-lint = checks.shellLint { };
          nix-lint = checks.nixLint { };
        }
      );

      # Development commands (nix run .#<app>).
      apps = forAllSystems (
        { pkgs, ... }:
        let
          build = import ./nix/build.nix { inherit pkgs self; };
          apps = import ./nix/apps.nix { inherit pkgs; };
        in
        {
          test = apps.test { };
          integration-test = apps.integration-test { };
          lint = apps.lint { };
          docs-lint = apps.docs-lint { };
          generate = apps.generate { };
          tidy = apps.tidy { };
          tidy-go-templates = apps.tidy-go-templates { };
          push-artifacts = apps.pushArtifacts {
            inherit version;
            release = build.release {
              inherit version goPlatforms;
            };
          };
          promote-artifacts = apps.promoteArtifacts { };
        }
      );

      # Development shell (nix develop).
      devShells = forAllSystems (
        { pkgs, ... }:
        {
          default = pkgs.mkShell {
            buildInputs = [
              pkgs.coreutils
              pkgs.gnused
              pkgs.ncurses
              pkgs.unstable.go_1_27
              pkgs.unstable.golangci-lint
              pkgs.kubectl
              pkgs.kind
              pkgs.docker-client
              pkgs.gotestsum
              pkgs.awscli2

              # Code generation
              pkgs.buf
              pkgs.goverter
              pkgs.protoc-gen-go
              pkgs.protoc-gen-go-grpc
              pkgs.kubernetes-controller-tools

              # Nix
              pkgs.nixfmt
            ];

            shellHook = ''
              export PS1='\[\033[38;2;243;128;123m\][cros\[\033[38;2;255;205;60m\]spla\[\033[38;2;53;208;186m\]ne]\[\033[0m\] \w \$ '

              source <(kubectl completion bash 2>/dev/null)
              source <(kind completion bash 2>/dev/null)

              alias k=kubectl

              echo "Crossplane development shell ($(go version | cut -d' ' -f3))"
              echo ""
              echo "  nix run .#test          nix run .#generate"
              echo "  nix run .#lint          nix run .#tidy"
              echo ""
              echo "  nix build               nix flake check"
              echo ""
            '';
          };
        }
      );
    };
}
