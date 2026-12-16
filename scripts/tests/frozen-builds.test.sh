#!/usr/bin/env bash
# Checks that every image, Makefile target and helper script builds from
# locked inputs only, with pnpm only:
#   - no Dockerfile, Makefile or shell script (docs/ excluded) runs npm, npx
#     or yarn as a command,
#   - every FROM in a Dockerfile is pinned by an image digest (@sha256:...),
#     unless it names scratch or an earlier stage of the same file,
#   - no Dockerfile runs go mod tidy, and every pnpm install in a Dockerfile,
#     Makefile or script passes --frozen-lockfile,
#   - for every pnpm project a Dockerfile installs from, a copy whose
#     package.json changes a dependency range without updating the lock is
#     refused by pnpm install --frozen-lockfile (and the unchanged copy is
#     accepted, so the refusal is not for another reason).
# Exits non-zero and lists every failing check when any check fails.
#
# The lock-drift check runs pnpm (the version the projects pin) on copies in
# a temporary directory; it reads only the lockfiles and changes nothing in
# the repository.
#
# Usage: bash scripts/tests/frozen-builds.test.sh

set -euo pipefail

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

tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT

mapfile -t dockerfiles < <(git ls-files -- '*Dockerfile' '*Dockerfile.*' '*.dockerfile' ':!docs/**')
mapfile -t makefiles < <(git ls-files -- '*Makefile' '*.mk' ':!docs/**')
mapfile -t scripts < <(git ls-files -- '*.sh' '*.bash' ':!docs/**')

# The text of a file with comments removed: a # at the start of a line or
# after whitespace starts a comment. Lines are numbered for the report.
code_lines() {
  sed -E 's/(^|[[:space:]])#.*$//' "$1" | grep -n -v -E '^[[:space:]]*$' || true
}

# Command position: at the start of a line or a Make recipe (which may
# begin with @ or -), after a shell operator, after RUN, or after a keyword
# that runs a command.
command_position='(^|[;&|(`]|\$\(|(^|[[:space:]])(RUN|then|do|else|exec|xargs|command|sudo|env|time|nice))[[:space:]]*[@-]{0,2}'

# npm, npx or yarn as a command, or as the first word of an exec-form CMD,
# RUN or ENTRYPOINT.
manager_call="${command_position}(npm|npx|yarn)([[:space:]]|\$)|\\[[[:space:]]*\"(npm|npx|yarn)\""

# pnpm install (or its short form i) as a command, with any options such as
# --dir DIR before it.
pnpm_install="${command_position}pnpm([[:space:]]+[^[:space:];&|]+)*[[:space:]]+(install|i)([[:space:]]|\$)"

for file in "${dockerfiles[@]}" "${makefiles[@]}" "${scripts[@]}"; do
  calls=0
  while IFS= read -r numbered; do
    num="${numbered%%:*}"
    text="${numbered#*:}"
    if printf '%s\n' "$text" | grep -q -E "$manager_call"; then
      fail "$file:$num" "runs npm, npx or yarn: $text"
      calls=$((calls + 1))
    fi
    # pnpm install must refuse a lock that does not match package.json.
    if printf '%s\n' "$text" | grep -q -E "$pnpm_install"; then
      if printf '%s\n' "$text" | grep -q -E -- '--frozen-lockfile([[:space:]]|$)'; then
        pass "$file:$num" "pnpm install uses --frozen-lockfile"
      else
        fail "$file:$num" "pnpm install without --frozen-lockfile: $text"
      fi
    fi
  done < <(code_lines "$file")
  if [ "$calls" -eq 0 ]; then
    pass "$file" "no npm, npx or yarn"
  fi
done

# Join a Dockerfile's continued lines (ending in a backslash) so that a RUN
# reads as one line.
joined() {
  sed -E 's/(^|[[:space:]])#.*$//' "$1" | sed -e ':a' -e '/\\$/N; s/\\\n/ /; ta'
}

# The project directories a Dockerfile installs from: the build context plus
# the directory of every package.json it copies in a COPY that also copies a
# pnpm-lock.yaml.
declare -A projects=()

