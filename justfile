# rotor: dev tasks. Every recipe assumes the nix toolchain is on PATH: run inside the
# dev shell (`nix develop`, or direnv via .envrc), or one-shot as `nix develop -c just <recipe>`.
# Recipes are one-line shims over scripts in hack/; CI calls the same recipes.

set shell := ["bash", "-euo", "pipefail", "-c"]

# List available recipes.
_default:
    @just --list --unsorted

# Run every linter: what CI and the pre-commit hook run.
lint:
    hack/lint.sh

# Format nix files, Go.
fmt:
    git ls-files -z -- '*.nix' | xargs -0 --no-run-if-empty nixfmt
    golangci-lint fmt ./...

# Run the Go tests, the hack/ script tests and the herdr-app mod's tests.
test:
    go test ./...
    hack/vendor-hash-apply-test.sh
    hack/mod-test.sh

# Install the prek git hooks from .pre-commit-config.yaml (once per clone).
install-hooks:
    prek install

# List the dev shell's packages and the versions flake.lock pins them to.
versions:
    @nix eval --raw ".#devShells.$(nix eval --impure --raw --expr builtins.currentSystem).default.nativeBuildInputs" \
      --apply 'ps: builtins.concatStringsSep "" (map (p: "${p.pname or p.name} ${p.version or "-"}\n") ps)'

# Recompute the nix package's vendorHash after go.mod or go.sum changed (--print: print it, change nothing).
vendor-hash *args:
    hack/vendor-hash.sh {{ args }}

# CI on a Renovate PR: write <out.json> for vendor-hash-apply if vendorHash is stale (needs HEAD_SHA, BRANCH).
vendor-hash-check out:
    hack/vendor-hash-check.sh {{ out }}

# CI, trusted: commit a checked vendorHash to its Renovate branch and start CI there (--dry-run: print it).
vendor-hash-apply *args:
    hack/vendor-hash-apply.sh {{ args }}

# Build the nix package (what CI's nix-build job runs).
nix-build:
    nix build --print-build-logs .#rotor

# Build the host binary into bin/rotor (or --out <path>), as releases are: --version <v> sets its version.
build *args:
    hack/build.sh {{ args }}

# Start ci.yaml on release-please's release PR branch (release-please.yml).
ci-dispatch branch:
    hack/ci-dispatch.sh {{ branch }}

# Build the release binaries for <tag> and upload them to its GitHub release (--dry-run: build only).
release tag *args:
    hack/release.sh {{ tag }} {{ args }}
