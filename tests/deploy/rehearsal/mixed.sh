#!/usr/bin/env bash
# Rehearses mixed v3 and v4 pairs (T21.4 steps 4 and 5) on the Compose
# layout, after a v3 seed:
#
#   v4-dashboard-first  the v4 dashboard with the pinned v3 agent
#   v4-agent-first      the pinned v3 dashboard with the v4 agent
#
# For each order it records what each side reports about the other (agent
# health, check-status, logs), checks that neither side writes the other's
# state, that nothing restarts in a loop and that every v3 file the v4 side
# could reach is unchanged. With CLI binaries it also runs the v4 CLI
# against the v3 agent and the v3 CLI against the v4 agent and records the
# handshake. The messages go to the evidence folder (messages.txt).
#
#   mixed.sh [--order v4-dashboard-first|v4-agent-first|all] [--evidence DIR]
#
# TLD_CLI_V4 and TLD_CLI_V3 name CLI binaries; when unset and Go is
# installed, they are built from cli/ and from the v3.1.1 tag (which must
# be fetched). Needs what lib.sh lists. Exit status 1 when any check failed.
set -euo pipefail

orders=(v4-dashboard-first v4-agent-first)
while [[ $# -gt 0 ]]; do
  case $1 in
    --order) [[ $2 == all ]] || orders=("$2"); shift 2 ;;
    --evidence) export TLD_REHEARSAL_EVIDENCE=$2; shift 2 ;;
    -h | --help) sed -n '2,20p' "$0"; exit 0 ;;
    *) echo "unknown argument $1" >&2; exit 2 ;;
  esac
done

# shellcheck source=tests/deploy/rehearsal/lib.sh
source "$(dirname "${BASH_SOURCE[0]}")/lib.sh"
# shellcheck source=tests/deploy/rehearsal/v3-seed.sh
source "$rh_dir/v3-seed.sh"

cli_dir=$(mktemp -d)
trap 'rm -rf "$cli_dir"' EXIT
build_clis() {
  cli_v4=${TLD_CLI_V4:-} cli_v3=${TLD_CLI_V3:-}
  command -v go >/dev/null || return 0
  if [[ -z $cli_v4 ]]; then
    (cd "$root/cli" && go build -o "$cli_dir/cli-v4" ./cmd/traefik-log-dashboard) && cli_v4=$cli_dir/cli-v4
  fi
  if [[ -z $cli_v3 ]] && git -C "$root" rev-parse -q --verify 'v3.1.1^{commit}' >/dev/null; then
    mkdir -p "$cli_dir/v3"
    git -C "$root" archive v3.1.1 cli | tar -x -C "$cli_dir/v3"
    (cd "$cli_dir/v3/cli" && go build -o "$cli_dir/cli-v3" ./cmd/traefik-log-dashboard) && cli_v3=$cli_dir/cli-v3
  fi
  return 0
}

msg() { echo "$*" >>"$work/messages.txt"; }

# run_tui BINARY ARGS...: a terminal program under script(1) for a few
# seconds; prints what it showed, without escape codes.
run_tui() {
  local out
  out=$(TERM=xterm-256color timeout 12 script -qec "stty cols 120 rows 40; $(printf '%q ' "$@")" /dev/null 2>&1 || true)
  sed -e 's/\x1b\[[0-9;?]*[a-zA-Z]//g' -e 's/\x1b[()][A-Z0-9]//g' -e 's/\r/\n/g' <<<"$out" | grep -v '^\s*$' | head -40
}

