#!/usr/bin/env bash
# Moves the floating dev-dashboard tag of each image to the candidate that
# this run built, on Docker Hub and on GHCR, and checks that each tag then
# resolves to that candidate's index digest.
#
#   publish-dev.sh DIGEST_DIR
#
# DIGEST_DIR holds agent.digest and dashboard.digest, each one line:
# "<component> sha256:<64 hex> vX.Y.Z", as the candidate job wrote them.
# Every file is checked before anything moves. Nothing moves unless the
# dev-dashboard branch still points at GITHUB_SHA, so a newer push is never
# overtaken by an older run. The agent moves first and the dashboard last.
# Each registry only re-tags an index it already holds; nothing is copied
# between registries.
#
# Needs GITHUB_REPOSITORY, GITHUB_SHA and GH_TOKEN, gh, docker buildx and jq,
# and both registry logins. DEV_BRANCH and DEV_TAG name another branch and
# tag (used by the tests). Exit 0 done, 1 refused or failed, 2 usage error.
set -euo pipefail

if [[ $# -ne 1 || ! -d "$1" ]]; then
  echo "Usage: publish-dev.sh DIGEST_DIR" >&2
  exit 2
fi
: "${GITHUB_REPOSITORY:?GITHUB_REPOSITORY is not set}"
: "${GITHUB_SHA:?GITHUB_SHA is not set}"

dir=$1
branch=${DEV_BRANCH:-dev-dashboard}
alias=${DEV_TAG:-dev-dashboard}
owner=hhftechnology
registries=(docker.io ghcr.io)
components=(agent dashboard)
declare -A images=([agent]=traefik-log-dashboard-agent [dashboard]=traefik-log-dashboard)
declare -A digests=()

fail() {
  echo "::error::$1" >&2
  exit 1
}

for component in "${components[@]}"; do
  file="$dir/$component.digest"
  [[ -f "$file" ]] || fail "No digest file for $component in $dir."
  [[ "$(wc -l < "$file")" -eq 1 ]] || fail "$file must hold exactly one line."
  read -r name digest version extra < "$file" || true
  [[ "$name" == "$component" ]] || fail "$file names $name, not $component."
  [[ "$digest" =~ ^sha256:[a-f0-9]{64}$ ]] || fail "$file holds no valid index digest."
  [[ "$version" =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]] || fail "$file holds no valid version."
  [[ -z "$extra" ]] || fail "$file has more than three fields."
  digests[$component]=$digest
done

head=$(gh api "repos/$GITHUB_REPOSITORY/git/ref/heads/$branch" --jq .object.sha)
if [[ "$head" != "$GITHUB_SHA" ]]; then
  fail "$branch moved to $head while this run built $GITHUB_SHA; the $alias tags stay where they are."
fi

for component in "${components[@]}"; do
  digest=${digests[$component]}
  for registry in "${registries[@]}"; do
    repo="$registry/$owner/${images[$component]}"
    docker buildx imagetools create -t "$repo:$alias" "$repo@$digest"
    got=$(docker buildx imagetools inspect "$repo:$alias" --format '{{json .Manifest}}' | jq -r .digest)
    [[ "$got" == "$digest" ]] || fail "$repo:$alias resolves to $got, not $digest."
    echo "$repo:$alias -> $digest"
  done
done
