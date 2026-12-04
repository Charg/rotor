#!/usr/bin/env bash
# Build rotor as a static binary, the way releases are built:
#
#   hack/build.sh [--version <v>] [--out <path>]
#
# --version sets main.version (`rotor --version`); without it rotor reports dev-<revision>.
# --out defaults to bin/rotor. GOOS and GOARCH from the environment cross-compile.

# shellcheck source=hack/tools.sh
source "$(dirname "${BASH_SOURCE[0]}")/tools.sh"

require_tools go

version=""
out="bin/rotor"
while (($# > 0)); do
  case "$1" in
    --version)
      version="${2:?--version needs a value}"
      shift 2
      ;;
    --out)
      out="${2:?--out needs a value}"
      shift 2
      ;;
    *) die "usage: $0 [--version <v>] [--out <path>]" ;;
  esac
done

ldflags="-s -w"
if [ -n "${version}" ]; then
  ldflags+=" -X main.version=${version}"
fi

# Relative to where the caller ran it (just runs recipes from the repo root).
case "${out}" in
  /*) ;;
  *) out="${PWD}/${out}" ;;
esac

cd "${REPO_ROOT}"
log "go build ${GOOS:-$(go env GOOS)}/${GOARCH:-$(go env GOARCH)} -> ${out}"
CGO_ENABLED=0 go build -trimpath -ldflags "${ldflags}" -o "${out}" ./cmd/rotor
