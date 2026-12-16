#!/usr/bin/env bash
# Check that the v3 baseline captures are complete and clean. Prints one line
# per problem and exits non-zero with the number of problems.
#
#   tests/baseline/capture/check-captures.sh             API, alerts and CLI
#   tests/baseline/capture/check-captures.sh --screens   also the screens
#
# Screens are checked in SCREENS_DIR (default tests/baseline/out/screens):
# every manifest row, in light and dark, at 390, 1280 and 1920 pixels, needs a
# PNG and its accessibility tree.
set -uo pipefail
here="$(cd "$(dirname "$0")" && pwd)"
base="$(cd "$here/.." && pwd)"
screens_dir="${SCREENS_DIR:-$base/out/screens}"
fail=0
problem() { echo "FAIL $*"; fail=$((fail + 1)); }

json_ok() { python3 -I -c 'import json,sys; json.load(open(sys.argv[1]))' "$1" 2>/dev/null; }

# Fixtures: the generator must still write the exact files the captures used.
if ! (cd "$base/fixtures" && sha256sum --quiet -c SHA256SUMS >/dev/null 2>&1); then
  problem "fixtures do not match fixtures/SHA256SUMS (run fixtures/gen.py)"
fi

# API: every capture that routes.tsv lists for a route, and nothing else.
# routes.tsv is written from the source, not from api.sh, so a route that no
# script captures shows up here; routes.py checks routes.tsv against the source.
api_names=$(awk -F'\t' '!/^#/ && NF >= 4 && $4 !~ /^-/ { n = split($4, c, ","); for (i = 1; i <= n; i++) print c[i] }' "$here/routes.tsv" | sort -u)
[ -n "$api_names" ] || problem "routes.tsv lists no captures"
for name in $api_names; do
  f="$base/api/$name.json"
  if [ ! -s "$f" ]; then problem "api/$name.json missing"; continue; fi
  json_ok "$f" || { problem "api/$name.json is not JSON"; continue; }
  python3 -I -c 'import json,sys; d=json.load(open(sys.argv[1])); sys.exit(0 if isinstance(d.get("status"), int) and d["status"] > 0 else 1)' "$f" \
    || problem "api/$name.json has no HTTP status (route did not answer)"
done
for f in "$base"/api/*.json; do
  [ -e "$f" ] || continue
  name="$(basename "$f" .json)"
  grep -qxF "$name" <<<"$api_names" || problem "api/$name.json is not listed in routes.tsv (left from an older run?)"
done
if [ -d "$base/../../agent" ] && [ -d "$base/../../dashboard/server" ]; then
  while read -r line; do problem "routes: $line"; done < <(python3 -I "$here/routes.py" "$base/../..")
fi

# Alerts: one payload file per webhook test and per rule run. Each webhook
# test reaches its own channel; each rule test and the scheduler run reach
# all three.
for name in webhook-test-discord webhook-test-telegram webhook-test-generic \
            rule-test-threshold rule-test-interval scheduler-run; do
  f="$base/alerts/$name.json"
  if [ ! -s "$f" ]; then problem "alerts/$name.json missing"; continue; fi
  json_ok "$f" || { problem "alerts/$name.json is not JSON"; continue; }
  case "$name" in
    webhook-test-*) channels="${name#webhook-test-}" ;;
    *) channels="discord telegram generic" ;;
  esac
  for ch in $channels; do
    python3 -I -c 'import json,sys; d=json.load(open(sys.argv[1])); sys.exit(0 if isinstance(d, list) and any(i.get("channel")==sys.argv[2] for i in d) else 1)' \
      "$f" "$ch" 2>/dev/null || problem "alerts/$name.json has no $ch payload"
  done
done
for f in "$base"/alerts/*.json; do
  [ -e "$f" ] || continue
  case "$(basename "$f" .json)" in
    webhook-test-discord|webhook-test-telegram|webhook-test-generic|rule-test-threshold|rule-test-interval|scheduler-run) ;;
    *) problem "alerts/$(basename "$f") is not an expected capture (left from an older run?)" ;;
  esac
done

# CLI: three views, three widths, three modes, plus version and help.
cli_expected="version.txt help.txt"
for mode in demo live demo-toggle; do
  for view in 1 2 3; do
    for width in 80 120 200; do
      f="$base/cli/$mode-view$view-${width}col.txt"
      cli_expected="$cli_expected $(basename "$f")"
      if [ ! -s "$f" ]; then problem "cli/$(basename "$f") missing or empty"; continue; fi
      python3 -I -c 'import sys; sys.exit(any(len(l) > int(sys.argv[2]) for l in open(sys.argv[1], encoding="utf-8", errors="replace").read().splitlines()))' "$f" "$width" \
        || problem "cli/$(basename "$f") has lines wider than $width"
    done
  done
done
for f in version.txt help.txt; do [ -s "$base/cli/$f" ] || problem "cli/$f missing or empty"; done
for f in "$base"/cli/*; do
  [ -e "$f" ] || continue
  tr " " "\n" <<<"$cli_expected" | grep -qxF -- "$(basename "$f")" || problem "cli/$(basename "$f") is not an expected capture (left from an older run?)"
done
# Each view must fit the pane: the dashboard view shows its header line.
for f in "$base"/cli/*view1-*col.txt; do
  [ -e "$f" ] || continue
  grep -q 'Traefik' "$f" || problem "cli/$(basename "$f") has scrolled past its header"
done
# The clock and the machine panel must be masked.
for f in "$base"/cli/*.txt; do
  [ -e "$f" ] || continue
  grep -qE 'Last updated: [0-9]' "$f" && problem "cli/$(basename "$f") shows the clock"
  grep -qE '[0-9]+ cores|[0-9.]+ GB / [0-9.]+ GB' "$f" && problem "cli/$(basename "$f") shows machine figures"
done

# Screens, when asked for.
if [ "${1:-}" = "--screens" ]; then
  while IFS=$'\t' read -r id _rest; do
    case "$id" in ''|\#*|id) continue ;; esac
    for theme in light dark; do
      for width in 390 1280 1920; do
        stem="$screens_dir/${id}__${theme}__${width}"
        [ -s "$stem.png" ] || problem "screens/${id}__${theme}__${width}.png missing"
        [ -s "$stem.aria.txt" ] || problem "screens/${id}__${theme}__${width}.aria.txt missing"
      done
    done
  done < "$here/manifest.tsv"
fi

# No synthetic credential may survive normalization into a committed capture.
leaks=$(grep -rlE 'baseline-(agent|mobile|alerts)-key|baseline-agent-token' "$base/api" "$base/alerts" "$base/cli" 2>/dev/null)
for f in $leaks; do problem "${f#"$base"/} contains a credential value"; done
# Nor may a path from the machine that made it.
paths=$(grep -rlE '(/home/|/root/|/Users/|/tmp/|/var/folders/|/workspace/|/mnt/|/opt/|[A-Za-z]:\\\\Users)' "$base/api" "$base/alerts" "$base/cli" 2>/dev/null)
for f in $paths; do problem "${f#"$base"/} contains a local path"; done

echo "check-captures: $fail problem(s)"
exit $((fail > 255 ? 255 : fail))
