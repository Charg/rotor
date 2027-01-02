{
  description = "Ticket board and dispatcher for coding agents running in herdr";

  inputs.nixpkgs.url = "github:NixOS/nixpkgs/nixos-26.05";

  outputs =
    { self, nixpkgs }:
    let
      systems = [
        "x86_64-linux"
        "aarch64-linux"
        "x86_64-darwin"
        "aarch64-darwin"
      ];
      forAllSystems = f: nixpkgs.lib.genAttrs systems (system: f nixpkgs.legacyPackages.${system});
      # A Python app's bin/ alone. The package itself would put its python3 and PYTHONPATH into the
      # shell, ahead of a project's own interpreter.
      pythonApp =
        pkgs: app:
        pkgs.symlinkJoin {
          inherit (app) pname version;
          paths = [ app ];
          postBuild = "find $out -mindepth 1 -maxdepth 1 ! -name bin -exec rm -r {} +";
        };
      # Bumped by release-please (release-please-config.json); don't edit by hand.
      version = "0.7.0"; # x-release-please-version
      # rotor built with the Go the dev shell uses: nixpkgs' go can be older than go.mod's go line.
      # vendorHash is kept current by `just vendor-hash` (hack/vendor-hash.sh).
      rotorFor =
        pkgs:
        (pkgs.buildGoModule.override { go = pkgs.golangci-lint.go; }) {
          pname = "rotor";
          inherit version;
          src = self;
          vendorHash = "sha256-iBGBnWa6uluNzIVg12cllhQgFJCZRMcsMZ53B7tI5L0=";
          subPackages = [ "cmd/rotor" ];
          env.CGO_ENABLED = "0";
          ldflags = [
            "-s"
            "-w"
            "-X main.version=${version}"
          ];
          # The tests need git and a writable home; CI runs them in the dev shell (just test).
          doCheck = false;
          meta = {
            description = "Ticket board and dispatcher for coding agents running in herdr";
            homepage = "https://github.com/Charg/rotor";
            mainProgram = "rotor";
          };
        };
    in
    {
      packages = forAllSystems (pkgs: rec {
        rotor = rotorFor pkgs;
        default = rotor;
      });

      overlays.default = final: _prev: { rotor = rotorFor final; };

      devShells = forAllSystems (pkgs: {
        default = pkgs.mkShellNoCC {
          packages = [
            # Task runner and git hooks.
            pkgs.just
            pkgs.prek
            # Lint (hack/lint.sh).
            pkgs.actionlint
            pkgs.nixfmt
            pkgs.shellcheck
            (pythonApp pkgs pkgs.yamllint)
            pkgs.zizmor
            # go flavour (hack/lint.d/go.sh). The Go golangci-lint is built with, which can be newer than
            # pkgs.go: golangci-lint refuses a module whose go line is newer than its own Go.
            pkgs.golangci-lint.go
            pkgs.golangci-lint
            # Used by the scripts directly.
            pkgs.git
            pkgs.gh # hack/release.sh uploads the release binaries
            pkgs.jq # hack/vendor-hash-*.sh read and write the vendorHash artifact
            pkgs.nodejs # hack/mod-test.sh runs the herdr-app mod's tests
          ];
          # go flavour: the shell has no C compiler (mkShellNoCC), so Go builds without cgo, as static
          # binaries for containers usually are. A project that needs cgo adds pkgs.gcc and drops this.
          CGO_ENABLED = "0";
        };
      });

      formatter = forAllSystems (pkgs: pkgs.nixfmt);
    };
}
