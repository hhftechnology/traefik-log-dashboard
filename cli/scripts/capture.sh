#!/usr/bin/env bash
# Redraws the README picture, assets/screenshots/cli-dashboard.svg, from the
# dashboard view with the synthetic test fixtures (no real logs or hosts).
# It needs only the Go toolchain: TestREADMECapture renders the view in true
# colour and the in-repo converter (internal/ansisvg) writes the SVG.
#
# Usage (from cli/): bash scripts/capture.sh
# Review the new picture by eye before committing it.
set -euo pipefail

cd "$(dirname "$0")/.."
go test ./internal/model -run '^TestREADMECapture$' -count=1 -update
go test ./internal/model -run '^TestREADMECapture$' -count=1
echo "Wrote ../assets/screenshots/cli-dashboard.svg"
