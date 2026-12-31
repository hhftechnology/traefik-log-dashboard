#!/usr/bin/env bash
# Writes a handoff skeleton for the current change outside the repository: the
# branch, base and head revisions, the changed paths, the tool versions, the
# last scripts/check.sh summary, and empty sections for the reproduce-first
# output, risks, rollback and reviews.
#
# Usage: scripts/handoff.sh [name]
#
#   CHANGE_EVIDENCE_DIR  required: the directory to write to, outside every
#                        worktree of this repository
#   CHECK_BASE           the base revision (default origin/dev-dashboard)
#
# Writes $CHANGE_EVIDENCE_DIR/<name>.md, where <name> defaults to the branch
# name with each "/" replaced by "-". An existing file is never overwritten.
set -euo pipefail

me="${0##*/}"
[ $# -le 1 ] || { echo "usage: $me [name]" >&2; exit 2; }
base="${CHECK_BASE:-origin/dev-dashboard}"
dir="${CHANGE_EVIDENCE_DIR:-}"
if [ -z "$dir" ]; then
	echo "$me: set CHANGE_EVIDENCE_DIR to a directory outside this repository." >&2
	exit 1
fi

abs_path() { # abs_path <path>: physical absolute path, also for a path that does not exist yet
	local p="$1" rest=''
	[[ $p == /* ]] || p="$PWD/$p"
	while [[ $p == */ && $p != / ]]; do p="${p%/}"; done
	while [ ! -d "$p" ]; do
		case "${p##*/}" in
		.. | .) echo "$me: $1 has a '..' or '.' part in a folder that does not exist yet; use a plain path." >&2; return 1 ;;
		esac
		rest="/${p##*/}$rest"
		p="$(dirname "$p")"
	done
	printf '%s%s\n' "$(cd "$p" && pwd -P)" "$rest"
}

dir="$(abs_path "$dir")"
inside=()
while IFS= read -r wt; do
	[ -d "$wt" ] && inside+=("$(cd "$wt" && pwd -P)")
done < <(git worktree list --porcelain | sed -n 's/^worktree //p')
inside+=("$(cd "$(git rev-parse --git-common-dir)" && pwd -P)")
for wt in ${inside[@]+"${inside[@]}"}; do
	if [[ $dir == "$wt" || $dir == "$wt"/* ]]; then
		echo "$me: CHANGE_EVIDENCE_DIR ($dir) is inside $wt; use a directory outside this repository." >&2
		exit 1
	fi
done

branch="$(git symbolic-ref --quiet --short HEAD || true)"
name="${1:-${branch//\//-}}"
if [ -z "$name" ]; then
	echo "$me: HEAD is not on a branch; pass a name." >&2
	exit 1
fi
if ! [[ $name =~ ^[A-Za-z0-9][A-Za-z0-9._-]*$ ]]; then
	echo "$me: '$name' is not a valid file name: use letters, digits, dots, hyphens and underscores." >&2
	exit 2
fi
file="$dir/$name.md"
if [ -e "$file" ]; then
	echo "$me: $file already exists; it is never overwritten." >&2
	exit 1
fi

head_sha="$(git rev-parse HEAD)"
if base_sha="$(git rev-parse --verify --quiet "$base^{commit}")"; then
	merge_base="$(git merge-base "$base_sha" HEAD || echo 'none')"
	changed="$(git diff --name-only "$base_sha...HEAD" 2>/dev/null || true)"
else
	base_sha="not found (run git fetch origin)"
	merge_base='unknown'
	changed=''
fi

tool() { # tool <label> <command...>: prints "- label: version" from the first output line
	local v
	if command -v "$2" >/dev/null && v="$(grep -m 1 -E '[0-9]+\.[0-9]+' < <("${@:2}" 2>&1))"; then
		echo "- $1: $v"
	else
		echo "- $1: not installed"
	fi
}

summary_file="$(git rev-parse --git-path check-summary.txt)"
content="$(
	echo "# Handoff: ${branch:-$name}"
	echo
	echo "- Branch: ${branch:-detached HEAD}"
	echo "- Base: $base at $base_sha"
	echo "- Merge base: $merge_base"
	echo "- Head: $head_sha"
	echo "- Written: $(date -u +%Y-%m-%dT%H:%M:%SZ)"
	echo
	echo '## Changed paths'
	echo
	if [ -n "$changed" ]; then
		while IFS= read -r path; do printf -- '- %s\n' "$path"; done <<<"$changed"
	else
		echo '- none'
	fi
	echo
	echo '## Tool versions'
	echo
	tool git git --version
	tool go go version
	tool golangci-lint golangci-lint version
	tool govulncheck govulncheck -version
	tool node node --version
	tool pnpm pnpm --version
	tool docker docker --version
	echo
	echo '## Last check summary'
	echo
	echo '```text'
	if [ -f "$summary_file" ]; then cat "$summary_file"; else echo 'No check summary yet: run scripts/check.sh.'; fi
	echo '```'
	for section in 'Reproduce-first output' Risks Rollback Reviews; do
		printf '\n## %s\n\n' "$section"
	done
)"

mkdir -p "$dir"
(set -o noclobber && printf '%s\n' "$content" >"$file")
echo "Wrote $file"