order_v4_dashboard_first() {
  local h code logs vol_before vol_after
  vol_before=$(bash "$rh_dir/manifest.sh" --volume "${project}_dashboard-data")
  dc3 up -d --no-deps traefik-agent >/dev/null 2>&1
  wait_http "$(agent_url)/api/logs/status" 60 || fail "$rh_name: v3 agent did not start"
  dc4 up -d --no-deps traefik-dashboard >/dev/null 2>&1
  wait_healthy traefik-dashboard 60 || fail "$rh_name: v4 dashboard not healthy beside a v3 agent"
  v4_setup || fail "$rh_name: v4 setup"
  sleep 20
  h=$(v4_get /agents/agent-1/health)
  code=$(jq -r '.code // .status // empty' <<<"$h")
  logs=$(dc4 logs --no-color traefik-dashboard 2>&1 | grep -iE 'incompatib|agent' | grep -v '"msg":"request"' | tail -5)
  msg "## v4 dashboard + v3 agent"
  msg "agent health: $h"
  msg "dashboard log: $logs"
  if grep -q incompatible <<<"$h$logs"; then
    ok "$rh_name: the v4 dashboard names the v3 agent incompatible: $(jq -r '.message // empty' <<<"$h" | head -1)"
  else fail "$rh_name: no explicit incompatibility from the v4 dashboard" "$h"; fi
  if [[ $(curl -s -o /dev/null -w '%{http_code}' --max-time 5 "$(v4_url)/health/ready") == 200 ]]; then
    ok "$rh_name: the v4 dashboard stays ready (an agent never makes it unready, #216)"
  else fail "$rh_name: v4 dashboard not ready"; fi
  sleep 30
  if [[ $(restarts traefik-dashboard) == 0 && $(restarts traefik-agent) == 0 ]]; then ok "$rh_name: no restarts on either side after 50 s"
  else fail "$rh_name: restarts: dashboard $(restarts traefik-dashboard), agent $(restarts traefik-agent)"; fi
  if [[ -n ${cli_v4:-} ]]; then
    local out rc=0
    out=$(AGENT_URL=$(agent_url) AGENT_TOKEN=$agent_token timeout 15 "$cli_v4" 2>&1 </dev/null) || rc=$?
    msg "v4 CLI against the v3 agent (exit $rc): $out"
    if [[ $rc != 0 ]] && grep -q 'older than v4' <<<"$out"; then ok "$rh_name: the v4 CLI refuses the v3 agent (exit $rc): $out"
    else fail "$rh_name: v4 CLI against the v3 agent" "exit $rc: $out"; fi
  else note "no v4 CLI binary; CLI check skipped"; fi
  dc4 stop --timeout 30 traefik-dashboard >/dev/null 2>&1
  dc3 stop --timeout 30 traefik-agent >/dev/null 2>&1
  vol_after=$(bash "$rh_dir/manifest.sh" --volume "${project}_dashboard-data")
  same_manifest "$rh_name v3 dashboard volume beside the v4 dashboard" "$vol_before" "$vol_after"
}

order_v4_agent_first() {
  local st logs hist pos_before pos_after
  pos_before=$(bash "$rh_dir/manifest.sh" "$work/data/positions")
  dc4 up -d --no-deps traefik-agent >/dev/null 2>&1
  wait_healthy traefik-agent 60 || fail "$rh_name: v4 agent not healthy"
  dc3 up -d --no-deps traefik-dashboard >/dev/null 2>&1
  wait_http "$(v3_url)/api/dashboard/agents" 120 || fail "$rh_name: v3 dashboard did not start"
  write_lines 1001 1050
  st=$(v3_post /api/dashboard/agents/check-status "{\"id\":\"$v3_agent_a\"}")
  sleep 75
  hist=$(v3_get /api/dashboard/alerts/history | jq -c '[.[] | {status, error_message}]')
  logs=$(dc4 logs --no-color traefik-agent 2>&1 | grep -viE '"level":"DEBUG"' | tail -8)
  msg "## v3 dashboard + v4 agent"
  msg "v3 check-status: $st"
  msg "v3 alert history: $hist"
  msg "v4 agent log: $logs"
  ok "$rh_name: recorded what the v3 dashboard sees of the v4 agent: check-status $(jq -c '{status, online, error} | with_entries(select(.value != null))' <<<"$st" 2>/dev/null || echo "$st")"
  if [[ $(restarts traefik-dashboard) == 0 && $(restarts traefik-agent) == 0 ]]; then ok "$rh_name: no restarts on either side after 75 s"
  else fail "$rh_name: restarts: dashboard $(restarts traefik-dashboard), agent $(restarts traefik-agent)"; fi
  if [[ -n ${cli_v3:-} ]]; then
    local out since reqs
    since=$(date -u +%FT%TZ)
    out=$(AGENT_URL=$(agent_url) AGENT_TOKEN=$agent_token run_tui "$cli_v3" --url "$(agent_url)")
    reqs=$(docker logs --since "$since" "$(cid traefik-agent)" 2>&1 | grep -E 'GET /api/' | sed 's/.*logger.go:[0-9]*: //' | sort | uniq -c)
    msg "v3 CLI against the v4 agent (screen): $out"
    msg "v3 CLI requests the v4 agent logged: $reqs"
    ok "$rh_name: recorded the v3 CLI against the v4 agent: $(tr '\n' ';' <<<"$reqs" | tr -s ' ')"
  else note "no v3 CLI binary; CLI check skipped"; fi
  dc3 stop --timeout 30 traefik-dashboard >/dev/null 2>&1
  dc4 stop --timeout 30 traefik-agent >/dev/null 2>&1
  pos_after=$(bash "$rh_dir/manifest.sh" "$work/data/positions")
  same_manifest "$rh_name v3 agent folder beside the v4 agent" "$pos_before" "$pos_after"
}

build_clis
for o in "${orders[@]}"; do
  rh_start "mixed_${o//-/_}" compose
  if v3_seed --no-alert; then "order_${o//-/_}"; fi
  evidence "$rh_name/messages.txt" <"$work/messages.txt" 2>/dev/null || true
  rh_end
done
echo "== mixed rehearsal: $failures failed check(s)"
[[ $failures -eq 0 ]]
