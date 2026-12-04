#!/usr/bin/env bash
# Read-only half of the vendorHash upkeep on Renovate PRs (.github/workflows/vendor-hash-check.yaml):
# compute the right vendorHash for the checked-out branch and, if flake.nix's is stale, write
# {hash, head_sha, branch} to <out.json> for the trusted fix workflow (hack/vendor-hash-apply.sh).
# A current hash writes nothing.
#
#   HEAD_SHA=<sha> BRANCH=<branch> hack/vendor-hash-check.sh <out.json>

# shellcheck source=hack/tools.sh
source "$(dirname "${BASH_SOURCE[0]}")/tools.sh"

out="${1:-}"
{ [ -n "${out}" ] && (($# == 1)); } || die "usage: HEAD_SHA=<sha> BRANCH=<branch> $0 <out.json>"
[ -n "${HEAD_SHA:-}" ] || die "HEAD_SHA is not set"
[ -n "${BRANCH:-}" ] || die "BRANCH is not set"

require_tools jq grep

new="$("${REPO_ROOT}/hack/vendor-hash.sh" --print)"
if grep -qF "vendorHash = \"${new}\";" "${REPO_ROOT}/flake.nix"; then
  log "vendorHash is current: ${new}"
  exit 0
fi

log "vendorHash is stale, want ${new}: writing ${out}"
jq -n --arg hash "${new}" --arg head_sha "${HEAD_SHA}" --arg branch "${BRANCH}" \
  '{hash: $hash, head_sha: $head_sha, branch: $branch}' >"${out}"
