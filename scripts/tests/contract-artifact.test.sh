#!/usr/bin/env bash
# Checks the contract artifact and the contract gates:
#   - scripts/build-contract.sh run twice from the same commit writes
#     byte-identical tarballs and the same checksum file,
#   - the tarball holds only openapi.yaml, events/, fixtures/,
#     types/schema.d.ts, CONTRACT-VERSION and SHA256SUMS (the tracked files of
#     api/events and api/fixtures, no Go code, no other path), with owner 0,
#     group 0 and the commit time on every entry,
#   - SHA256SUMS inside the tarball verifies, and so does the checksum file
#     beside it,
#   - api/tools/compat.sh passes an unchanged and an additive contract, fails
#     a breaking change (a required response field removed), lets it through
#     before v4.0.0 only with an api-breaking note that gives a reason, and
#     fails it with the note once a v4.0.0 tag exists,
#   - api/tools/check-route-map.sh passes the route map, and fails when a
#     replacement.operationId target leaves the contract, when a retired route
#     has no reason and when a replacement.operation names another path.
#
# The gates run on a copy of the contract in a temporary repository, so the
# checkout is never changed. Needs bash 4, git, GNU tar, gzip, sha256sum,
# Python 3 with PyYAML and oasdiff 1.45.0 or later.
#
# Usage: bash scripts/tests/contract-artifact.test.sh
set -euo pipefail

if [ "${BASH_VERSINFO[0]}" -lt 4 ]; then
  echo "contract artifact: needs bash 4 or later" >&2
  exit 2
fi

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

work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT

# --- artifact -----------------------------------------------------------------
build=scripts/build-contract.sh
if [ ! -x "$build" ]; then
  fail artifact "$build is missing or not executable"
