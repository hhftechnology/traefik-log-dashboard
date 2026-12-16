#!/usr/bin/env bash
# Tests scripts/ci/scan-image.sh with a fake Trivy: the database download
# moves on to the next mirror, the scan runs once and is never retried, its
# findings fail the script unless an exception lists them, and an unused
# exception fails too.
set -euo pipefail

root=$(cd "$(dirname "$0")/../.." && pwd)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
failures=0

# The fake records each call and answers as FAKE_DOWNLOADS and FAKE_SCAN say:
# FAKE_DOWNLOADS lists one result per download attempt (ok or fail), and
# FAKE_SCAN is clean, findings or broken.
cat >"$work/trivy" <<'FAKE'
#!/usr/bin/env bash
echo "$*" >>"$FAKE_LOG"
if [[ " $* " == *" --download-db-only "* ]]; then
  attempt=$(grep -c -- '--download-db-only' "$FAKE_LOG")
  read -r -a results <<<"$FAKE_DOWNLOADS"
  [[ ${results[attempt - 1]:-fail} == ok ]]
  exit
fi
output=''
while [[ $# -gt 0 ]]; do
  if [[ $1 == --output ]]; then output=$2; fi
  shift
done
case "$FAKE_SCAN" in
  clean) echo '{"Results":[{"Target":"image","Vulnerabilities":null}]}' >"$output" ;;
  findings)
    echo '{"Results":[{"Target":"node_modules/lodash/package.json","Vulnerabilities":[{"VulnerabilityID":"CVE-2020-8203","PkgName":"lodash","InstalledVersion":"4.17.15","FixedVersion":"4.17.19","Severity":"HIGH"}]}]}' >"$output"
    exit 1 ;;
  broken) exit 1 ;;
esac
FAKE
chmod +x "$work/trivy"
touch "$work/image.tar"
echo '{"exceptions":[]}' >"$work/none.json"
entry() { printf '{"exceptions":[{"check":"images","key":"%s","expires":"%s","approvedBy":"","until":"T0.0"}]}\n' "$1" "$2"; }
entry 'image: CVE-2020-8203 lodash@4.17.15' 2999-12-31 >"$work/listed.json"
entry 'image: CVE-2020-8203 lodash@4.17.15' 2000-01-01 >"$work/lapsed.json"
entry 'other: CVE-2020-8203 lodash@4.17.15' 2999-12-31 >"$work/other.json"

run() {
  local name=$1 downloads=$2 scan=$3 want=$4 exceptions=${5:-none} status=0
  : >"$work/log"
  rm -f "$work/report.json"
  TRIVY="$work/trivy" FAKE_LOG="$work/log" FAKE_DOWNLOADS="$downloads" FAKE_SCAN="$scan" \
    SCAN_RETRY_DELAY=0 TRIVY_CACHE_DIR="$work/cache" SCAN_EXCEPTIONS="$work/$exceptions.json" \
    "$root/scripts/ci/scan-image.sh" "$work/image.tar" "$work/report.json" >"$work/out" 2>&1 || status=$?
  if [[ $status -ne $want ]]; then
    echo "FAIL $name: exit status $status, want $want" >&2
    sed 's/^/  /' "$work/out" >&2
    failures=$((failures + 1))
    return 1
  fi
  echo "ok   $name"
}

scans() { grep -c -- '--input' "$work/log" || true; }
fail() { echo "FAIL $1" >&2; failures=$((failures + 1)); }

run 'a clean image passes' 'ok' clean 0 || true
if run 'a finding fails the scan' 'ok' findings 1; then
  grep -q 'image: CVE-2020-8203 lodash@4.17.15 (HIGH)' "$work/out" || fail 'the finding was not reported'
  [[ $(scans) -eq 1 ]] || fail 'the failing scan was retried'
fi
if run 'a listed finding passes and is still reported' 'ok' findings 0 listed; then
  grep -q 'excepted until 2999-12-31' "$work/out" || fail 'the excepted finding was not reported'
fi
run 'a lapsed exception fails' 'ok' findings 1 lapsed || true
run 'an exception for another image does not apply' 'ok' findings 1 other || true
if run 'an exception that matches nothing fails' 'ok' clean 1 listed; then
  grep -q 'matches no finding' "$work/out" || fail 'the unused exception was not named'
fi
if run 'the download moves on to the next mirror' 'fail ok' clean 0; then
  grep -q 'ghcr.io/aquasecurity/trivy-db:2' "$work/log" || fail 'the second mirror was not tried'
fi
if run 'no database means no scan' 'fail fail fail' clean 2; then
  [[ $(scans) -eq 0 ]] || fail 'an image was scanned without a database'
fi
if run 'a scan that writes no report fails and is not retried' 'ok' broken 2; then
  [[ $(scans) -eq 1 ]] || fail 'the broken scan was retried'
fi
if run 'the scan reads the archive offline with the severity floor' 'ok' clean 0; then
  scan_args=$(grep -- '--input' "$work/log")
  grep -q -- '--skip-db-update.*--offline-scan.*--severity HIGH,CRITICAL,UNKNOWN --exit-code 1' <<<"$scan_args" ||
    fail 'the scan arguments changed'
fi

if [[ $failures -ne 0 ]]; then
  echo "$failures scan-image test(s) failed" >&2
  exit 1
fi
echo 'scan-image tests passed'
