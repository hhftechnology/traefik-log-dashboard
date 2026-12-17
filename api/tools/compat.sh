#!/usr/bin/env bash
# Fails when api/openapi.yaml breaks clients of the contract it is compared
# with.
#
# Base: the newest stable v4 release tag (vX.Y.Z with major 4, no pre-release
# part) when one exists; before the first one, the merge-base of HEAD and
# COMPAT_BASE (default origin/dev-dashboard). The base contract is read from
# git (the whole api/ directory, so the event schemas it references come
# with it); the head is the working tree. When the merge-base is HEAD itself,
# as on a push to dev-dashboard, there is nothing to compare and the check
# passes.
#
# The comparison is oasdiff breaking --fail-on ERR. Changes of level WARN are
# printed and do not fail. A breaking change (level ERR):
#   - after v4.0.0 always fails: v1 changes within 4.x are additive only;
#   - before v4.0.0 fails unless an api-breaking note gives a reason
#     (decision B5): a line "api-breaking: <reason>" in the pull request
#     description (CI passes it in PR_BODY) or, for a local run,
#     API_BREAKING_NOTE="<reason>". CI reads the description when the checks
#     run, so after editing it, re-run the checks.
#
# Usage: api/tools/compat.sh
# Environment: COMPAT_BASE, PR_BODY, API_BREAKING_NOTE (see above).
# Needs git, GNU tar and oasdiff 1.45.0 or later on the PATH (CI builds the
# pinned version with scripts/ci/install-go-tool.sh).
# Exit status: 0 compatible or allowed, 1 breaking, 2 setup error.
set -euo pipefail

oasdiff_floor=1.45.0

setup_error() {
	echo "compat: $*" >&2
	exit 2
}
version_ge() { [ "$(printf '%s\n%s\n' "$2" "$1" | sort -V | head -n 1)" = "$2" ]; }

command -v oasdiff >/dev/null || setup_error "oasdiff not found: install oasdiff $oasdiff_floor or later (go install github.com/oasdiff/oasdiff@v$oasdiff_floor)"
have="$(oasdiff --version 2>/dev/null | sed -nE 's/.*version v?([0-9][0-9.]*).*/\1/p' | head -n 1)"
version_ge "${have:-0}" "$oasdiff_floor" || setup_error "oasdiff ${have:-of unknown version} is below the floor $oasdiff_floor"

root="$(git rev-parse --show-toplevel)"
cd "$root"
[ -f api/openapi.yaml ] || setup_error "api/openapi.yaml not found"

stable="$(git tag --list 'v4.*' | grep -E '^v4\.[0-9]+\.[0-9]+$' | sort -V | tail -n 1 || true)"
if [ -n "$stable" ]; then
	base="$stable"
	released=yes
	echo "Comparing api/openapi.yaml with release $stable"
else
	released=no
	ref="${COMPAT_BASE:-origin/dev-dashboard}"
	git rev-parse --verify --quiet "$ref^{commit}" >/dev/null || setup_error "base $ref not found: fetch it or set COMPAT_BASE"
	base="$(git merge-base HEAD "$ref")" || setup_error "HEAD and $ref share no history"
	if [ "$base" = "$(git rev-parse HEAD)" ] && [ -z "$(git status --porcelain --untracked-files=no -- api)" ]; then
		echo "HEAD is on $ref: no contract change to compare."
		exit 0
	fi
	echo "Comparing api/openapi.yaml with the merge-base of HEAD and $ref ($(git rev-parse --short "$base"))"
fi

if ! git cat-file -e "$base:api/openapi.yaml" 2>/dev/null; then
	echo "The base has no api/openapi.yaml: nothing to compare."
	exit 0
fi
work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
git archive "$base" api | tar -x -C "$work"

set +e
oasdiff breaking --fail-on ERR --format text --color never "$work/api/openapi.yaml" api/openapi.yaml
status=$?
set -e
case "$status" in
0)
	echo "No breaking change."
	exit 0
	;;
1) ;;
*) setup_error "oasdiff could not compare the contracts (exit $status)" ;;
esac

if [ "$released" = yes ]; then
	echo "compat: breaking change after $stable; within 4.x the contract changes additively only." >&2
	exit 1
fi

# The note's reason, with only plain characters kept, so a description cannot
# write workflow commands into the log.
note="${API_BREAKING_NOTE:-}"
if [ -z "$note" ] && [ -n "${PR_BODY:-}" ]; then
	note="$(printf '%s\n' "$PR_BODY" | tr -d '\r' | sed -nE 's/^[[:space:]]*api-breaking:[[:space:]]*(.*)$/\1/Ip' | head -n 1)"
fi
note="$(printf '%s' "$note" | tr -cd 'A-Za-z0-9 .,;:()/_#-' | cut -c 1-200)"
note="${note#"${note%%[![:space:]]*}"}"
if [ -n "$note" ]; then
	echo "Breaking change allowed before v4.0.0 by the api-breaking note: $note"
	exit 0
fi
echo "compat: breaking change. Before v4.0.0 it needs a line 'api-breaking: <reason>' in the pull request description (then re-run the checks), or API_BREAKING_NOTE for a local run." >&2
exit 1
