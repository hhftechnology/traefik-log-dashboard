#!/usr/bin/env bash
# Starts a change in its own git worktree next to this clone.
#
# Usage: scripts/new-change.sh <name> [--branch-prefix <prefix>] [--base <ref>]
#
#   <name>             letters, digits, dots and hyphens, for example fix-log-sort
#   --branch-prefix    branch name prefix (default change/)
#   --base             revision to start from (default origin/dev-dashboard)
#
# Creates ../<clone folder>-<name> on branch <prefix><name> from the base after
# fetching origin, and turns on the hooks in .githooks for the whole clone
# (core.hooksPath is shared by every worktree).
#
# Optional environment:
#   CHANGE_GIT_NAME    sets user.name for the new worktree only when set
#   CHANGE_GIT_EMAIL   sets user.email for the new worktree only when set
#                      (either one turns on extensions.worktreeConfig)
#   CHANGE_POST_CREATE an executable run with the new worktree's path as its
#                      only argument, for local setup steps
set -euo pipefail

usage() {
	echo "usage: ${0##*/} <name> [--branch-prefix <prefix>] [--base <ref>]" >&2
	exit 2
}

name=''
prefix='change/'
base='origin/dev-dashboard'
while [ $# -gt 0 ]; do
	case "$1" in
	--branch-prefix) [ $# -ge 2 ] || usage; prefix="$2"; shift 2 ;;
	--base) [ $# -ge 2 ] || usage; base="$2"; shift 2 ;;
	-h | --help) usage ;;
	-*) echo "${0##*/}: unknown option $1" >&2; usage ;;
	*) [ -z "$name" ] || usage; name="$1"; shift ;;
	esac
done
[ -n "$name" ] || usage

# A name becomes part of a folder and a branch, so it stays a plain word.
if ! [[ $name =~ ^[A-Za-z0-9][A-Za-z0-9.-]*$ ]] || [[ $name == *..* || $name == *. || $name == *.lock ]]; then
	echo "${0##*/}: '$name' is not a valid change name: use letters, digits, dots and hyphens, starting with a letter or digit." >&2
	exit 2
fi
branch="$prefix$name"
if ! git check-ref-format --branch "$branch" >/dev/null 2>&1; then
	echo "${0##*/}: '$branch' is not a valid branch name; check --branch-prefix." >&2
	exit 2
fi

top="$(git rev-parse --show-toplevel)"
# Worktrees go next to the main clone, also when this runs inside a worktree.
main="$(cd "$(git rev-parse --git-common-dir)/.." && pwd)"
worktree="$(dirname "$main")/$(basename "$main")-$name"
if [ -e "$worktree" ]; then
	echo "${0##*/}: $worktree already exists." >&2
	exit 1
fi
if git -C "$top" show-ref --verify --quiet "refs/heads/$branch"; then
	echo "${0##*/}: branch $branch already exists." >&2
	exit 1
fi

git -C "$top" fetch --quiet origin || {
	echo "${0##*/}: could not fetch origin; check the remote and the network, or pass --base <local ref>." >&2
	exit 1
}
git -C "$top" rev-parse --verify --quiet "$base^{commit}" >/dev/null || {
	echo "${0##*/}: base $base not found after fetching origin." >&2
	exit 1
}
git -C "$top" worktree add --quiet -b "$branch" "$worktree" "$base"
git -C "$worktree" config core.hooksPath .githooks
# The identity goes in this worktree's own config, so other worktrees and the
# main clone keep theirs.
if [ -n "${CHANGE_GIT_NAME:-}${CHANGE_GIT_EMAIL:-}" ]; then
	git -C "$top" config extensions.worktreeConfig true
	[ -z "${CHANGE_GIT_NAME:-}" ] || git -C "$worktree" config --worktree user.name "$CHANGE_GIT_NAME"
	[ -z "${CHANGE_GIT_EMAIL:-}" ] || git -C "$worktree" config --worktree user.email "$CHANGE_GIT_EMAIL"
fi

if [ -n "${CHANGE_POST_CREATE:-}" ]; then
	if [ -f "$CHANGE_POST_CREATE" ] && [ -x "$CHANGE_POST_CREATE" ]; then
		"$CHANGE_POST_CREATE" "$worktree"
	else
		echo "${0##*/}: CHANGE_POST_CREATE ($CHANGE_POST_CREATE) is not an executable file; skipped it." >&2
	fi
fi

echo "Created $worktree on branch $branch from $base ($(git -C "$worktree" rev-parse --short HEAD))."
echo "Next: cd $worktree, make the change, then run scripts/check.sh."
