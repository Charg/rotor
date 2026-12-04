#!/usr/bin/env bash
# Recompute the nix package's vendorHash (flake.nix) after go.mod or go.sum changed: build the Go
# modules with a fake hash, take the hash nix reports, and write it back. A correct hash is left as
# it is. Exits non-zero only when the build fails for another reason.
#
#   hack/vendor-hash.sh           # fix flake.nix in place
#   hack/vendor-hash.sh --print   # print the right hash on stdout and leave flake.nix as it was
#
# --print is for CI on a Renovate PR (.github/workflows/vendor-hash-check.yaml, through
# hack/vendor-hash-check.sh): that job is read-only, and a trusted workflow applies the fix
# (hack/vendor-hash-apply.sh).
#
# Building with a fake hash, rather than checking the current one, matters: nix would accept a stale
# hash whose output is still in the store.

# shellcheck source=hack/tools.sh
source "$(dirname "${BASH_SOURCE[0]}")/tools.sh"

usage="usage: $0 [--print]"
print=false
case "${1:-}" in
  "") ;;
  --print) print=true ;;
  *) die "${usage}" ;;
esac
(($# <= 1)) || die "${usage}"

require_tools nix sed grep

cd "${REPO_ROOT}"

flake=flake.nix
fake='sha256-AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA='
line_re='^\([[:space:]]*vendorHash = "\)[^"]*\(";\)$'

[ "$(grep -c "${line_re}" "${flake}")" = 1 ] || die "${flake}: want exactly one vendorHash = \"...\"; line"
old="$(sed -n 's/^[[:space:]]*vendorHash = "\([^"]*\)";$/\1/p' "${flake}")"

set_hash() {
  sed -i "s|${line_re}|\1$1\2|" "${flake}"
}

# Put the old hash back when done (--print) or if anything below fails.
trap 'set_hash "${old}"' EXIT
set_hash "${fake}"

log "building the Go modules with a fake vendorHash"
if out="$(nix build --no-link --print-build-logs '.#rotor.goModules' 2>&1)"; then
  die "the build passed with a fake vendorHash: is vendorHash still used?"
fi
new="$(printf '%s\n' "${out}" | sed -n 's/^[[:space:]]*got:[[:space:]]*\(sha256-[A-Za-z0-9+/=]*\)$/\1/p' | tail -1)"
if [ -z "${new}" ]; then
  printf '%s\n' "${out}" >&2
  die "the Go modules failed to build (no hash mismatch reported)"
fi

if "${print}"; then
  printf '%s\n' "${new}"
  exit 0
fi

trap - EXIT
set_hash "${new}"
if [ "${new}" = "${old}" ]; then
  log "vendorHash is current: ${new}"
else
  log "vendorHash: ${old} -> ${new}"
fi
