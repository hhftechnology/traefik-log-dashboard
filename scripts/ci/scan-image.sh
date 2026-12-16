#!/usr/bin/env bash
# Scans a built image archive for known vulnerabilities and writes Trivy's
# JSON report.
#
#   scan-image.sh IMAGE.tar REPORT.json
#
# The vulnerability database is downloaded first, trying its mirrors in turn,
# since a registry that does not answer is not a finding. The scan itself runs
# once and is never retried. The exit status is Trivy's: 1 when the image
# holds a HIGH, CRITICAL or UNKNOWN vulnerability, fixable or not. Nothing is
# ignored: the repository keeps no .trivyignore and floors.mjs fails if one
# appears.
#
# Trivy runs from its image, pinned by digest. TRIVY names another command to
# run in its place (used by the tests); SCAN_RETRY_DELAY is the pause, in
# seconds, between database downloads.
set -euo pipefail

if [[ $# -ne 2 ]]; then
  echo "Usage: scan-image.sh IMAGE.tar REPORT.json" >&2
  exit 2
fi

archive=$(realpath "$1")
report_dir=$(dirname "$2")
mkdir -p "$report_dir"
report="$(realpath "$report_dir")/$(basename "$2")"
cache=${TRIVY_CACHE_DIR:-${RUNNER_TEMP:-/tmp}/trivy-cache}
mkdir -p "$cache"
image='aquasec/trivy:0.77.0@sha256:6c905f47039ccead7e05e9c452b9a880e02d5a410d7eb6b70fa71fd9f7f54a36'
mirrors=(mirror.gcr.io/aquasec/trivy-db:2 ghcr.io/aquasecurity/trivy-db:2 mirror.gcr.io/aquasec/trivy-db:2)

if [[ ! -f "$archive" ]]; then
  echo "::error::No image archive at $1" >&2
  exit 2
fi

# The archive, the report folder and the cache are mounted at the same paths
# inside the container, so the arguments read the same either way.
trivy() {
  if [[ -n "${TRIVY:-}" ]]; then
    "$TRIVY" "$@"
    return
  fi
  docker run --rm --user "$(id -u):$(id -g)" -e HOME=/tmp \
    -v "$cache:$cache" -v "$archive:$archive:ro" -v "$(dirname "$report"):$(dirname "$report")" \
    "$image" "$@"
}

downloaded=false
for mirror in "${mirrors[@]}"; do
  if trivy image --cache-dir "$cache" --download-db-only --db-repository "$mirror" --no-progress; then
    downloaded=true
    break
  fi
  echo "::warning::Could not download the vulnerability database from $mirror" >&2
  sleep "${SCAN_RETRY_DELAY:-10}"
done
if [[ $downloaded != true ]]; then
  echo "::error::The vulnerability database could not be downloaded from any mirror, so $(basename "$archive") was not scanned" >&2
  exit 2
fi

status=0
trivy image --cache-dir "$cache" --skip-db-update --skip-java-db-update --offline-scan \
  --input "$archive" --scanners vuln --severity HIGH,CRITICAL,UNKNOWN \
  --exit-code 1 --no-progress --format json --output "$report" || status=$?

if [[ ! -s "$report" ]]; then
  echo "::error::The scan of $(basename "$archive") wrote no report (exit status $status)" >&2
  exit 2
fi

found=$(jq '[.Results[]?.Vulnerabilities[]?] | length' "$report")
if [[ $status -eq 0 && $found -ne 0 ]]; then
  echo "::error::The scan passed but its report lists $found vulnerabilities" >&2
  exit 1
fi
if [[ $status -ne 0 ]]; then
  jq -r '.Results[]? | .Target as $target | .Vulnerabilities[]?
    | "::error::\(.Severity) \(.VulnerabilityID) in \(.PkgName) \(.InstalledVersion) (\($target)); fixed in \(.FixedVersion // "no release yet")"' "$report"
  echo "$(basename "$archive"): $found HIGH, CRITICAL or UNKNOWN vulnerabilities" >&2
  exit "$status"
fi
echo "$(basename "$archive"): no HIGH, CRITICAL or UNKNOWN vulnerabilities"
