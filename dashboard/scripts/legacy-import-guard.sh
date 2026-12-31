#!/usr/bin/env bash
# Legacy UI import guard (v4 T16.4).
#
# Fails when app code reaches for the retired shadcn/ui layer or the libraries
# behind it: Radix, class-variance-authority, cmdk, sonner, next-themes,
# tailwindcss-animate, or anything under components/ui/. YADS (src/yads) is the
# only primitive layer.
#
# Usage: legacy-import-guard.sh [dir ...]   (default: src)
#
# Imports that may stay for now are listed in scripts/legacy-import-allowlist.txt,
# one per line: `<file> <module> <owner packet> [reason]`. A hit passes only
# when its file matches and its line imports exactly that quoted module, so an allowed
# file still cannot pick up a new legacy import. Files that still live under
# src/components/ui/ must be listed the same way, with `-` as the import text.
# The list only ever shrinks. The fixture under scripts/fixtures/ proves the guard
# fails: `legacy-import-guard.sh scripts/fixtures` must exit non-zero.
set -euo pipefail

cd "$(dirname "$0")/.."

allowlist=scripts/legacy-import-allowlist.txt
pattern='@radix-ui/|class-variance-authority|(^|[^a-z-])cmdk([^a-z-]|$)|(^|[^a-z-])sonner([^a-z-]|$)|next-themes|tailwindcss-animate|components/ui/|["'"'"']\.\.?/([^"'"'"']*/)?ui/'

if [ "$#" -eq 0 ]; then
  set -- src
fi

allowed_files=()
allowed_texts=()
if [ -f "$allowlist" ]; then
  while read -r path text _; do
    case "$path" in '' | '#'*) continue ;; esac
    allowed_files+=("$path")
    allowed_texts+=("$text")
  done <"$allowlist"
fi

used=()

# is_allowed FILE LINE: the hit is covered by an allowlist entry, which is
# then marked as used.
is_allowed() {
  local file=$1 line=$2 i
  for i in "${!allowed_files[@]}"; do
    [ "$file" = "${allowed_files[$i]}" ] || continue
    if { [ "${allowed_texts[$i]}" = "-" ] && [ -z "$line" ]; } ||
      { [ "${allowed_texts[$i]}" != "-" ] &&
        [[ "$line" == *"'${allowed_texts[$i]}'"* || "$line" == *"\"${allowed_texts[$i]}\""* ]]; }; then
      used[i]=1
      return 0
    fi
  done
  return 1
}

hits=$(grep -rnE --include='*.ts' --include='*.tsx' --include='*.js' --include='*.jsx' \
  --include='*.css' "$pattern" "$@" --exclude-dir=yads || true)

failed=0
while IFS= read -r hit; do
  [ -z "$hit" ] && continue
  file=${hit%%:*}
  rest=${hit#*:}
  text=${rest#*:}
  if ! is_allowed "$file" "$text"; then
    echo "legacy import: $hit"
    failed=1
  fi
done <<<"$hits"

# Every file still living in the legacy folder must be listed.
while IFS= read -r file; do
  [ -z "$file" ] && continue
  if ! is_allowed "$file" ""; then
    echo "legacy file: $file"
    failed=1
  fi
done < <(for dir in "$@"; do
  find "$dir" -path '*/components/ui/*' -type f 2>/dev/null
done | sort)

# Unreviewed visual tokens: raw hex colors, Tailwind primitive color classes and
# dark: variants in app TSX. YADS semantic tokens switch with the theme by
# themselves. Comment lines are skipped (issue numbers look like hex), and so are
# the legacy files listed above, which their owner packet replaces whole.
primitive='(^|[^a-z-])(bg|text|border|ring|fill|stroke|from|via|to|outline|decoration|divide|shadow|accent|caret)-(stone|slate|gray|zinc|neutral|red|orange|amber|yellow|lime|green|emerald|teal|cyan|sky|blue|indigo|violet|purple|fuchsia|pink|rose)-[0-9]{2,3}'
hex="['\"(: ]#([0-9a-fA-F]{3}|[0-9a-fA-F]{4}|[0-9a-fA-F]{6}|[0-9a-fA-F]{8})['\"); ,]"
token_hits=$(grep -rnE --include='*.tsx' -e "$primitive" -e "$hex" -e '(^|[^a-z-])dark:' "$@" --exclude-dir=yads || true)
while IFS= read -r hit; do
  [ -z "$hit" ] && continue
  file=${hit%%:*}
  rest=${hit#*:}
  text=${rest#*:}
  trimmed=${text#"${text%%[![:space:]]*}"}
  case "$trimmed" in //* | '*'* | /'*'*) continue ;; esac
  is_allowed "$file" "" && continue
  echo "unreviewed token: $hit"
  failed=1
done <<<"$token_hits"

# An entry nothing needs any more is stale: drop it, so the list only shrinks.
# Only checked on a full run over src, where every listed file is scanned.
if [ "$*" = "src" ]; then
  for i in "${!allowed_files[@]}"; do
    if [ -z "${used[$i]:-}" ]; then
      echo "stale allowlist entry (nothing needs it): ${allowed_files[$i]} ${allowed_texts[$i]}"
      failed=1
    fi
  done
fi

if [ "$failed" -ne 0 ]; then
  echo "legacy-import-guard: FAIL. Use YADS primitives from src/yads instead." >&2
  exit 1
fi
echo "legacy-import-guard: ok"
