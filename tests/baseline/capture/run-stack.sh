#!/usr/bin/env bash
# Build the v3 agent and CLI, start the baseline stack (three agents, a local
# stub for GeoIP and alert webhooks, two dashboards) on loopback only, and
# capture the API, alerts, CLI and, when a browser is installed, the screens.
#
# The whole run happens in a private user and network namespace that has
# loopback and nothing else, so no request can leave the machine. Data is the
# synthetic fixture set; every credential below is a fixed throwaway value.
#
# Usage: tests/baseline/capture/run-stack.sh [api|alerts|cli|screens ...]
# With no arguments it runs api, alerts and cli, plus screens when
# BASELINE_SCREENS=1. The dashboard must already be built (pnpm run build).
set -euo pipefail
here="$(cd "$(dirname "$0")" && pwd)"
base="$(cd "$here/.." && pwd)"
repo="$(cd "$base/../.." && pwd)"

# Build first, while the network is still there for Go modules. The process
# and network namespaces mean every process started below ends with the run,
# however it ends.
if [ -z "${BASELINE_ISOLATED:-}" ]; then
  python3 -I "$base/fixtures/gen.py"
  mkdir -p "$base/bin"
  (cd "$repo/agent" && go build -trimpath -o "$base/bin/traefik-log-dashboard-agent" ./cmd/agent)
  (cd "$repo/cli" && go build -trimpath -o "$base/bin/traefik-log-dashboard" ./cmd/traefik-log-dashboard)
  exec env BASELINE_ISOLATED=1 unshare --user --map-root-user --net --pid --fork --kill-child -- bash "$0" "$@"
fi

# Refuse to start anything unless loopback is the only network interface.
if ! python3 -I -c 'import socket, sys; sys.exit([n for _, n in socket.if_nameindex()] != ["lo"])'; then
  echo "run-stack.sh: not in an isolated network namespace; start it without BASELINE_ISOLATED" >&2
  exit 1
fi
python3 -I "$here/lo-up.py"
unset HTTP_PROXY HTTPS_PROXY http_proxy https_proxy ALL_PROXY all_proxy NO_PROXY no_proxy

