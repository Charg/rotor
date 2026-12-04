#!/usr/bin/env bash
# Start ci.yaml on release-please's release PR branch:
#
#   hack/ci-dispatch.sh <branch>
#
# release-please.yml runs release-please with the job's GITHUB_TOKEN, and pushes made with it
# trigger no workflows, so the release PR would never get its required `ci` check. A
# workflow_dispatch is the one event GITHUB_TOKEN may start; its checks land on the branch head.
# Only release-please branches (release-please--...) are accepted. Needs gh and GH_TOKEN.

# shellcheck source=hack/tools.sh
source "$(dirname "${BASH_SOURCE[0]}")/tools.sh"

branch="${1:-}"
{ [ -n "${branch}" ] && (($# == 1)); } || die "usage: $0 <branch>"
if ! [[ "${branch}" =~ ^release-please--[A-Za-z0-9._/-]+$ ]] || [[ "${branch}" == *..* ]]; then
  die "branch '${branch}': want a release-please--... branch"
fi

require_tools gh

log "starting ci.yaml on ${branch}"
gh workflow run ci.yaml --ref "${branch}"
