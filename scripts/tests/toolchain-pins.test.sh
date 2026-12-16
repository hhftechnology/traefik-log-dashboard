#!/usr/bin/env bash
# Checks that the Go toolchain is pinned at or above the security floor
# everywhere it is declared:
#   - the go directive (and any toolchain directive) of every go.mod,
#   - every GO_VERSION in a workflow that sets up Go, which must equal the
#     modules' go directive, and every go-version: line must read it,
#   - every golang base image in a Dockerfile, which must carry a Go version
#     tag at or above the floor and be pinned by an image digest (@sha256:...).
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

# GO_VERSION in every workflow that sets up Go: every GO_VERSION the
# workflow sets must equal the go directive, and every go-version: line must
# read it (${{ env.GO_VERSION }}). A workflow may instead set up Go from a
# file (go-version-file:); the file it names is not checked here, so point it
# at a go.mod, which the module check above covers.
mapfile -t workflows < <(git ls-files -- '.github/workflows/*.yml' '.github/workflows/*.yaml')
env_ref='^[[:space:]]*go-version:[[:space:]]*["'\'']?\$\{\{[[:space:]]*env\.GO_VERSION[[:space:]]*\}\}["'\'']?[[:space:]]*(#.*)?$'
for wf in "${workflows[@]}"; do
  if ! grep -q 'actions/setup-go' "$wf"; then
    continue
  fi
  mapfile -t settings < <(grep -n -E '^[[:space:]]*GO_VERSION:' "$wf" || true)
  version_files="$(grep -c -E '^[[:space:]]*go-version-file:' "$wf" || true)"
  if [ "${#settings[@]}" -eq 0 ] && [ "$version_files" -eq 0 ]; then
    fail "$wf" "sets up Go without a GO_VERSION or a go-version-file"
  fi
  for setting in "${settings[@]}"; do
    lineno="${setting%%:*}"
    value="$(printf '%s\n' "${setting#*:}" | sed -n -E "s/^[[:space:]]*GO_VERSION:[[:space:]]*['\"]?([0-9][0-9.]*)['\"]?[[:space:]]*(#.*)?$/\1/p")"
    if [ -z "$value" ]; then
      fail "$wf" "line $lineno: GO_VERSION is not a plain version number"
    elif ! version_ge "$value" "$floor"; then
      fail "$wf" "line $lineno: GO_VERSION $value is below $floor"
    elif [ -n "$module_version" ] && [ "$value" != "$module_version" ]; then
      fail "$wf" "line $lineno: GO_VERSION $value differs from the go directive $module_version"
    else
      pass "$wf" "line $lineno: GO_VERSION $value"
    fi
  done
  while IFS= read -r line; do
    if ! [[ "${line#*:}" =~ $env_ref ]]; then
      fail "$wf" "line ${line%%:*}: go-version is not taken from GO_VERSION"
    fi
  done < <(grep -n -E '^[[:space:]]*go-version:' "$wf" || true)
done

# Every golang base image at or above the floor and pinned by digest. A
# golang image without a version tag (golang, golang:latest,
# golang@sha256:...) fails, since its Go version cannot be read.
mapfile -t dockerfiles < <(git ls-files -- '*Dockerfile' '*Dockerfile.*' '*.Dockerfile')
for df in "${dockerfiles[@]}"; do
  while IFS= read -r line; do
    lineno="${line%%:*}"
    image=""
    read -r -a words <<< "${line#*:}"
    for word in "${words[@]}"; do
      case "$word" in
        golang | golang[:@]* | */golang | */golang[:@]*)
          image="$word"
          break
          ;;
      esac
    done
    [ -n "$image" ] || continue
    name="${image%%@*}"
    tag=""
    case "${name##*/}" in
      golang:*) tag="${name##*:}" ;;
    esac
    version="$(printf '%s\n' "$tag" | grep -o -E '^[0-9]+(\.[0-9]+)*' || true)"
    if [ -z "$version" ]; then
      fail "$df" "line $lineno: $image has no Go version in its tag"
    elif ! version_ge "$version" "$floor"; then
      fail "$df" "line $lineno: $image is below $floor"
    elif ! [[ "$image" =~ @sha256:[0-9a-f]{64}$ ]]; then
      fail "$df" "line $lineno: $image is not pinned by digest"
    else
      pass "$df" "$image"
    fi
  done < <(grep -n -i -E '^[[:space:]]*FROM[[:space:]]' "$df" || true)
done


echo "toolchain pins: $passes passed, $failures failed (floor go $floor)"
[ "$failures" -eq 0 ]
