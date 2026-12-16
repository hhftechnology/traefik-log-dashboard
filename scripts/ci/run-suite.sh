#!/usr/bin/env bash
# Runs one required check suite, or reports it as pending.
#
#   scripts/ci/run-suite.sh web:<script>   runs pnpm run <script> in dashboard/
#   scripts/ci/run-suite.sh contract        runs scripts/ci/contract.sh
#
# A suite that does not exist yet passes only when scripts/ci/pending-suites.txt
# lists it; the warning names the packet that delivers it. Any other missing
# suite fails. Before web:test:e2e, the Playwright browser is installed and
# Playwright must be 1.64.1 or later.
set -euo pipefail

suite=${1:?usage: run-suite.sh SUITE}
root=$(git rev-parse --show-toplevel)
pending_file="$root/scripts/ci/pending-suites.txt"
playwright_floor=1.64.1

pending() {
  local owner
  owner=$(awk -v s="$suite" '$1 == s { print $2 }' "$pending_file")
  if [ -z "$owner" ]; then
    echo "::error::Required suite $suite does not exist and is not listed in scripts/ci/pending-suites.txt."
    exit 1
  fi
  echo "::warning::Required suite $suite does not exist yet; $owner delivers it. It is listed in scripts/ci/pending-suites.txt."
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
    if [ "$script" = test:e2e ]; then
      pnpm exec playwright install --with-deps chromium
      have=$(pnpm exec playwright --version | awk '{ print $2 }')
      if [ "$(printf '%s\n%s\n' "$playwright_floor" "$have" | sort -V | head -1)" != "$playwright_floor" ]; then
        echo "::error::Playwright $have is below the floor $playwright_floor."
        exit 1
      fi
    fi
    pnpm run "$script"
    ;;
  contract)
    if [ ! -f "$root/scripts/ci/contract.sh" ]; then
      pending
      exit 0
    fi
    bash "$root/scripts/ci/contract.sh"
    ;;
  *)
    echo "run-suite: unknown suite $suite" >&2
    exit 2
    ;;
esac
