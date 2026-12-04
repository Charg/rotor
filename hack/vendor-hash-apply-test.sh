#!/usr/bin/env bash
# Tests for hack/vendor-hash-apply.sh against the fixtures in hack/testdata/vendor-hash-apply/ and
# a fake gh that serves a branch head and a flake.nix and records every write. Run by `just test`.

# shellcheck source=hack/tools.sh
source "$(dirname "${BASH_SOURCE[0]}")/tools.sh"

require_tools jq base64

cd "${REPO_ROOT}"
data=hack/testdata/vendor-hash-apply
apply=hack/vendor-hash-apply.sh
head_sha=0123456789abcdef0123456789abcdef01234567
new_hash=sha256-BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBB=

tmp="$(mktemp -d)"
trap 'rm -rf "${tmp}"' EXIT

# The fake gh: renovate/go-modules is at ${head_sha}, other branches don't exist; flake.nix is
# $FAKE_FLAKE; writes (PUT, workflow run) are appended to $FAKE_LOG.
cat >"${tmp}/gh" <<FAKE
#!/usr/bin/env bash
set -euo pipefail
case "\$*" in
  "api repos/Charg/rotor/branches/renovate/go-modules --jq .commit.sha") echo ${head_sha} ;;
  "api repos/Charg/rotor/branches/"*) echo "gh: Not Found (HTTP 404)" >&2; exit 1 ;;
  "api repos/Charg/rotor/contents/flake.nix?ref=${head_sha}")
    jq -n --arg c "\$(base64 -w0 "\${FAKE_FLAKE}")" '{sha: "blobsha", content: \$c}' ;;
  "api -X PUT repos/Charg/rotor/contents/flake.nix --input "*" --silent")
    { echo "PUT"; jq -c '.content |= (@base64d | split("\n") | map(select(test("vendorHash"))))' "\$6"; } >>"\${FAKE_LOG}" ;;
  "workflow run ci.yaml --repo Charg/rotor --ref "*) echo "\$*" >>"\${FAKE_LOG}" ;;
  *) echo "fake gh: unexpected call: \$*" >&2; exit 2 ;;
esac
FAKE
chmod +x "${tmp}/gh"

export GH="${tmp}/gh" GITHUB_REPOSITORY=Charg/rotor FAKE_LOG="${tmp}/log"
failures=0

# run <name> <want-exit: 0|fail> <want-stdout> <flake fixture> <apply args...>
run() {
  local name="$1" want="$2" want_out="$3" flake="$4" out rc=0
  shift 4
  : >"${FAKE_LOG}"
  out="$(FAKE_FLAKE="${data}/${flake}" "${apply}" "$@" 2>"${tmp}/stderr")" || rc=$?
  local ok=true
  if [ "${want}" = 0 ] && [ "${rc}" != 0 ]; then ok=false; fi
  if [ "${want}" = fail ] && [ "${rc}" = 0 ]; then ok=false; fi
  [ "${out}" = "${want_out}" ] || ok=false
  if [ "${want}" = fail ] || [ "${1}" = --dry-run ]; then
    [ ! -s "${FAKE_LOG}" ] || ok=false
  fi
  if "${ok}"; then
    printf 'ok   %s\n' "${name}"
  else
    printf 'FAIL %s: exit %s, stdout %q, stderr:\n' "${name}" "${rc}" "${out}"
    sed 's/^/       /' "${tmp}/stderr"
    printf '     writes:\n'
    sed 's/^/       /' "${FAKE_LOG}"
    failures=$((failures + 1))
  fi
}

line="      vendorHash = \"${new_hash}\";"
run "dry run prints the new line" 0 "${line}" flake-one.nix.txt --dry-run "${data}/valid.json"
run "invalid hash" fail "" flake-one.nix.txt --dry-run "${data}/bad-hash.json"
run "hash with a newline" fail "" flake-one.nix.txt --dry-run "${data}/bad-hash-newline.json"
run "branch not under renovate/" fail "" flake-one.nix.txt --dry-run "${data}/bad-branch.json"
run "branch with .." fail "" flake-one.nix.txt --dry-run "${data}/bad-branch-dots.json"
run "branch not in the repository" fail "" flake-one.nix.txt --dry-run "${data}/missing-branch.json"
run "malformed head_sha" fail "" flake-one.nix.txt --dry-run "${data}/bad-sha.json"
run "missing field" fail "" flake-one.nix.txt --dry-run "${data}/missing-field.json"
run "no vendorHash line" fail "" flake-none.nix.txt --dry-run "${data}/valid.json"
run "two vendorHash lines" fail "" flake-two.nix.txt --dry-run "${data}/valid.json"
run "branch moved" 0 "" flake-one.nix.txt --dry-run "${data}/moved.json"
run "branch moved, no write" 0 "" flake-one.nix.txt "${data}/moved.json"
run "invalid hash, no write" fail "" flake-one.nix.txt "${data}/bad-hash.json"

# A real run writes the new line and starts CI.
run "apply" 0 "" flake-one.nix.txt "${data}/valid.json"
want="PUT
$(jq -cn --arg line "${line}" \
  '{message: "fix(deps): update vendorHash", content: [$line], sha: "blobsha", branch: "renovate/go-modules"}')
workflow run ci.yaml --repo Charg/rotor --ref renovate/go-modules"
if [ "$(cat "${FAKE_LOG}")" = "${want}" ]; then
  printf 'ok   apply writes the vendorHash and starts CI\n'
else
  printf 'FAIL apply writes the vendorHash and starts CI, got:\n%s\n' "$(cat "${FAKE_LOG}")"
  failures=$((failures + 1))
fi

((failures == 0)) || die "${failures} vendor-hash-apply test(s) failed"
