#!/usr/bin/env bash
# Tests the herdr-app mod (mod/rotor) with node, on a stand-in for the app (mod/test/host.js).
#
#   hack/mod-test.sh

# shellcheck source=hack/tools.sh
source "$(dirname "${BASH_SOURCE[0]}")/tools.sh"

require_tools node
cd "${REPO_ROOT}"
node --test mod/test/*.test.mjs
