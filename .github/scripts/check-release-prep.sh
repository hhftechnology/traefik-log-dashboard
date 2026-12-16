#!/usr/bin/env bash
# Run on a pull request into main from a dev-* branch: works out the version
# the merge will be tagged with (labels in LABELS, a JSON list) and checks
# that dashboard/package.json and the first CHANGELOG.md section already say
# it, so the tag, the dashboard's own version and the changelog agree.
set -euo pipefail

dir="$(dirname "$0")"
next=$(DRY_RUN=true LABELS="${LABELS:-[]}" "$dir/next-version.sh" | tail -1)
want=${next#v}
fail=0

declared=$(jq -r '.version' dashboard/package.json)
if [[ "$declared" != "$want" ]]; then
  echo "This merge will be released as $next, but dashboard/package.json says $declared." >&2
  echo "Set its version to $want, or add a release:major or release:patch label if $next is not the release you meant." >&2
  fail=1
fi

if ! EXPECTED_TOP_VERSION="$want" "$dir/check-changelog.sh" CHANGELOG.md; then
  echo "Rename the [Unreleased] section of CHANGELOG.md to '## [$want] - $(date -u +%Y-%m-%d)', open a new empty [Unreleased] above it only once it has entries, and add its compare link." >&2
  fail=1
fi

[[ "$fail" -eq 0 ]] && echo "The merge will be released as $next; package.json and CHANGELOG.md agree."
exit "$fail"
