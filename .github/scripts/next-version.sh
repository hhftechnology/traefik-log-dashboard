#!/usr/bin/env bash
# Tags SHA with the next vX.Y.Z and starts the image build on the new tag.
#
# The next number is the highest existing vX.Y.Z tag raised by BUMP (major,
# minor or patch); without BUMP, by a release:major, release:minor or
# release:patch label in LABELS (a JSON list); otherwise by a minor step. The
# version in dashboard/package.json is a floor: when it is higher than that,
# it is used as it stands, which is how a new major release such as 4.0.0
# starts.
#
# With DRY_RUN=true it only prints the number. SOURCE_FILE and TAGS (one tag a
# line, read instead of git tag) let the tests run it without a repository.
set -euo pipefail

semver='^v?(0|[1-9][0-9]{0,8})\.(0|[1-9][0-9]{0,8})\.(0|[1-9][0-9]{0,8})$'
source_file=${SOURCE_FILE:-dashboard/package.json}

tags() {
  if [[ -n "${TAGS+set}" ]]; then printf '%s\n' "$TAGS"; else git tag --list 'v*'; fi
}

if [[ -z "${TAGS+set}" && -n "${SHA:-}" ]]; then
  existing=$(git tag --points-at "$SHA" | grep -E "$semver" | sort -V | tail -1 || true)
  if [[ -n "$existing" ]]; then
    echo "$SHA is already released as $existing."
    exit 0
  fi
fi

bump=${BUMP:-}
if [[ -z "$bump" ]]; then
  bump=minor
  for level in major minor patch; do
    if jq -e --arg l "release:$level" 'index($l) != null' <<<"${LABELS:-[]}" >/dev/null 2>&1; then
      bump=$level
      break
    fi
  done
fi

latest=$(tags | grep -E "$semver" | grep '^v' | sort -V | tail -1 || true)
latest=${latest:-v0.0.0}
[[ "$latest" =~ $semver ]]
major=${BASH_REMATCH[1]} minor=${BASH_REMATCH[2]} patch=${BASH_REMATCH[3]}
case "$bump" in
  major) next="v$((major + 1)).0.0" ;;
  minor) next="v$major.$((minor + 1)).0" ;;
  patch) next="v$major.$minor.$((patch + 1))" ;;
  *) echo "Unknown bump: $bump" >&2; exit 1 ;;
esac

declared=$(jq -r '.version // empty' "$source_file")
if [[ ! "$declared" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
  echo "No X.Y.Z version found in $source_file." >&2
  exit 1
fi
if [[ "$(printf '%s\n%s\n' "${latest#v}" "$declared" | sort -V | tail -1)" == "$declared" && "${latest#v}" != "$declared" ]]; then
  next="v$declared"
  reason="the source declares $declared, higher than $latest"
else
  reason="$bump step from $latest"
fi

echo "Next release: $next ($reason)."
if [[ "${DRY_RUN:-false}" == true ]]; then
  echo "$next"
  exit 0
fi

# The build refuses a tag the dashboard does not already carry, so nothing is
# tagged unless package.json and the changelog both name the new version.
if [[ "v$declared" != "$next" ]]; then
  echo "$source_file says $declared but the next release is $next; nothing is tagged." >&2
  exit 1
fi
if ! grep -qE "^## \[${next#v}\] - " "${CHANGELOG:-CHANGELOG.md}"; then
  echo "${CHANGELOG:-CHANGELOG.md} has no section for ${next#v}; nothing is tagged." >&2
  exit 1
fi

gh api "repos/$GITHUB_REPOSITORY/git/refs" -f ref="refs/tags/$next" -f sha="$SHA" >/dev/null
gh api -X POST "repos/$GITHUB_REPOSITORY/actions/workflows/build-and-publish.yml/dispatches" -f ref="$next"
echo "Tagged $SHA as $next ($reason) and started the image build on it. The release appears once the images are published." >> "$GITHUB_STEP_SUMMARY"
