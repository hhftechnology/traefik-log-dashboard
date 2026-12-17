#!/usr/bin/env bash
# Applies, reads back or checks the rulesets in .github/rulesets/.
# Only the repository owner runs this, with their own gh login. CI never does.
#
#   scripts/ci/apply-rulesets.sh                  show what --apply would do (reads only)
#   scripts/ci/apply-rulesets.sh --apply          create each ruleset, or update the one with the same name
#   scripts/ci/apply-rulesets.sh --readback       compare the live rulesets with the files (reads only)
#   scripts/ci/apply-rulesets.sh --check-names N  compare the required checks with the check runs
#                                                 GitHub Actions reported on pull request N (reads only)
#   --repo OWNER/NAME                             another repository (default hhftechnology/traefik-log-dashboard)
#   --only NAME                                   one file only: dev-dashboard, main or release-tags
#
# Exit status: 0 done or matching, 1 a mismatch or a failed call, 2 bad usage or a missing tool.
set -euo pipefail

repo=hhftechnology/traefik-log-dashboard
mode=plan
pr=''
only=''
root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
dir="$root/.github/rulesets"

usage() {
	sed -n '2,13p' "${BASH_SOURCE[0]}" | sed 's/^# \{0,1\}//'
	exit 2
}

while [ "$#" -gt 0 ]; do
	case "$1" in
	--apply) mode=apply ;;
	--readback) mode=readback ;;
	--check-names)
		mode=names
		pr="${2:-}"
		shift
		;;
	--repo)
		repo="${2:-}"
		shift
		;;
	--only)
		only="${2:-}"
		shift
		;;
	-h | --help) usage ;;
	*)
		echo "apply-rulesets: unknown argument $1" >&2
		usage
		;;
	esac
	shift
done

for tool in gh jq; do
	if ! command -v "$tool" >/dev/null 2>&1; then
		echo "apply-rulesets: $tool is needed." >&2
		exit 2
	fi
done
if [ -z "$repo" ] || { [ "$mode" = names ] && ! [[ "$pr" =~ ^[0-9]+$ ]]; }; then
	usage
fi

files=()
for name in dev-dashboard main release-tags; do
	if [ -z "$only" ] || [ "$only" = "$name" ]; then
		files+=("$dir/$name.json")
	fi
done
if [ "${#files[@]}" -eq 0 ]; then
	echo "apply-rulesets: --only takes dev-dashboard, main or release-tags." >&2
	exit 2
fi

# The fields a ruleset file sets, in a stable form, for comparing with the live copy.
normalize='{name, target, enforcement, conditions, bypass_actors,
	rules: (.rules | map({type} + (if .parameters then {parameters} else {} end)) | sort_by(.type))}
	| walk(if type == "object" then with_entries(select(.value != null)) else . end)'

live_id() {
	gh api "repos/$repo/rulesets?per_page=100" --jq ".[] | select(.name == \"$1\") | .id" | head -n 1
}

status=0
case "$mode" in
plan | apply)
	for file in "${files[@]}"; do
		name="$(jq -r .name "$file")"
		id="$(live_id "$name")"
		if [ -n "$id" ]; then
			cmd=(gh api -X PUT "repos/$repo/rulesets/$id" --input "$file")
		else
			cmd=(gh api -X POST "repos/$repo/rulesets" --input "$file")
		fi
		if [ "$mode" = plan ]; then
			printf 'would run: %s\n' "${cmd[*]}"
		else
			printf 'running: %s\n' "${cmd[*]}"
			"${cmd[@]}" --jq '"  ruleset \(.id) \(.name): \(.enforcement)"'
		fi
	done
	if [ "$mode" = plan ]; then
		echo 'Nothing was changed. Run again with --apply to apply these.'
	else
		gh api "repos/$repo/rulesets" --jq '.[] | [.id, .name, .enforcement] | @tsv'
	fi
	;;
readback)
	for file in "${files[@]}"; do
		name="$(jq -r .name "$file")"
		id="$(live_id "$name")"
		if [ -z "$id" ]; then
			echo "MISSING  $name: no live ruleset with this name"
			status=1
			continue
		fi
		want="$(jq -S "$normalize" "$file")"
		have="$(gh api "repos/$repo/rulesets/$id" | jq -S "$normalize")"
		if [ "$want" = "$have" ]; then
			echo "MATCH    $name (ruleset $id)"
		else
			echo "DIFFERS  $name (ruleset $id): file on the left, live on the right"
			diff <(printf '%s\n' "$want") <(printf '%s\n' "$have") || true
			status=1
		fi
	done
	for branch in dev-dashboard main; do
		echo "Effective rules on $branch:"
		gh api "repos/$repo/rules/branches/$branch" --jq '.[] | "  \(.type) (\(.ruleset_source))"'
	done
	;;
names)
	sha="$(gh api "repos/$repo/pulls/$pr" --jq .head.sha)"
	seen="$(gh api "repos/$repo/commits/$sha/check-runs?per_page=100" \
		--jq '[.check_runs[] | select(.app.slug == "github-actions") | .name] | unique')"
	echo "Check runs from GitHub Actions on pull request #$pr (${sha:0:7}):"
	jq -r '.[] | "  " + .' <<<"$seen"
	for file in "${files[@]}"; do
		if ! jq -e 'any(.rules[]; .type == "required_status_checks")' "$file" >/dev/null; then
			continue
		fi
		missing="$(jq -r --argjson seen "$seen" '
			[.rules[] | select(.type == "required_status_checks")
			 | .parameters.required_status_checks[].context]
			| map(select(. as $c | $seen | index($c) | not)) | .[]' "$file")"
		if [ -n "$missing" ]; then
			echo "$(basename "$file") requires checks that pull request #$pr did not run:"
			sed 's/^/  /' <<<"$missing"
			status=1
		else
			echo "$(basename "$file"): every required check ran on pull request #$pr."
		fi
	done
	echo 'To refresh scripts/ci/testdata/check-names.json from this run:'
	echo "  jq -n --argjson names '$(jq -c . <<<"$seen")' '{source: \"GitHub Actions check runs on the head of pull request #$pr (${sha:0:7}), read $(date -u +%F)\", integration_id: 15368, names: \$names}'"
	;;
esac
exit "$status"
