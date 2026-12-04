#!/usr/bin/env bash
# Trusted half of the vendorHash upkeep on Renovate PRs: apply the hash that
# hack/vendor-hash-check.sh computed on the PR branch, without checking out or evaluating the
# branch.
#
#   hack/vendor-hash-apply.sh [--dry-run] <artifact.json>
#
# Run only by .github/workflows/vendor-hash-fix.yaml, from the default branch's checkout, with
# GH_TOKEN = the job's GITHUB_TOKEN and GITHUB_REPOSITORY set. The artifact came from a job that ran
# the PR branch's code, so every field is untrusted:
#
#   1. Validate it: hash is a sha256 SRI hash, branch is a renovate/ branch of this repository,
#      head_sha is 40 hex. Anything else fails and changes nothing.
#   2. If the branch has moved past head_sha, stop: the check on the new head handles it.
#   3. Read flake.nix at head_sha through the contents API, as text, replace its one
#      `vendorHash = "...";` line and PUT it back to the branch (a commit GitHub signs).
#   4. Start ci.yaml on the branch: a commit made with GITHUB_TOKEN triggers no workflows.
#
# --dry-run does 1-3 without writing (prints the new flake.nix line) and skips 4. $GH overrides the
# gh binary (tests: hack/vendor-hash-apply-test.sh).

# shellcheck source=hack/tools.sh
source "$(dirname "${BASH_SOURCE[0]}")/tools.sh"

usage="usage: $0 [--dry-run] <artifact.json>"
dry_run=false
if [ "${1:-}" = --dry-run ]; then
  dry_run=true
  shift
fi
(($# == 1)) || die "${usage}"
artifact="$1"

gh="${GH:-gh}"
require_tools jq sed grep base64 cmp "${gh}"

repo="${GITHUB_REPOSITORY:-}"
[[ "${repo}" =~ ^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$ ]] || die "GITHUB_REPOSITORY: want <owner>/<repo>, got '${repo}'"

# 1. Validate.
[ -f "${artifact}" ] || die "${artifact}: no such file"
field() {
  jq -er --arg k "$1" 'if type == "object" and (.[$k] | type) == "string" then .[$k] else error("missing") end' \
    "${artifact}" 2>/dev/null || die "${artifact}: want a string field $1"
}
hash="$(field hash)"
head_sha="$(field head_sha)"
branch="$(field branch)"

[[ "${hash}" =~ ^sha256-[A-Za-z0-9+/]{43}=$ ]] || die "hash '${hash}': want sha256-<43 base64 chars>="
[[ "${head_sha}" =~ ^[0-9a-f]{40}$ ]] || die "head_sha '${head_sha}': want 40 hex characters"
if ! [[ "${branch}" =~ ^renovate/[A-Za-z0-9._/-]+$ ]] || [[ "${branch}" == *..* ]]; then
  die "branch '${branch}': want a renovate/ branch"
fi

# Also checks the branch exists in this repository.
current="$("${gh}" api "repos/${repo}/branches/${branch}" --jq .commit.sha)" \
  || die "branch '${branch}' is not a branch of ${repo}"

# 2. Compare.
if [ "${current}" != "${head_sha}" ]; then
  log "branch moved, the next check handles it (${branch} is at ${current}, the artifact names ${head_sha})"
  exit 0
fi

# 3. Rewrite the vendorHash line.
work="$(mktemp -d)"
trap 'rm -rf "${work}"' EXIT
"${gh}" api "repos/${repo}/contents/flake.nix?ref=${head_sha}" >"${work}/contents.json" \
  || die "can't read flake.nix at ${head_sha}"
blob="$(jq -er '.sha' "${work}/contents.json")" || die "flake.nix at ${head_sha}: no blob sha"
jq -er '.content' "${work}/contents.json" | base64 -d >"${work}/flake.nix" \
  || die "flake.nix at ${head_sha}: can't decode its content"

line_re='^\([[:space:]]*vendorHash = "\)[^"]*\(";\)$'
count="$(grep -c "${line_re}" "${work}/flake.nix" || true)"
[ "${count}" = 1 ] || die "flake.nix at ${head_sha}: want exactly one vendorHash = \"...\"; line, found ${count}"

sed "s|${line_re}|\1${hash}\2|" "${work}/flake.nix" >"${work}/flake.new"
if cmp -s "${work}/flake.nix" "${work}/flake.new"; then
  log "vendorHash on ${branch} is already ${hash}"
  exit 0
fi
new_line="$(grep "${line_re}" "${work}/flake.new")"

if "${dry_run}"; then
  printf '%s\n' "${new_line}"
  exit 0
fi

log "committing vendorHash ${hash} to ${branch}"
jq -n --arg message "fix(deps): update vendorHash" --arg sha "${blob}" --arg branch "${branch}" \
  --rawfile content <(base64 -w0 "${work}/flake.new") \
  '{message: $message, content: $content, sha: $sha, branch: $branch}' >"${work}/body.json"
"${gh}" api -X PUT "repos/${repo}/contents/flake.nix" --input "${work}/body.json" --silent

# 4. Start CI on the branch.
log "starting ci.yaml on ${branch}"
"${gh}" workflow run ci.yaml --repo "${repo}" --ref "${branch}"