else
  if "$build" "$work/one" > "$work/one.log" 2>&1 && "$build" "$work/two" > "$work/two.log" 2>&1; then
    pass artifact "two builds finished"
  else
    fail artifact "a build failed: $(tail -n 3 "$work/one.log" "$work/two.log" | tr '\n' ' ')"
  fi
  mapfile -t tarballs < <(cd "$work/one" 2> /dev/null && ls -- *.tar.gz 2> /dev/null)
  if [ "${#tarballs[@]}" -ne 1 ]; then
    fail artifact "expected one tarball, found ${#tarballs[@]}"
  else
    name="${tarballs[0]}"
    version="$(awk '/^info:/ { i = 1; next } i && /^[^ ]/ { i = 0 } i && /^  version:/ { sub(/^  version:[ ]*/, ""); gsub(/["'\'']/, ""); print; exit }' api/openapi.yaml)"
    if [ "$name" = "tld-api-$version.tar.gz" ]; then
      pass artifact "named $name after info.version"
    else
      fail artifact "named $name, expected tld-api-$version.tar.gz"
    fi
    if cmp -s "$work/one/$name" "$work/two/$name" && cmp -s "$work/one/$name.sha256" "$work/two/$name.sha256"; then
      pass artifact "the two builds are byte-identical"
    else
      fail artifact "the two builds differ"
    fi
    if (cd "$work/one" && sha256sum --check --quiet "$name.sha256"); then
      pass artifact "$name.sha256 verifies the tarball"
    else
      fail artifact "$name.sha256 does not verify the tarball"
    fi

    # Entries: exactly the expected files and their directories.
    tar -tzf "$work/one/$name" | LC_ALL=C sort > "$work/entries"
    git ls-files -- api/events api/fixtures | sed 's#^api/##' > "$work/files"
    {
      printf '%s\n' CONTRACT-VERSION SHA256SUMS openapi.yaml types/ types/schema.d.ts
      cat "$work/files"
      while IFS= read -r f; do
        d="$f"
        while [ "${d%/*}" != "$d" ]; do
          d="${d%/*}"
          printf '%s/\n' "$d"
        done
      done < "$work/files"
    } | LC_ALL=C sort -u > "$work/expected"
    if diff -u "$work/expected" "$work/entries" > "$work/entries.diff"; then
      pass artifact "holds only the contract files ($(wc -l < "$work/entries") entries)"
    else
      fail artifact "unexpected entries: $(grep -E '^[-+][^-+]' "$work/entries.diff" | head -n 5 | tr '\n' ' ')"
    fi
    if grep -E '\.go$|^/|(^|/)\.\.(/|$)' "$work/entries" > /dev/null; then
      fail artifact "holds Go code, an absolute path or a parent path"
    else
      pass artifact "no Go code, absolute or parent paths"
    fi
    want_time="$(date -u -d "@$(git log -1 --format=%ct HEAD)" '+%Y-%m-%d %H:%M:%S')"
    if TZ=UTC tar --full-time --numeric-owner -tvzf "$work/one/$name" | awk -v want="$want_time" '
        { split($2, o, "/"); if (o[1] != "0" || o[2] != "0" || ($4 " " $5) != want) bad = 1 }
        END { exit bad }'; then
      pass artifact "owner and group 0 and the commit time on every entry"
    else
      fail artifact "an entry has another owner, group or time"
    fi

    mkdir "$work/x"
    tar -xzf "$work/one/$name" -C "$work/x"
    if (cd "$work/x" && sha256sum --check --quiet SHA256SUMS); then
      pass artifact "SHA256SUMS inside the tarball verifies"
    else
      fail artifact "SHA256SUMS inside the tarball does not verify"
    fi
    listed="$(awk '{ print $2 }' "$work/x/SHA256SUMS" | LC_ALL=C sort | tr '\n' ' ')"
    present="$(cd "$work/x" && find . -type f ! -name SHA256SUMS | sed 's#^\./##' | LC_ALL=C sort | tr '\n' ' ')"
    if [ -n "$listed" ] && [ "$listed" = "$present" ]; then
      pass artifact "SHA256SUMS lists every other file"
    else
      fail artifact "SHA256SUMS does not list exactly the other files"
    fi
    if cmp -s "$work/x/openapi.yaml" api/openapi.yaml && cmp -s "$work/x/types/schema.d.ts" dashboard/src/api/schema.d.ts; then
      pass artifact "openapi.yaml and types/schema.d.ts are the repository's"
    else
      fail artifact "openapi.yaml or types/schema.d.ts differs from the repository's"
    fi
    if grep -qx "api-version: $version" "$work/x/CONTRACT-VERSION" &&
      grep -qx "source-commit: $(git rev-parse HEAD)" "$work/x/CONTRACT-VERSION"; then
      pass artifact "CONTRACT-VERSION names the API version and the commit"
    else
      fail artifact "CONTRACT-VERSION lacks the API version or the commit"
    fi
  fi
fi

# --- gates on a scratch copy --------------------------------------------------
scratch="$work/repo"
mkdir -p "$scratch"
git ls-files -co --exclude-standard -- api dashboard/src/api/schema.d.ts > "$work/copy"
while IFS= read -r f; do
  [ -f "$f" ] || continue
  mkdir -p "$scratch/$(dirname "$f")"
  cp -p "$f" "$scratch/$f"
done < "$work/copy"
sg() { git -C "$scratch" -c user.name=test -c user.email=test@example.invalid -c commit.gpgsign=false -c tag.gpgsign=false "$@"; }
sg init -q -b dev-dashboard
sg add -A
sg commit -q -m base
spec="$scratch/api/openapi.yaml"
cp "$spec" "$work/openapi.base"

compat() { # compat <expected exit> <label> [NAME=value...]
  local want=$1 label=$2 got
  shift 2
  if [ ! -x "$scratch/api/tools/compat.sh" ]; then
    fail compat "$label: api/tools/compat.sh is missing or not executable"
    return
  fi
  set +e
  (cd "$scratch" && env -u PR_BODY -u API_BREAKING_NOTE -u GITHUB_ACTIONS COMPAT_BASE=dev-dashboard "$@" api/tools/compat.sh) > "$work/compat.log" 2>&1
  got=$?
  set -e
  if [ "$got" -eq "$want" ]; then
    pass compat "$label (exit $got)"
  else
    fail compat "$label: exit $got, expected $want: $(tail -n 4 "$work/compat.log" | tr '\n' ' ')"
  fi
}

