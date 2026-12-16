#!/usr/bin/env bash
# Creates the GitHub release for a version tag. The notes are the changelog's
# section for the version, then the image names and where the CLI binaries
# are, then the pull requests GitHub lists for the range. Every file in dist/
# is attached.
#
# Needs: GH_TOKEN, TAG (vX.Y.Z), VERSION (X.Y.Z), OWNER (registry owner).
set -euo pipefail

: "${TAG:?TAG is required}"
: "${VERSION:?VERSION is required}"
: "${OWNER:?OWNER is required}"
CHANGELOG="${CHANGELOG:-CHANGELOG.md}"

if gh release view "$TAG" >/dev/null 2>&1; then
  echo "The release $TAG already exists; nothing to do."
  exit 0
fi

section="$(awk -v v="$VERSION" '
  $0 ~ "^## \\[" v "\\]" { keep = 1; next }
  keep && /^## \[/       { exit }
  keep && /^\[[^]]+\]: / { exit }
  keep                   { print }
' "$CHANGELOG")"

if [[ -z "${section//[[:space:]]/}" ]]; then
  echo "$CHANGELOG has no section for $VERSION; the release is not created."
  exit 1
fi

notes="$(mktemp)"
{
  printf '%s\n\n' "$section"
  printf '## Images\n\n'
  printf -- '- `ghcr.io/%s/traefik-log-dashboard:%s`\n' "$OWNER" "$VERSION"
  printf -- '- `ghcr.io/%s/traefik-log-dashboard-agent:%s`\n' "$OWNER" "$VERSION"
  printf -- '- `docker.io/hhftechnology/traefik-log-dashboard:%s`\n' "$VERSION"
  printf -- '- `docker.io/hhftechnology/traefik-log-dashboard-agent:%s`\n\n' "$VERSION"
  printf '## CLI\n\n'
  printf 'The CLI binaries for Linux, macOS, Windows and FreeBSD are attached below, each with a `.sha256` checksum file.\n'
} > "$notes"

shopt -s nullglob
assets=(dist/*)
gh release create "$TAG" --verify-tag --title "$TAG" \
  --notes-file "$notes" --generate-notes "${assets[@]}"
