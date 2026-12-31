#!/usr/bin/env bash
# Capture the terminal UI as plain text at 80, 120 and 200 columns (100 rows,
# tall enough that the dashboard view does not scroll) for each of its three
# views (1 dashboard, 2 access logs, 3 error logs):
#   demo         started with --demo
#   live         live against the baseline agent
#   demo-toggle  live, then demo data switched on with the d key
# Tab cycles the same three views, so it is not captured separately.
# The clock and the machine panel (CPU, memory, disk) differ per run and per
# host, so their digits become # and their bars become empty, keeping widths.
# Writes tests/baseline/cli/.
set -euo pipefail
here="$(cd "$(dirname "$0")" && pwd)"
out="$here/../cli"
bin="$here/../bin/traefik-log-dashboard"
mkdir -p "$out"
# Start clean so a capture dropped from this script cannot linger.
find "$out" -maxdepth 1 -name '*.txt' -delete
sock="baseline-$$"
trap 'tmux -L "$sock" kill-server 2>/dev/null || true' EXIT

# settle <file>: capture the pane until two captures in a row match (max 10 s),
# then write it with the per-run parts masked.
settle() {
  local prev="" cur="" i
  for i in $(seq 1 20); do
    cur="$(tmux -L "$sock" capture-pane -p -t cli)"
    if [ -n "$prev" ] && [ "$cur" = "$prev" ]; then break; fi
    prev="$cur"
    sleep 0.5
  done
  printf '%s\n' "$cur" | python3 -I -c '
import re, sys
machine = False
for line in sys.stdin.read().splitlines():
    line = re.sub(r"(Last updated: )\d\d:\d\d:\d\d", r"\g<1>##:##:##", line.rstrip())
    if "CPU Usage" in line:
        machine = True
    elif "1: Dashboard" in line:
        machine = False
    if machine:
        line = re.sub(r"\d", "#", line).replace("\u2588", "\u2591")
    print(line)' > "$1"
}

shot() { # shot <mode> <width> <key to press first, or -> <cmd...>
  local mode="$1" width="$2" key="$3"; shift 3
  tmux -L "$sock" kill-server 2>/dev/null || true
  tmux -L "$sock" new-session -d -s cli -x "$width" -y 100 "$@"
  sleep 3
  if [ "$key" != - ]; then
    tmux -L "$sock" send-keys -t cli "$key"
    sleep 1
  fi
  for view in 1 2 3; do
    tmux -L "$sock" send-keys -t cli "$view"
    sleep 0.5
    settle "$out/$mode-view$view-${width}col.txt"
  done
  tmux -L "$sock" send-keys -t cli q
  sleep 0.5
}

live=(env TERM=xterm-256color AGENT_URL="http://127.0.0.1:${AGENT_JSON_PORT}"
  AGENT_TOKEN="${AGENT_TOKEN}" REFRESH_INTERVAL=60s "$bin")
for width in 80 120 200; do
  shot demo "$width" - env TERM=xterm-256color "$bin" --demo
  shot live "$width" - "${live[@]}"
  shot demo-toggle "$width" d "${live[@]}"
done
# Run by its bare name so the usage text does not carry this machine's path.
(cd "$(dirname "$bin")" && PATH=".:$PATH" traefik-log-dashboard --version) > "$out/version.txt" 2>&1 || true
(cd "$(dirname "$bin")" && PATH=".:$PATH" traefik-log-dashboard -h) > "$out/help.txt" 2>&1 || true
