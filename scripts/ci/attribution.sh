#!/usr/bin/env bash
# Checks commits and pull request text for credit to a generator and commits
# for who wrote them. CI runs it on every pull request and push; it never
# prints the text it checks, only what is wrong and where.
#
#   scripts/ci/attribution.sh --range A..B
#       each commit that git rev-list A..B lists: its author and committer
#       are an identity in ALLOWED below, and its message has no co-author
#       trailer, no line that credits a generator and no word from
#       ATTRIBUTION_WORDS. The identity of a commit that accepted-commits.txt
#       lists as "identity" is not checked; its message still is.
#   scripts/ci/attribution.sh --text LABEL
#       the text on standard input (a pull request title or description):
#       no co-author trailer, no generator line, no word from
#       ATTRIBUTION_WORDS
#
# The trailer and generator patterns are read from .githooks/commit-msg, so
# the hook and CI reject the same lines. ATTRIBUTION_WORDS is optional: one
# extended regular expression per line, matched without case, set in CI from
# the repository variable of the same name (the counterpart of the hook's
# local info/local-message-patterns file).
#
# Exit status: 0 clean, 1 something rejected, 2 usage error.
set -euo pipefail

# Author identities. A committer may also be GitHub's own, for merges and
# edits made on github.com.
ALLOWED_AUTHORS=$'hhftechnology <discourse@hhf.technology>\nHHF Technology <discourse@hhf.technology>'
GITHUB_COMMITTER='GitHub <noreply@github.com>'

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
hook="$here/../../.githooks/commit-msg"
accepted="${ACCEPTED_COMMITS:-$here/accepted-commits.txt}"

usage() {
	echo "usage: $0 --range A..B | --text LABEL" >&2
	exit 2
}

hook_pattern() { # hook_pattern <name>: the single-quoted value of name= in the hook
	local value
	value="$(sed -n "s/^$1='\\(.*\\)'\$/\\1/p" "$hook")"
	if [ -z "$value" ]; then
		echo "attribution: $1 is missing from $hook." >&2
		exit 2
	fi
	printf '%s' "$value"
}
coauthor_re="$(hook_pattern coauthor_re)"
generator_re="$(hook_pattern generator_re)"

words=''
if [ -n "${ATTRIBUTION_WORDS:-}" ]; then
	words="$(printf '%s\n' "$ATTRIBUTION_WORDS" | tr -d '\r' | grep -Ev '^[[:space:]]*(#|$)' || true)"
fi

# text_problems <text>: prints one reason per rule the text breaks.
text_problems() {
	local text="$1" rc
	grep -Eiq -- "$coauthor_re" <<<"$text" && echo 'has a co-author trailer'
	grep -Eiq -- "$generator_re" <<<"$text" && echo 'has a line that credits a generator'
	if [ -n "$words" ]; then
		rc=0
		grep -Eiq -e "$words" <<<"$text" || rc=$?
		if [ "$rc" -eq 0 ]; then
			echo 'uses a word listed in ATTRIBUTION_WORDS'
		elif [ "$rc" -ne 1 ]; then
			echo 'could not be checked: ATTRIBUTION_WORDS holds an invalid pattern'
		fi
	fi
	return 0
}

[ $# -eq 2 ] || usage
status=0
case "$1" in
--range)
	commits="$(git rev-list "$2")" || exit 2
	for commit in $commits; do
		short="${commit::12}"
		author="$(git log -1 --format='%an <%ae>' "$commit")"
		committer="$(git log -1 --format='%cn <%ce>' "$commit")"
		if grep -Fxq -- "$commit identity" "$accepted"; then
			author="${ALLOWED_AUTHORS%%$'\n'*}"
			committer="$author"
		fi
		if ! grep -Fxq -- "$author" <<<"$ALLOWED_AUTHORS"; then
			echo "commit $short: the author is not an allowed identity." >&2
			status=1
		fi
		if ! grep -Fxq -- "$committer" <<<"$ALLOWED_AUTHORS" && [ "$committer" != "$GITHUB_COMMITTER" ]; then
			echo "commit $short: the committer is not an allowed identity." >&2
			status=1
		fi
		while IFS= read -r problem; do
			[ -n "$problem" ] || continue
			echo "commit $short: the message $problem." >&2
			status=1
		done < <(text_problems "$(git log -1 --format=%B "$commit")")
	done
	;;
--text)
	label="$2"
	while IFS= read -r problem; do
		[ -n "$problem" ] || continue
		echo "$label $problem." >&2
		status=1
	done < <(text_problems "$(cat)")
	;;
*) usage ;;
esac

if [ "$status" -ne 0 ] && [ "$1" = --range ]; then
	echo "Allowed identities: hhftechnology or HHF Technology <discourse@hhf.technology>, and GitHub <noreply@github.com> as committer." >&2
fi
exit "$status"
