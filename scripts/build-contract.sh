#!/usr/bin/env bash
# Builds the API contract artifact: a reproducible tarball the private client
# pins by checksum.
#
#   scripts/build-contract.sh OUT_DIR
#
# Writes OUT_DIR/tld-api-<info.version>.tar.gz and, beside it,
# OUT_DIR/tld-api-<info.version>.tar.gz.sha256 (sha256sum format). The tarball
# holds, at its top level:
#   openapi.yaml        api/openapi.yaml
#   events/             the tracked files of api/events (JSON Schemas)
#   fixtures/           the tracked files of api/fixtures
#   types/schema.d.ts   dashboard/src/api/schema.d.ts (generated TypeScript)
#   CONTRACT-VERSION    api-version, source-commit and source-tree (clean, or
#                       modified when those paths differ from the commit)
#   SHA256SUMS          the SHA-256 of every other file in the tarball
# and nothing else: no Go code and no path outside the contract.
#
# The same commit gives the same bytes: entries are sorted by name, owned by
# 0:0, stamped with the commit time, written with fixed modes in GNU format,
# and gzip stores no name or time. Files come from the working tree, so build
# from a clean checkout when the result is published.
#
# Needs git, GNU tar, gzip and sha256sum. Exit status: 0 built, 1 failed,
# 2 usage or setup error.
set -euo pipefail

if [ $# -ne 1 ] || [ -z "$1" ]; then
	echo "usage: ${0##*/} OUT_DIR" >&2
	exit 2
fi
for tool in git tar gzip sha256sum; do
	command -v "$tool" >/dev/null || { echo "build-contract: $tool not found" >&2; exit 2; }
done
[[ "$(tar --version 2>/dev/null)" == *'GNU tar'* ]] || { echo "build-contract: GNU tar is required" >&2; exit 2; }

mkdir -p "$1"
out="$(cd "$1" && pwd)"
root="$(git rev-parse --show-toplevel)"
cd "$root"

version="$(awk '/^info:/ { i = 1; next } i && /^[^ ]/ { i = 0 } i && /^  version:/ { sub(/^  version:[ ]*/, ""); gsub(/["'\'']/, ""); print; exit }' api/openapi.yaml)"
if ! [[ $version =~ ^[0-9]+\.[0-9]+\.[0-9]+([-+][0-9A-Za-z.-]+)?$ ]]; then
	echo "build-contract: info.version in api/openapi.yaml is not a version: '$version'" >&2
	exit 1
fi
name="tld-api-$version.tar.gz"
commit="$(git rev-parse HEAD)"
epoch="$(git log -1 --format=%ct HEAD)"
sources=(api/openapi.yaml api/events api/fixtures dashboard/src/api/schema.d.ts)
tree=clean
[ -z "$(git status --porcelain --untracked-files=no -- "${sources[@]}")" ] || tree=modified

stage="$(mktemp -d)"
sums=""
trap 'rm -rf "$stage" ${sums:+"$sums"}' EXIT
mkdir -p "$stage/types"
cp api/openapi.yaml "$stage/openapi.yaml"
cp dashboard/src/api/schema.d.ts "$stage/types/schema.d.ts"
while IFS= read -r -d '' f; do
	[ -f "$f" ] || { echo "build-contract: $f is tracked but missing from the working tree" >&2; exit 1; }
	dest="$stage/${f#api/}"
	mkdir -p "$(dirname "$dest")"
	cp "$f" "$dest"
done < <(git ls-files -z -- api/events api/fixtures)
for d in events fixtures; do
	[ -d "$stage/$d" ] || { echo "build-contract: api/$d has no tracked files" >&2; exit 1; }
done
printf 'api-version: %s\nsource-commit: %s\nsource-tree: %s\n' "$version" "$commit" "$tree" >"$stage/CONTRACT-VERSION"
sums="$(mktemp)"
(cd "$stage" && find . -type f -print0 | sed -z 's#^\./##' | LC_ALL=C sort -z | xargs -0 sha256sum) >"$sums"
mv "$sums" "$stage/SHA256SUMS"

tar --create --file=- --directory="$stage" --sort=name --format=gnu \
	--mtime="@$epoch" --owner=0 --group=0 --numeric-owner \
	--mode='u=rwX,go=rX' \
	CONTRACT-VERSION SHA256SUMS events fixtures openapi.yaml types |
	gzip -9 -n >"$out/$name.tmp"
mv "$out/$name.tmp" "$out/$name"
(cd "$out" && sha256sum "$name" >"$name.sha256")

echo "Built $out/$name ($tree tree at $commit)"
cat "$out/$name.sha256"
