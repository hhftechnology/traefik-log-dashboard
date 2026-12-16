#!/usr/bin/env bash
# Checks that a Node project uses pnpm and nothing else:
#   - no package-lock.json, npm-shrinkwrap.json or yarn.lock in the project,
#     and a pnpm-lock.yaml present,
#   - no package.json script calls npm, npx or yarn,
#   - packageManager pins pnpm to the expected exact version,
#   - package.json has no npm "overrides", no "pnpm" field (pnpm 11 and
#     later ignore it) and no engines.npm,
#   - pnpm-workspace.yaml overrides esbuild and launch-editor at or above
#     their security floors, and every esbuild and launch-editor version in
#     pnpm-lock.yaml is at or above them too.
# Exits non-zero and lists every failing check when any check fails.
#
# Usage: bash scripts/tests/pnpm-migration.test.sh <project-dir> [pnpm-version]
#        (project-dir relative to the repository root, pnpm-version defaults
#        to 12.29.0)

set -euo pipefail

if [ "$#" -lt 1 ]; then
  echo "usage: $0 <project-dir> [pnpm-version]" >&2
  exit 2
fi

project="$1"
pnpm_version="${2:-12.29.0}"
esbuild_floor="0.28.1"
launch_editor_floor="2.14.2"

root="$(git rev-parse --show-toplevel)"
cd "$root/$project"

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

# version_ge A B: true when version A is at or above version B. A
# prerelease such as 0.28.1-rc.1 is never accepted, since sort -V would rank
# it above the release it comes before.
version_ge() {
  case "$1" in *-*) return 1 ;; esac
  [ "$(printf '%s\n%s\n' "$1" "$2" | sort -V | head -n 1)" = "$2" ]
}

# Lockfiles: only pnpm's.
for lock in package-lock.json npm-shrinkwrap.json yarn.lock; do
  if [ -e "$lock" ]; then
    fail "$project/$lock" "exists; pnpm-lock.yaml is the only lockfile"
  else
    pass "$project/$lock" "absent"
  fi
done
if [ -f pnpm-lock.yaml ]; then
  pass "$project/pnpm-lock.yaml" "present"
else
  fail "$project/pnpm-lock.yaml" "missing"
fi

# package.json fields.
if ! [ -f package.json ]; then
  fail "$project/package.json" "missing"
else
  # A script calls npm, npx or yarn when the word stands alone; pnpm and
  # names such as npm-run-all do not count.
  if ! jq empty package.json 2> /dev/null; then
    fail "$project/package.json" "is not valid JSON"
    echo "pnpm migration ($project): $passes passed, $failures failed"
    exit 1
  fi
  callers=0
  while IFS=$'\t' read -r name command; do
    if printf '%s\n' "$command" | grep -q -E '(^|[^[:alnum:]_.@/-])(npm|npx|yarn)([^[:alnum:]_.@/-]|$)'; then
      fail "$project/package.json" "script \"$name\" calls npm, npx or yarn: $command"
      callers=$((callers + 1))
    fi
  done < <(jq -r '(.scripts // {}) | to_entries[] | "\(.key)\t\(.value)"' package.json)
  if [ "$callers" -eq 0 ]; then
    pass "$project/package.json" "no script calls npm, npx or yarn"
  fi

  manager="$(jq -r '.packageManager // ""' package.json)"
  if [[ "$manager" =~ ^pnpm@${pnpm_version//./\\.}(\+sha[0-9]+\.[0-9a-f]+)?$ ]]; then
    pass "$project/package.json" "packageManager $manager"
  else
    fail "$project/package.json" "packageManager is \"$manager\", expected pnpm@$pnpm_version"
  fi

  for field in overrides pnpm; do
    if jq -e --arg f "$field" 'has($f)' package.json > /dev/null; then
      fail "$project/package.json" "has a \"$field\" field; overrides belong in pnpm-workspace.yaml"
    else
      pass "$project/package.json" "no \"$field\" field"
    fi
  done
  if jq -e '.engines.npm' package.json > /dev/null; then
    fail "$project/package.json" "engines.npm is set"
  else
    pass "$project/package.json" "no engines.npm"
  fi
fi

# The value of an override in pnpm-workspace.yaml, read from the top-level
# overrides: block. Quotes and trailing comments are removed.
override_value() {
  awk -v key="$1" '
    /^overrides:[[:space:]]*(#.*)?$/ { block = 1; next }
    block && /^[^[:space:]#]/ { block = 0 }
    block {
      line = $0
      sub(/#.*/, "", line)
      if (match(line, "^  [\"\x27]?" key "[\"\x27]?:[[:space:]]*")) {
        value = substr(line, RLENGTH + 1)
        gsub(/^[\"\x27]|[\"\x27][[:space:]]*$|[[:space:]]+$/, "", value)
        print value
        exit
      }
    }
  ' pnpm-workspace.yaml
}

# check_override NAME FLOOR: the override must not allow anything below the
# floor. An exact version, >=, ^ or ~ range is accepted when its lowest
# version is at or above the floor; anything else (<, ||, *, x) fails.
check_override() {
  local name="$1" floor="$2" value lowest
  value="$(override_value "$name")"
  if [ -z "$value" ]; then
    fail "$project/pnpm-workspace.yaml" "no override for $name (floor $floor)"
    return
  fi
  if ! [[ "$value" =~ ^(\>=|\^|~)?[[:space:]]*([0-9]+\.[0-9]+\.[0-9]+)$ ]]; then
    fail "$project/pnpm-workspace.yaml" "override $name: \"$value\" is not an exact version or a >=, ^ or ~ range"
    return
  fi
  lowest="${BASH_REMATCH[2]}"
  if version_ge "$lowest" "$floor"; then
    pass "$project/pnpm-workspace.yaml" "override $name: $value"
  else
    fail "$project/pnpm-workspace.yaml" "override $name: $value allows versions below $floor"
  fi
}

# check_locked NAME FLOOR: every version of the package in pnpm-lock.yaml's
# packages: section must be at or above the floor.
check_locked() {
  local name="$1" floor="$2" version found=0
  while IFS= read -r version; do
    found=1
    if version_ge "$version" "$floor"; then
      pass "$project/pnpm-lock.yaml" "$name@$version"
    else
      fail "$project/pnpm-lock.yaml" "$name@$version is below $floor"
    fi
  done < <(awk -v name="$name" '
      /^packages:[[:space:]]*$/ { block = 1; next }
      block && /^[^[:space:]]/ { block = 0 }
      block && /^  [^[:space:]]/ {
        key = $0
        sub(/^  /, "", key); sub(/:[[:space:]]*$/, "", key)
        gsub(/\x27/, "", key)
        if (index(key, name "@") == 1) {
          version = substr(key, length(name) + 2)
          sub(/\(.*/, "", version)
          print version
        }
      }
    ' pnpm-lock.yaml | sort -u)
  if [ "$found" -eq 0 ]; then
    pass "$project/pnpm-lock.yaml" "$name not in the lock"
  fi
}

if [ -f pnpm-workspace.yaml ]; then
  check_override esbuild "$esbuild_floor"
  check_override launch-editor "$launch_editor_floor"
else
  fail "$project/pnpm-workspace.yaml" "missing; it holds the overrides and build approvals"
fi

if [ -f pnpm-lock.yaml ]; then
  check_locked esbuild "$esbuild_floor"
  check_locked launch-editor "$launch_editor_floor"
fi

echo "pnpm migration ($project): $passes passed, $failures failed"
[ "$failures" -eq 0 ]