for file in "${dockerfiles[@]}"; do
  context="$(dirname "$file")"
  stages=()
  digest_ok=1
  while IFS= read -r line; do
    read -r -a words <<< "$line"
    [ "${#words[@]}" -gt 0 ] || continue
    keyword="${words[0]^^}"

    if [ "$keyword" = FROM ]; then
      image=""
      for ((i = 1; i < ${#words[@]}; i++)); do
        case "${words[$i]}" in
          --*) ;;
          *) image="${words[$i]}"; break ;;
        esac
      done
      name=""
      if [ "${#words[@]}" -ge $((i + 3)) ] && [ "${words[$((i + 1))]^^}" = AS ]; then
        name="${words[$((i + 2))]}"
      fi
      is_stage=0
      if [ "$image" = scratch ]; then
        is_stage=1
      else
        for stage in "${stages[@]}"; do
          # A stage chosen by a build argument, such as pnpm-${TARGETARCH},
          # counts when an earlier stage matches its fixed part.
          pattern="$(printf '%s' "$image" | sed -E 's/\$\{?[A-Za-z_][A-Za-z0-9_]*\}?/*/g')"
          # shellcheck disable=SC2053
          if [[ "$stage" == $pattern ]]; then
            is_stage=1
            break
          fi
        done
      fi
      if [ "$is_stage" -eq 0 ]; then
        if printf '%s' "$image" | grep -q -E '@sha256:[0-9a-f]{64}$'; then
          pass "$file" "FROM $image is pinned by digest"
        else
          fail "$file" "FROM $image is not pinned by an image digest (@sha256:...)"
          digest_ok=0
        fi
      fi
      [ -n "$name" ] && stages+=("$name")
    fi

    if [ "$keyword" = RUN ] && printf '%s\n' "$line" | grep -q -E 'go[[:space:]]+mod[[:space:]]+tidy'; then
      fail "$file" "runs go mod tidy, which rewrites go.mod and go.sum during the build"
    fi

    if [ "$keyword" = COPY ] && printf '%s\n' "$line" | grep -q 'pnpm-lock.yaml'; then
      for word in "${words[@]:1}"; do
        case "$word" in
          --*) ;;
          *package.json)
            dir="$(dirname "$word")"
            if [ "$dir" = . ]; then
              projects["$context"]="$file"
            else
              projects["$context/$dir"]="$file"
            fi
            ;;
        esac
      done
    fi
  done < <(joined "$file")

  if [ "$digest_ok" -eq 1 ]; then
    pass "$file" "every FROM is a digest-pinned image, scratch or an earlier stage"
  fi
  if ! joined "$file" | grep -q -E '^[[:space:]]*RUN[[:space:]].*go[[:space:]]+mod[[:space:]]+tidy'; then
    pass "$file" "no go mod tidy"
  fi
  if grep -q -E 'pnpm([[:space:]]+[^[:space:]]+)*[[:space:]]+(install|i|deploy)([[:space:]]|$)' "$file" \
      && ! joined "$file" | grep -q -E 'COPY[^#]*pnpm-lock.yaml'; then
    fail "$file" "runs pnpm without copying a pnpm-lock.yaml in"
  fi
done

# Lock drift: a copy whose package.json no longer matches its lock must be
# refused. pnpm --lockfile-only with --frozen-lockfile compares package.json
# with the lock and resolves nothing, so the check needs no packages.
if [ "${#projects[@]}" -eq 0 ]; then
  fail "lock drift" "no Dockerfile copies a package.json together with a pnpm-lock.yaml"
fi

for project in "${!projects[@]}"; do
  if [ ! -f "$project/package.json" ] || [ ! -f "$project/pnpm-lock.yaml" ]; then
    fail "$project" "copied by ${projects[$project]} but has no package.json and pnpm-lock.yaml"
    continue
  fi

  want="$(jq -r '.packageManager // ""' "$project/package.json")"
  want="${want%%+*}"
  if [ "${want%%@*}" != pnpm ]; then
    fail "$project/package.json" "packageManager does not pin pnpm"
    continue
  fi
  if ! command -v pnpm > /dev/null 2>&1; then
    fail "$project" "pnpm is not installed, so the lock-drift check cannot run"
    continue
  fi
  have="$(pnpm --version 2> /dev/null || true)"
  if [ "pnpm@$have" != "$want" ]; then
    fail "$project" "pnpm $have runs here, the project pins $want"
    continue
  fi

  # The first dependency, with a range that its lock cannot have recorded.
  dep="$(jq -r '(.dependencies // {}) | keys[0] // ""' "$project/package.json")"
  if [ -z "$dep" ]; then
    fail "$project/package.json" "has no dependencies to change for the lock-drift check"
    continue
  fi

  copy="$tmp/${project//\//_}"
  mkdir -p "$copy"
  cp "$project/package.json" "$project/pnpm-lock.yaml" "$copy/"
  [ -f "$project/pnpm-workspace.yaml" ] && cp "$project/pnpm-workspace.yaml" "$copy/"

  if out="$(cd "$copy" && pnpm install --frozen-lockfile --lockfile-only --ignore-scripts 2>&1)"; then
    pass "$project" "the unchanged lock is accepted"
  else
    fail "$project" "the unchanged lock is refused: $(printf '%s\n' "$out" | grep -m 1 -E 'ERR_PNPM|Error' || printf '%s' "$out" | tail -n 1)"
    continue
  fi

  jq --arg dep "$dep" '.dependencies[$dep] = "9999.0.0"' "$project/package.json" > "$copy/package.json"
  if out="$(cd "$copy" && pnpm install --frozen-lockfile --lockfile-only --ignore-scripts 2>&1)"; then
    fail "$project" "a changed range for $dep without a new lock is still accepted"
  elif printf '%s\n' "$out" | grep -q 'ERR_PNPM_OUTDATED_LOCKFILE'; then
    pass "$project" "a changed range for $dep without a new lock is refused"
  else
    fail "$project" "the drifted copy failed, but not for its lock: $(printf '%s\n' "$out" | tail -n 1)"
  fi
done

echo "frozen builds: $passes passed, $failures failed"
[ "$failures" -eq 0 ]
