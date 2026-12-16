#!/usr/bin/env bash
# Validates CHANGELOG.md: the first section is [Unreleased] or a release,
# release headings read "## [X.Y.Z] - YYYY-MM-DD" with a real date, section
# headings come from the allowed set in order and are never empty, every
# version has a compare link, and no assistant, co-author or commit-hash text
# appears. With EXPECTED_TOP_VERSION set, the first section must be that
# release (the release check on a pull request into main sets it).
#
# History carried over from the old documentation changelog sits below a line
# starting "<!-- carried-over-history" and keeps its original layout, so only
# the attribution check reads past that line.
set -euo pipefail

CHANGELOG="${1:-CHANGELOG.md}"
EXPECTED_TOP_VERSION="${EXPECTED_TOP_VERSION:-}"
fail=0

err() { printf 'check-changelog: %s\n' "$1" >&2; fail=1; }

[ -f "$CHANGELOG" ] || { err "$CHANGELOG not found"; exit 1; }

FULL="$CHANGELOG"
CHANGELOG="$(mktemp)"
trap 'rm -f "$CHANGELOG"' EXIT
awk '/^<!-- carried-over-history/ { exit } { print }' "$FULL" > "$CHANGELOG"

# --- first section -----------------------------------------------------------
top="$(grep -m1 -E '^## \[' "$CHANGELOG" | sed -E 's/^## \[([^]]+)\].*/\1/' || true)"
if [ -z "$top" ]; then
	err "no section of the form '## [Unreleased]' or '## [X.Y.Z] - YYYY-MM-DD' found"
elif [ -n "$EXPECTED_TOP_VERSION" ] && [ "$top" != "$EXPECTED_TOP_VERSION" ]; then
	err "the first section is '[$top]', expected '[$EXPECTED_TOP_VERSION] - YYYY-MM-DD' for this release"
fi
if [ "$(grep -c '^## \[Unreleased\]' "$CHANGELOG" || true)" -gt 1 ]; then
	err "more than one [Unreleased] section"
fi
if grep -n '^## \[Unreleased\]' "$CHANGELOG" | grep -qv '^[0-9]*:## \[Unreleased\]$'; then
	err "the [Unreleased] heading carries text after it"
fi
first_line="$(grep -n -m1 -E '^## \[' "$CHANGELOG" | cut -d: -f1 || true)"
unreleased_line="$(grep -n -m1 '^## \[Unreleased\]' "$CHANGELOG" | cut -d: -f1 || true)"
if [ -n "$unreleased_line" ] && [ "$unreleased_line" != "$first_line" ]; then
	err "[Unreleased] must be the first section"
fi

# --- release heading shape and ISO dates ------------------------------------
while IFS= read -r heading; do
	if ! printf '%s' "$heading" | grep -qE '^## \[[0-9]+\.[0-9]+\.[0-9]+\] - [0-9]{4}-[0-9]{2}-[0-9]{2}$'; then
		err "release heading is not '## [X.Y.Z] - YYYY-MM-DD': $heading"
		continue
	fi
	date_part="${heading##* - }"
	if ! date -u -d "$date_part" '+%Y-%m-%d' >/dev/null 2>&1; then
		err "not a real calendar date: $date_part"
	fi
done < <(grep -E '^## \[' "$CHANGELOG" | grep -v '^## \[Unreleased\]$' || true)

# --- allowed section headings, in order, never empty ------------------------
allowed='Added Changed Deprecated Removed Fixed Security Migration Notes'
rank_of() {
	local want="$1" i=0 a
	for a in $allowed; do i=$((i+1)); [ "$a" = "$want" ] && { printf '%s' "$i"; return 0; }; done
	printf '0'
}

order=0
prev_heading=''
while IFS=: read -r lineno line; do
	case "$line" in
	'## ['*)
		order=0
		prev_heading=''
		continue
		;;
	esac

	name="${line##*# }"
	if ! printf '%s\n' $allowed | grep -qx "$name"; then
		err "line $lineno: '$name' is not an allowed section (allowed: $allowed)"
		continue
	fi

	rank="$(rank_of "$name")"
	if [ -n "$prev_heading" ] && [ "$rank" -le "$order" ]; then
		err "line $lineno: section '$name' is out of order (after '$prev_heading')"
	fi
	order="$rank"
	prev_heading="$name"

	body="$(awk -v start="$lineno" 'NR>start { if ($0 ~ /^#/) exit; if (length($0)) print }' "$CHANGELOG")"
	[ -n "$body" ] || err "line $lineno: section '$name' is empty"
done < <(grep -nE '^(### |## \[)' "$CHANGELOG" || true)

# --- every section has a compare link ----------------------------------------
while IFS= read -r version; do
	grep -qE "^\[$version\]: https://github.com/" "$CHANGELOG" \
		|| err "[$version] has no compare link definition"
done < <(grep -E '^## \[' "$CHANGELOG" | sed -E 's/^## \[([^]]+)\].*/\1/' || true)

# --- no assistant or co-author strings --------------------------------------
pattern='co-authored-by|generated with|claude|copilot|chatgpt|cursor|openai|anthropic'
if grep -inE "$pattern" "$FULL" >/dev/null; then
	err "assistant or co-author string found:"
	grep -inE "$pattern" "$FULL" >&2
fi

# --- no commit hashes, no filler --------------------------------------------
# A commit hash is a hex-only run of 7+ characters that contains a digit; the
# digit requirement keeps ordinary words such as "effaced" from matching.
if grep -noE '\b[0-9a-f]{7,40}\b' "$CHANGELOG" | grep -E ':[0-9a-f]*[0-9][0-9a-f]*$' >/dev/null; then
	err "entry looks like it contains a commit hash:"
	grep -noE '\b[0-9a-f]{7,40}\b' "$CHANGELOG" | grep -E ':[0-9a-f]*[0-9][0-9a-f]*$' >&2
fi
if grep -inE 'various (fixes|changes|improvements)|misc(ellaneous)? fixes' "$CHANGELOG" >/dev/null; then
	err "non-specific entry ('various fixes' and similar are not allowed)"
fi

if [ "$fail" -eq 0 ]; then
	printf 'check-changelog: %s is valid (first section [%s])\n' "$FULL" "$top"
fi
exit "$fail"
