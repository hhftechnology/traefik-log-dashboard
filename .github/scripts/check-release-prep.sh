#!/usr/bin/env bash
# Run on a pull request from dev-dashboard into main: works out the version
# the merge will be released as, with the function the dev build and the
# release use (scripts/print-version.mjs, the latest stable tag raised by the
# Conventional Commits since it), and checks that the first section of
# CHANGELOG.md is already that release, so the release notes have their
# section. The release job (scripts/release.mjs) stops without it.
#
# SOURCE is the pull request's head commit; the tags must be fetched
# (fetch-depth: 0).
set -euo pipefail

dir="$(dirname "$0")"
source_rev="${SOURCE:-HEAD}"
next="$(node scripts/print-version.mjs "$source_rev" | jq -r '.version')"
if [[ ! "$next" =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
  echo "Could not work out the version of $source_rev." >&2
  exit 1
fi
want=${next#v}

if ! EXPECTED_TOP_VERSION="$want" "$dir/check-changelog.sh" CHANGELOG.md; then
  echo "This merge will be released as $next. Rename the [Unreleased] section of CHANGELOG.md to '## [$want] - $(date -u +%Y-%m-%d)' on dev-dashboard, open a new empty [Unreleased] above it only once it has entries, and add its compare link." >&2
  exit 1
fi
echo "The merge will be released as $next; CHANGELOG.md has its section."
