#!/usr/bin/env bash
# Runs one required check suite, or reports it as pending.
#
#   scripts/ci/run-suite.sh web:<script>   runs pnpm run <script> in dashboard/
#   scripts/ci/run-suite.sh contract:lint   runs api/tools/lint.sh
#   scripts/ci/run-suite.sh contract:check  runs scripts/check-contract.sh
#   scripts/ci/run-suite.sh contract:events runs the stream fixture tests
#   scripts/ci/run-suite.sh contract:compat runs api/tools/compat.sh (PR_BODY
#                                           carries the api-breaking note)
#   scripts/ci/run-suite.sh contract:routes runs api/tools/check-route-map.sh
#   scripts/ci/run-suite.sh contract:legacy-routes
#                                           runs api/tools/check-legacy-routes.sh
#   scripts/ci/run-suite.sh contract:artifact DIR
#                                           runs scripts/build-contract.sh DIR
#
# A suite that does not exist yet passes only when scripts/check-pending.txt
# lists it (the same list scripts/check.sh reads); the warning names the change
# that delivers it. Any other missing suite fails. Before web:test:components,
# web:test:e2e and web:test:perf, Playwright's Chromium and its system
# libraries are installed (component tests run in it; end-to-end and
# performance tests run in the runner's installed Chrome) and Playwright must
# be 1.64.1 or later.
set -euo pipefail

suite=${1:?usage: run-suite.sh SUITE}
root=$(git rev-parse --show-toplevel)
pending_file="$root/scripts/check-pending.txt"
playwright_floor=1.64.1

pending() {
  local owner
  owner=$(awk -F'|' -v s="$suite" '
    /^[[:space:]]*#/ { next }
    { name = $1; gsub(/^[[:space:]]+|[[:space:]]+$/, "", name) }
    name == s { o = $2; gsub(/^[[:space:]]+|[[:space:]]+$/, "", o); print o; exit }
  ' "$pending_file")
  if [ -z "$owner" ]; then
    echo "::error::Required suite $suite does not exist and is not listed in scripts/check-pending.txt."
    exit 1
  fi
  echo "::warning::Required suite $suite does not exist yet; $owner delivers it. It is listed in scripts/check-pending.txt."
}

case "$suite" in
  web:*)
    script=${suite#web:}
    cd "$root/dashboard"
    defined=$(jq -r --arg s "$script" '.scripts[$s] // empty' package.json)
    if [ -z "$defined" ]; then
      pending
      exit 0
    fi
    if [ "$script" = test:components ] || [ "$script" = test:e2e ] || [ "$script" = test:perf ]; then
      pnpm exec playwright install --with-deps chromium
      have=$(pnpm exec playwright --version | awk '{ print $2 }')
      if [ "$(printf '%s\n%s\n' "$playwright_floor" "$have" | sort -V | head -1)" != "$playwright_floor" ]; then
        echo "::error::Playwright $have is below the floor $playwright_floor."
        exit 1
      fi
    fi
    pnpm run "$script"
    ;;
  contract:lint)
    "$root/api/tools/lint.sh"
    ;;
  contract:events)
    cd "$root/api/tools/validate"
    go test -count=1 ./...
    ;;
  contract:check)
    if [ ! -x "$root/scripts/check-contract.sh" ]; then
      pending
      exit 0
    fi
    "$root/scripts/check-contract.sh"
    ;;
  contract:compat)
    "$root/api/tools/compat.sh"
    ;;
  contract:routes)
    "$root/api/tools/check-route-map.sh"
    ;;
  contract:legacy-routes)
    "$root/api/tools/check-legacy-routes.sh"
    ;;
  contract:artifact)
    "$root/scripts/build-contract.sh" "${2:?usage: run-suite.sh contract:artifact DIR}"
    ;;
  *)
    echo "run-suite: unknown suite $suite" >&2
    exit 2
    ;;
esac
