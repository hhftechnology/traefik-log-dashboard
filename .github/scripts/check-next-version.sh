#!/usr/bin/env bash
# Checks the release numbering in next-version.sh without a repository or
# GitHub: each case gives the existing tags, the version the source declares,
# the bump and the labels, and the number it must print.
set -euo pipefail

script="$(dirname "$0")/next-version.sh"
work=$(mktemp -d)
trap 'rm -r "$work"' EXIT
fail=0

check() {
  local name=$1 tags=$2 declared=$3 bump=$4 labels=$5 want=$6 got
  printf '{"name":"x","version":"%s"}\n' "$declared" >"$work/package.json"
  got=$(TAGS="$tags" SOURCE_FILE="$work/package.json" BUMP="$bump" LABELS="$labels" DRY_RUN=true \
    "$script" | tail -1)
  if [[ "$got" == "$want" ]]; then
    printf 'ok    %s: %s\n' "$name" "$got"
  else
    printf 'FAIL  %s: got %s, want %s\n' "$name" "$got" "$want"
    fail=1
  fi
}

v3=$'v1.0.3\nv2.5.0\nv3.0.0\nv3.1.0\nv3.1.1\nv3.2.0-rc1'
check "a merge raises the minor number" "$v3" 3.1.1 '' '[]' v3.2.0
check "a patch label raises the patch number" "$v3" 3.1.1 '' '["release:patch"]' v3.1.2
check "a major label raises the major number" "$v3" 3.1.1 '' '["release:major", "dashboard"]' v4.0.0
check "a chosen bump wins over a label" "$v3" 3.1.1 patch '["release:major"]' v3.1.2
check "the source starts a new major release" "$v3" 4.0.0 '' '[]' v4.0.0
check "a label does not lower the declared release" "$v3" 4.0.0 '' '["release:patch"]' v4.0.0
check "a source behind the tags is ignored" "$v3" 3.0.0 '' '[]' v3.2.0
check "versions sort as numbers, not text" $'v3.9.0\nv3.10.0' 3.1.1 '' '[]' v3.11.0
check "no tags at all" '' 1.0.0 '' '[]' v1.0.0

exit "$fail"