# Version is a response schema with two required fields.
version_block='    Version:
      type: object
      required:
      - version
      - apiVersion
      properties:
        version:
          type: string
          description: Dashboard release as tagged, such as v4.0.0, or dev for a local build.
          examples:
          - v4.0.0
        apiVersion:'
edit_spec() { # edit_spec <python replacement expression on block>
  python3 -I - "$work/openapi.base" "$spec" "$version_block" "$1" << 'PY'
import sys
src, dst, block, expr = sys.argv[1:5]
text = open(src, encoding="utf-8").read()
if text.count(block) != 1:
    sys.exit("the Version schema in api/openapi.yaml no longer looks as this test expects")
open(dst, "w", encoding="utf-8").write(text.replace(block, eval(expr, {"block": block})))
PY
}

compat 0 "an unchanged contract passes"
edit_spec 'block.replace("      properties:\n", "      properties:\n        buildNote:\n          type: string\n")'
compat 0 "an added optional response field passes"
edit_spec 'block.replace("      - version\n", "").replace("        version:\n          type: string\n          description: Dashboard release as tagged, such as v4.0.0, or dev for a local build.\n          examples:\n          - v4.0.0\n", "")'
cp "$spec" "$work/breaking.yaml"
compat 1 "a removed required response field fails"
compat 0 "the same change passes before v4.0.0 with an api-breaking note" \
  PR_BODY="$(printf 'Summary\n\napi-breaking: renames the version field before the first release\n')"
compat 1 "a note without a reason does not count" PR_BODY="$(printf 'Summary\n\napi-breaking:\n')"
cp "$work/openapi.base" "$spec"
sg tag v4.0.0-rc.1
cp "$work/breaking.yaml" "$spec"
compat 0 "a pre-release tag keeps the pre-v4.0.0 policy" API_BREAKING_NOTE="test reason"
cp "$work/openapi.base" "$spec"
sg tag v4.0.0
compat 0 "an unchanged contract passes against the v4.0.0 tag"
cp "$work/breaking.yaml" "$spec"
compat 1 "after v4.0.0 the change fails even with a note" API_BREAKING_NOTE="test reason"
cp "$work/openapi.base" "$spec"

# --- route map ----------------------------------------------------------------
routes() { # routes <expected exit> <label>
  local want=$1 label=$2 got
  if [ ! -x "$scratch/api/tools/check-route-map.sh" ]; then
    fail routes "$label: api/tools/check-route-map.sh is missing or not executable"
    return
  fi
  set +e
  "$scratch/api/tools/check-route-map.sh" > "$work/routes.log" 2>&1
  got=$?
  set -e
  if [ "$got" -eq "$want" ]; then
    pass routes "$label (exit $got)"
  else
    fail routes "$label: exit $got, expected $want: $(tail -n 4 "$work/routes.log" | tr '\n' ' ')"
  fi
}
legacy="$scratch/api/legacy-routes.yaml"
cp "$legacy" "$work/legacy.base"

routes 0 "the route map passes"
target="$(python3 -I -c 'import sys, yaml
d = yaml.safe_load(open(sys.argv[1], encoding="utf-8"))
print(next(e["replacement"]["operationId"] for e in d["routes"] if e.get("disposition") == "replace"))' "$legacy")"
sed -i "s/^\(      operationId: \)$target\$/\1${target}Gone/" "$spec"
routes 1 "a replacement target missing from the contract fails"
cp "$work/openapi.base" "$spec"
python3 -I - "$legacy" << 'PY'
import re, sys
path = sys.argv[1]
text = open(path, encoding="utf-8").read()
text, n = re.subn(r"(    disposition: retire\n    retire_reason: )(?:>-\n(?:      .*\n)+|.*\n)", r"\1''\n", text, count=1)
assert n == 1, "no retire entry found"
open(path, "w", encoding="utf-8").write(text)
PY
routes 1 "a retired route without a reason fails"
cp "$work/legacy.base" "$legacy"
sed -i '0,/^      operation: GET \/api\/v1\//s//      operation: GET \/api\/v1\/elsewhere\//' "$legacy"
routes 1 "a replacement.operation that names another path fails"
cp "$work/legacy.base" "$legacy"

echo
echo "contract artifact: $passes passed, $failures failed"
[ "$failures" -eq 0 ]
