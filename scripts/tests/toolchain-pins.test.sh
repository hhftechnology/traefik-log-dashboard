#!/usr/bin/env bash
# Checks that the Go toolchain is pinned at or above the security floor
# everywhere it is declared:
#   - the go directive (and any toolchain directive) of every go.mod,
#   - GO_VERSION in every workflow, which must equal the modules' go directive,
#   - every golang: base image in a Dockerfile, which must also be pinned by
#     an image digest (@sha256:...).
# Exits non-zero and lists every failing file when any check fails.
#
# Usage: bash scripts/tests/toolchain-pins.test.sh [floor]   (default 1.27.5)

set -euo pipefail

floor="${1:-1.27.5}"
root="$(git rev-parse --show-toplevel)"
cd "$root"

failures=0
passes=0

fail() {
  echo "FAIL $1: $2"
  failures=$((failures + 1))
}

pass() {
  echo "ok   $1: $2"
  passes=$((passes + 1))
}

# version_ge A B: true when version A is at or above version B.
version_ge() {
  [ "$(printf '%s\n%s\n' "$1" "$2" | sort -V | head -n 1)" = "$2" ]
}

# The go directive of every module, at or above the floor and all the same,
# since CI builds every module with the one GO_VERSION.
module_version=""
mapfile -t modules < <(git ls-files -- '*go.mod' 'go.mod')
if [ "${#modules[@]}" -eq 0 ]; then
  fail "go.mod" "no Go modules found"
fi
for mod in "${modules[@]}"; do
  directive="$(awk '$1 == "go" { print $2; exit }' "$mod")"
  if [ -z "$directive" ]; then
    fail "$mod" "has no go directive"
    continue
  fi
  if version_ge "$directive" "$floor"; then
    pass "$mod" "go $directive"
  else
    fail "$mod" "go $directive is below $floor"
  fi
  if [ -z "$module_version" ]; then
    module_version="$directive"
  elif [ "$directive" != "$module_version" ]; then
    fail "$mod" "go $directive differs from go $module_version in ${modules[0]}"
  fi
  toolchain="$(awk '$1 == "toolchain" { sub(/^go/, "", $2); print $2; exit }' "$mod")"
  if [ -n "$toolchain" ] && ! version_ge "$toolchain" "$floor"; then
    fail "$mod" "toolchain go$toolchain is below $floor"
  fi
done

# GO_VERSION in every workflow that sets up Go, equal to the go directive.
mapfile -t workflows < <(git ls-files -- '.github/workflows/*.yml' '.github/workflows/*.yaml')
for wf in "${workflows[@]}"; do
  if ! grep -q 'actions/setup-go' "$wf"; then
    continue
  fi
  value="$(sed -n -E "s/^[[:space:]]*GO_VERSION:[[:space:]]*['\"]?([0-9][0-9.]*)['\"]?.*/\1/p" "$wf" | head -n 1)"
  if [ -z "$value" ]; then
    fail "$wf" "sets up Go without a GO_VERSION"
  elif ! version_ge "$value" "$floor"; then
    fail "$wf" "GO_VERSION $value is below $floor"
  elif [ -n "$module_version" ] && [ "$value" != "$module_version" ]; then
    fail "$wf" "GO_VERSION $value differs from the go directive $module_version"
  else
    pass "$wf" "GO_VERSION $value"
  fi
  # Every setup-go step reads that one value. The workflow expression is
  # matched literally, so it stays in single quotes.
  # shellcheck disable=SC2016
  expected='${{ env.GO_VERSION }}'
  while IFS= read -r line; do
    fail "$wf" "line ${line%%:*} sets go-version without GO_VERSION"
  done < <(grep -n -E '^[[:space:]]*go-version:' "$wf" | grep -v -F "$expected" || true)
done

# Every golang: base image at or above the floor and pinned by digest.
mapfile -t dockerfiles < <(git ls-files -- '*Dockerfile' '*Dockerfile.*' '*.Dockerfile')
for df in "${dockerfiles[@]}"; do
  while IFS= read -r line; do
    image="$(printf '%s\n' "$line" | grep -o -E 'golang:[^[:space:]]+' | head -n 1)"
    tag="${image#golang:}"
    tag="${tag%%@*}"
    version="$(printf '%s\n' "$tag" | grep -o -E '^[0-9]+(\.[0-9]+)*' || true)"
    if [ -z "$version" ]; then
      fail "$df" "$image has no version in its tag"
    elif ! version_ge "$version" "$floor"; then
      fail "$df" "$image is below $floor"
    elif ! [[ "$image" =~ @sha256:[0-9a-f]{64}$ ]]; then
      fail "$df" "$image is not pinned by digest"
    else
      pass "$df" "$image"
    fi
  done < <(grep -i -E '^[[:space:]]*FROM[[:space:]]' "$df" | grep -E 'golang:' || true)
done

echo "toolchain pins: $passes passed, $failures failed (floor go $floor)"
[ "$failures" -eq 0 ]
