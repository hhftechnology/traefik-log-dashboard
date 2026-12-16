#!/usr/bin/env bash
# Rejects paths that must stay out of the repository: hidden tool and editor
# folders, upper-case Markdown note files, planning and session folders,
# runtime databases, environment files, and keys, certificates or keystores.
#
# Usage:
#   scripts/guard-paths.sh --staged         paths added or changed in the index
#   scripts/guard-paths.sh --range REV...   paths added or changed by each commit
#                                           that git rev-list REV... lists, for
#                                           example origin/dev-dashboard..HEAD
#   scripts/guard-paths.sh --tree [REV]     every path tracked at REV (default HEAD)
#
# Optional local files, never committed (one extended regular expression per
# line; blank lines and lines starting with # are ignored):
#   $(git rev-parse --git-path info/local-guard-paths)  more paths to reject in every mode
#   $(git rev-parse --git-path info/local-guard-allow)  tracked paths that --tree accepts
#
# Exit status: 0 nothing rejected, 1 paths rejected, 2 usage error.
set -euo pipefail
if ((BASH_VERSINFO[0] < 4 || (BASH_VERSINFO[0] == 4 && BASH_VERSINFO[1] < 3))); then
	echo "${0##*/}: needs bash 4.3 or later (this is $BASH_VERSION)." >&2
	exit 2
fi

# Hidden names that a reviewed change needs. Anything else starting with a dot
# is rejected.
allowed_hidden='^(\.github|\.githooks|\.gitignore|\.gitattributes|\.dockerignore|\.helmignore|\.env\.example|\.editorconfig|\.golangci\.ya?ml|\.npmrc|\.nvmrc|\.prettierrc.*|\.prettierignore)$'
# Upper-case Markdown names that are project documents. QUICK_START_GUIDE.md
# leaves this list when the guide is folded into the README.
allowed_upper_md='^(README|CONTRIBUTING|LICENSE|SECURITY|CODE_OF_CONDUCT|QUICK_START_GUIDE|CHANGELOG)\.md$'
blocked_folder='^(skills|team-session|superpowers|agent-tasks)$'
database='\.(db(-wal|-shm)?|sqlite[^/]*)$'
key_file='\.(jks|keystore|p12|pfx|p8|ppk|mobileprovision|pem|key|crt|cer|der)$'
ssh_key='^id_(rsa|dsa|ecdsa|ed25519)$'

usage() {
	echo "usage: $0 --staged | --range REV... | --tree [REV]" >&2
	exit 2
}

read_patterns() { # read_patterns <file> <array name>: load non-comment lines
	local file="$1" line rc
	local -n into="$2"
	into=()
	[ -f "$file" ] || return 0
	while IFS= read -r line || [ -n "$line" ]; do
		line="${line%$'\r'}"
		[[ $line =~ ^[[:space:]]*(#|$) ]] && continue
		rc=0
		[[ '' =~ $line ]] || rc=$?
		if [ "$rc" -eq 2 ]; then
			echo "guard-paths: '$line' in $file is not a valid extended regular expression; fix that file." >&2
			exit 2
		fi
		into+=("$line")
	done <"$file"
}

local_paths_file="$(git rev-parse --git-path info/local-guard-paths)"
local_allow_file="$(git rev-parse --git-path info/local-guard-allow)"
local_patterns=()
allow_patterns=()
read_patterns "$local_paths_file" local_patterns

matches_any() { # matches_any <path> <pattern...>
	local path="$1" pattern
	shift
	for pattern in "$@"; do
		[[ $path =~ $pattern ]] && return 0
	done
	return 1
}

reason_for() { # reason_for <path>: prints why the path is rejected, or nothing
	local path="$1" rest segment base lower
	base="${path##*/}"
	lower="${base,,}"
	if [[ $base == .env || ($base == .env.* && $base != .env.example) ]]; then
		echo 'environment file'
		return
	fi
	if [[ $lower =~ $database ]]; then
		echo 'runtime database'
		return
	fi
	if [[ $lower =~ $key_file || $lower =~ $ssh_key ]]; then
		echo 'key or keystore'
		return
	fi
	rest="$path"
	while :; do
		segment="${rest%%/*}"
		if [[ $segment == .* && ! $segment =~ $allowed_hidden ]]; then
			echo 'hidden name not on the allowed list in scripts/guard-paths.sh'
			return
		fi
		if [[ $rest == */* && $segment =~ $blocked_folder ]]; then
			echo 'planning, session or skill folder'
			return
		fi
		[[ $rest == */* ]] || break
		rest="${rest#*/}"
	done
	if [[ $base == *.* && ${lower##*.} == md && ${base%%.*} =~ ^[A-Z0-9_-]+$ && ${base%%.*} =~ [A-Z] && ! $base =~ $allowed_upper_md ]]; then
		echo 'upper-case Markdown note file'
		return
	fi
	if [ "${#local_patterns[@]}" -gt 0 ] && matches_any "$path" "${local_patterns[@]}"; then
		echo "listed in $local_paths_file"
		return
	fi
}

declare -A seen=()
rejected=()
# Path lists go through a file so that a failing git command stops the script
# instead of looking like an empty list.
list="$(mktemp)"
trap 'rm -f "$list"' EXIT

check() { # check <path> [label]
	local path="$1" label="${2:-}" reason
	[ -n "${seen[$path]:-}" ] && return 0
	seen[$path]=1
	reason="$(reason_for "$path")"
	[ -n "$reason" ] || return 0
	rejected+=("  ${path//$'\n'/\\n}  ($reason${label:+, $label})")
}

mode="${1:-}"
[ "$#" -eq 0 ] || shift
case "$mode" in
--staged)
	[ "$#" -eq 0 ] || usage
	git diff --cached --name-only -z --diff-filter=ACMRT >"$list"
	while IFS= read -r -d '' path; do
		check "$path"
	done <"$list"
	fix='Unstage each path with: git restore --staged -- <path>
To keep a path out for good, add it to .gitignore or to .git/info/exclude.'
	;;
--range)
	[ "$#" -gt 0 ] || usage
	commits="$(git rev-list "$@")"
	for commit in $commits; do
		short="$(git rev-parse --short "$commit")"
		git diff-tree -r --root --cc --no-commit-id --name-only -z --diff-filter=ACMRT "$commit" >"$list"
		while IFS= read -r -d '' path; do
			check "$path" "added in $short"
		done <"$list"
	done
	fix='Take these paths out of the commits that add them, so that no commit being
pushed contains them, then push again.'
	;;
--tree)
	[ "$#" -le 1 ] || usage
	rev="${1:-HEAD}"
	read_patterns "$local_allow_file" allow_patterns
	git ls-tree -r -z --full-tree --name-only "$rev" >"$list"
	while IFS= read -r -d '' path; do
		if [ "${#allow_patterns[@]}" -gt 0 ] && matches_any "$path" "${allow_patterns[@]}"; then
			continue
		fi
		check "$path"
	done <"$list"
	fix="Stop tracking each path with: git rm --cached -- <path>
If a path has to stay tracked for now, list it in $local_allow_file."
	;;
*)
	usage
	;;
esac

if [ "${#rejected[@]}" -gt 0 ]; then
	echo 'guard-paths: these paths must stay out of the repository:' >&2
	printf '%s\n' "${rejected[@]}" >&2
	printf '%s\n' "$fix" >&2
	exit 1
fi
