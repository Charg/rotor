#!/usr/bin/env bash
# Recompute the nix package's vendorHash (flake.nix) after go.mod or go.sum changed: build the Go
# modules with a fake hash, take the hash nix reports, and write it back. A correct hash is left as
# it is. Exits non-zero only when the build fails for another reason.
#
#   hack/vendor-hash.sh                 # fix flake.nix in place
#   hack/vendor-hash.sh --push <branch> # and, if it changed, commit it and push to <branch>
#
# --push is for CI on a Renovate PR (.github/workflows/vendor-hash.yaml): it authenticates with
# $GH_TOKEN, which must be a token whose pushes trigger workflows (not GITHUB_TOKEN), so the PR's
# checks run again on the fix.
#
# Building with a fake hash, rather than checking the current one, matters: nix would accept a stale
# hash whose output is still in the store.

# shellcheck source=hack/tools.sh
source "$(dirname "${BASH_SOURCE[0]}")/tools.sh"

push_branch=""
case "${1:-}" in
  "") ;;
  --push)
    [ -n "${2:-}" ] || die "usage: $0 [--push <branch>]"
    push_branch="$2"
    [ -n "${GH_TOKEN:-}" ] || die "--push needs GH_TOKEN"
    ;;
  *) die "usage: $0 [--push <branch>]" ;;
esac

require_tools nix sed grep git base64

cd "${REPO_ROOT}"

flake=flake.nix
fake='sha256-AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA='
line_re='^\([[:space:]]*vendorHash = "\)[^"]*\(";\)$'

[ "$(grep -c "${line_re}" "${flake}")" = 1 ] || die "${flake}: want exactly one vendorHash = \"...\"; line"
old="$(sed -n 's/^[[:space:]]*vendorHash = "\([^"]*\)";$/\1/p' "${flake}")"

set_hash() {
  sed -i "s|${line_re}|\1$1\2|" "${flake}"
}

# Put the old hash back if anything below fails.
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

trap - EXIT
set_hash "${new}"
if [ "${new}" = "${old}" ]; then
  log "vendorHash is current: ${new}"
else
  log "vendorHash: ${old} -> ${new}"
fi

if [ -z "${push_branch}" ] || git diff --quiet -- "${flake}"; then
  exit 0
fi
log "committing the new vendorHash and pushing it to ${push_branch}"
git add -- "${flake}"
git commit --quiet -m "chore(deps): update the nix package's vendorHash"
auth="$(printf 'x-access-token:%s' "${GH_TOKEN}" | base64 -w0)"
git -c "http.https://github.com/.extraheader=AUTHORIZATION: basic ${auth}" \
  push --quiet origin "HEAD:refs/heads/${push_branch}"