steps=("$@")
if [ ${#steps[@]} -eq 0 ]; then
  steps=(api alerts cli)
  if [ "${BASELINE_SCREENS:-0}" = 1 ]; then steps+=(screens); fi
fi

export AGENT_JSON_PORT=5101 AGENT_CLF_PORT=5102 AGENT_EMPTY_PORT=5103
export STUB_PORT=5400 SLOW_PORT=5401 DOWN_PORT=5199
export DASH_PORT=3100 DASH_EMPTY_PORT=3200
export AGENT_TOKEN=baseline-agent-token MOBILE_KEY=baseline-mobile-key ALERTS_KEY=baseline-alerts-key
# Five minutes after the last fixture line (12:49:55 UTC), so 60-minute
# windows hold every line.
export BASELINE_NOW="${BASELINE_NOW:-2026-01-15T12:55:00Z}"

work="$(mktemp -d)"
export BASELINE_SCRUB_PATHS="$work:$repo"
pids=()
cleanup() {
  for p in "${pids[@]}"; do kill "$p" 2>/dev/null || true; done
  wait 2>/dev/null || true
  if [ -n "${BASELINE_KEEP_LOGS:-}" ]; then cp "$work"/*.log "$BASELINE_KEEP_LOGS"/ 2>/dev/null || true; fi
  rm -rf "$work"
}
trap cleanup EXIT

F="$base/fixtures"
agent() { # agent <port> <access-log> <error-log> <monitoring>
  mkdir -p "$work/agent-$1"
  PORT="$1" TRAEFIK_LOG_DASHBOARD_ACCESS_PATH="$2" TRAEFIK_LOG_DASHBOARD_ERROR_PATH="$3" \
    TRAEFIK_LOG_DASHBOARD_AUTH_TOKEN="$AGENT_TOKEN" TRAEFIK_LOG_DASHBOARD_SYSTEM_MONITORING="$4" \
    POSITION_FILE="$work/agent-$1/.position" \
    "$base/bin/traefik-log-dashboard-agent" > "$work/agent-$1.log" 2>&1 &
  pids+=($!)
}
agent "$AGENT_JSON_PORT" "$F/01-access.json.log" "$F/03-traefik.log" true
agent "$AGENT_CLF_PORT" "$F/02-access.clf.log" "$F/00-empty.log" false
agent "$AGENT_EMPTY_PORT" "$F/00-empty.log" "$F/00-empty.log" true

export RECEIVED="$work/received.jsonl"
node "$here/stub-server.mjs" "$STUB_PORT" "$SLOW_PORT" "http://127.0.0.1:$AGENT_JSON_PORT" 8000 "$RECEIVED" \
  > "$work/stub.log" 2>&1 &
pids+=($!)

dashboard() { # dashboard <port> <name> [extra env...]
  mkdir -p "$work/$2"
  (cd "$repo/dashboard" && exec env PORT="$1" DATA_DIR="$work/$2" NODE_ENV=production \
    GEOIP_PROVIDER_BASE_URL="http://127.0.0.1:$STUB_PORT/geo" ALERT_ALLOW_PRIVATE_WEBHOOKS=true \
    MOBILE_API_KEY="$MOBILE_KEY" ALERTS_API_KEY="$ALERTS_KEY" SHOW_DEMO_PAGE=true \
    "${@:3}" node -r "$here/preload.cjs" dist-server/index.js > "$work/$2.log" 2>&1) &
  pids+=($!)
}
u="http://127.0.0.1"
dashboard "$DASH_PORT" dash-main \
  AGENT_1_ID=agent-env-baseline-json AGENT_1_NAME="Baseline JSON" AGENT_1_URL="$u:$AGENT_JSON_PORT" AGENT_1_TOKEN="$AGENT_TOKEN" \
  AGENT_2_ID=agent-env-baseline-clf AGENT_2_NAME="Baseline CLF" AGENT_2_URL="$u:$AGENT_CLF_PORT" AGENT_2_TOKEN="$AGENT_TOKEN" \
  AGENT_3_ID=agent-env-baseline-empty AGENT_3_NAME="Baseline empty" AGENT_3_URL="$u:$AGENT_EMPTY_PORT" AGENT_3_TOKEN="$AGENT_TOKEN" \
  AGENT_4_ID=agent-env-baseline-slow AGENT_4_NAME="Baseline slow" AGENT_4_URL="$u:$SLOW_PORT" AGENT_4_TOKEN="$AGENT_TOKEN" \
  AGENT_5_ID=agent-env-baseline-down AGENT_5_NAME="Baseline down" AGENT_5_URL="$u:$DOWN_PORT" AGENT_5_TOKEN="$AGENT_TOKEN" \
  AGENT_6_ID=agent-env-baseline-denied AGENT_6_NAME="Baseline denied" AGENT_6_URL="$u:$AGENT_JSON_PORT" AGENT_6_TOKEN=wrong-token
dashboard "$DASH_EMPTY_PORT" dash-empty DASHBOARD_AGENTS_ENV_ONLY=true

wait_for() { # wait_for <url>
  for _ in $(seq 1 60); do
    if curl -s -o /dev/null --max-time 1 "$1"; then return 0; fi
    sleep 0.5
  done
  echo "not ready: $1" >&2
  tail -n 20 "$work"/*.log >&2
  return 1
}
for p in "$AGENT_JSON_PORT" "$AGENT_CLF_PORT" "$AGENT_EMPTY_PORT" "$STUB_PORT" "$DASH_PORT" "$DASH_EMPTY_PORT"; do
  wait_for "$u:$p/"
done
sleep 2

for step in "${steps[@]}"; do
  case "$step" in
    api) bash "$here/api.sh" ;;
    alerts) bash "$here/alerts.sh" ;;
    cli) bash "$here/cli.sh" ;;
    screens) (cd "$here" && ./node_modules/.bin/playwright test --config playwright.config.ts) ;;
    *) echo "unknown step: $step" >&2; exit 2 ;;
  esac
done
