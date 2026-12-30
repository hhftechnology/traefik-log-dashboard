#!/usr/bin/env bash
# Builds every release target of the CLI twice with `make build-all` and
# checks the result: one binary per target, a SHA256SUMS file that verifies,
# and the same hashes from both builds (reproducible builds).
#
# Usage (from cli/): bash scripts/check-targets.sh
# Set VERSION and SOURCE_DATE_EPOCH to check a given release; both default
# to the values the Makefile uses.
set -euo pipefail

cd "$(dirname "$0")/.."

# The release targets, as os/arch[/arm]. Keep in step with the Makefile and
# the release workflow.
targets=(
	linux/amd64 linux/arm64 linux/arm/7 linux/386
	darwin/amd64 darwin/arm64
	freebsd/amd64 freebsd/arm64
	windows/amd64 windows/arm64 windows/386
)

version="${VERSION:-dev}"
epoch="${SOURCE_DATE_EPOCH:-$(git log -1 --format=%ct)}"

tmp="$(mktemp -d)"
trap 'rm -rf -- "$tmp"' EXIT

sha256_check() {
	if command -v sha256sum >/dev/null 2>&1; then
		sha256sum -c --quiet SHA256SUMS
	else
		shasum -a 256 -c --quiet SHA256SUMS
	fi
}

fail=0
for build in first second; do
	out="$tmp/$build"
	echo "Building every target ($build build) into $out"
	make --no-print-directory build-all BUILD_DIR="$out" VERSION="$version" SOURCE_DATE_EPOCH="$epoch" >"$tmp/$build.log" 2>&1 || {
		cat "$tmp/$build.log"
		echo "FAIL: make build-all failed" >&2
		exit 1
	}

	for target in "${targets[@]}"; do
		IFS=/ read -r goos goarch goarm <<<"$target"
		suffix=""
		[ "$goos" = windows ] && suffix=".exe"
		name="traefik-log-dashboard-cli-${version}-${goos}-${goarch}${goarm:+v$goarm}${suffix}"
		if [ ! -s "$out/$name" ]; then
			echo "FAIL: $name is missing" >&2
			fail=1
		fi
	done

	count="$(find "$out" -maxdepth 1 -type f -name 'traefik-log-dashboard-cli-*' | wc -l | tr -d ' ')"
	if [ "$count" -ne "${#targets[@]}" ]; then
		echo "FAIL: $count binaries, want ${#targets[@]}" >&2
		fail=1
	fi

	if [ ! -s "$out/SHA256SUMS" ]; then
		echo "FAIL: SHA256SUMS is missing" >&2
		fail=1
	elif ! (cd "$out" && sha256_check); then
		echo "FAIL: SHA256SUMS does not verify" >&2
		fail=1
	fi
done

if [ "$fail" -eq 0 ]; then
	if cmp -s "$tmp/first/SHA256SUMS" "$tmp/second/SHA256SUMS"; then
		echo "Both builds have the same hashes."
	else
		echo "FAIL: the two builds differ" >&2
		diff "$tmp/first/SHA256SUMS" "$tmp/second/SHA256SUMS" >&2 || true
		fail=1
	fi
fi

if [ "$fail" -ne 0 ]; then
	exit 1
fi
cat "$tmp/first/SHA256SUMS"
echo "PASS: ${#targets[@]} targets, SHA256SUMS verifies, builds are reproducible."
