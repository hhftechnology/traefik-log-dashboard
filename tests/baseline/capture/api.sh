#!/usr/bin/env bash
# Capture every listed API route of the running baseline stack as normalized
# JSON in tests/baseline/api/. Called by run-stack.sh inside the isolated
# network; the ports and synthetic credentials come from its environment.
set -euo pipefail
here="$(cd "$(dirname "$0")" && pwd)"
out="$here/../api"
raw="$(mktemp -d)"
trap 'rm -rf "$raw"' EXIT
mkdir -p "$out"
# Start clean so a capture dropped from this script cannot linger; alerts.sh
# owns the alerts-* files.
find "$out" -maxdepth 1 -name '*.json' ! -name 'alerts-*' -delete
A="http://127.0.0.1:${AGENT_JSON_PORT}"
C="http://127.0.0.1:${AGENT_CLF_PORT}"
E="http://127.0.0.1:${AGENT_EMPTY_PORT}"
D="http://127.0.0.1:${DASH_PORT}"
N="http://127.0.0.1:${DASH_EMPTY_PORT}"
AUTH=(-H "Authorization: Bearer ${AGENT_TOKEN}")
BAD=(-H "Authorization: Bearer wrong-token")
MOB=(-H "X-API-Key: ${MOBILE_KEY}")
ALK=(-H "X-Alerts-Api-Key: ${ALERTS_KEY}")
JSONH=(-H "Content-Type: application/json")

# cap <name> [--volatile-numbers] -- <curl args...>
cap() {
  local name="$1"; shift
  local flags=()
  while [ $# -gt 0 ] && [ "$1" != "--" ]; do flags+=("$1"); shift; done
  [ $# -gt 0 ] || { echo "cap $name: missing --" >&2; exit 2; }
  shift
  local code
  code=$(curl -sS --max-time 3 -D "$raw/$name.h" -o "$raw/$name.b" -w '%{http_code}' "$@" || true)
  [ -n "$code" ] || code=0
  python3 -I "$here/normalize.py" "$name" "$code" "$raw/$name.h" "$raw/$name.b" "${flags[@]}" > "$out/$name.json"
}

# Agent, called directly.
cap agent-root -- "$A/"
cap agent-logs-status -- "$A/api/logs/status"
cap agent-logs-access -- "${AUTH[@]}" "$A/api/logs/access?lines=5"
cap agent-logs-access-unauthenticated -- "$A/api/logs/access?lines=5"
cap agent-logs-access-wrong-token -- "${BAD[@]}" "$A/api/logs/access?lines=5"
cap agent-logs-access-clf -- "${AUTH[@]}" "$C/api/logs/access?lines=5"
cap agent-logs-access-empty -- "${AUTH[@]}" "$E/api/logs/access?lines=5"
cap agent-logs-error -- "${AUTH[@]}" "$A/api/logs/error?lines=5"
cap agent-logs-error-unauthenticated -- "$A/api/logs/error"
cap agent-logs-get -- "${AUTH[@]}" "$A/api/logs/get"
cap agent-logs-get-file -- "${AUTH[@]}" "$A/api/logs/get?filename=01-access.json.log&lines=3"
# The file name is joined to the configured log path without a check, so a
# relative name reaches a sibling file. Recorded as v3 behaves.
cap agent-logs-get-relative-path -- "${AUTH[@]}" "$A/api/logs/get?filename=../02-access.clf.log&lines=3"
cap agent-logs-stream -- "${AUTH[@]}" "$A/api/logs/stream"
cap agent-logs-stream-unauthenticated -- "$A/api/logs/stream"
cap agent-stream-legacy -- "${AUTH[@]}" "$A/stream"
cap agent-system-logs -- "${AUTH[@]}" "$A/api/system/logs"
cap agent-system-resources --volatile-numbers -- "${AUTH[@]}" "$A/api/system/resources"
cap agent-system-resources-unauthenticated -- "$A/api/system/resources"
cap agent-resources-legacy --volatile-numbers -- "${AUTH[@]}" "$A/resources"
cap agent-notify -- "${AUTH[@]}" "${JSONH[@]}" -X POST -d '{}' "$A/api/notify"
cap agent-notify-unauthenticated -- "${JSONH[@]}" -X POST -d '{}' "$A/api/notify"

# Dashboard server.
cap dashboard-config -- "$D/api/dashboard-config"
cap dashboard-config-json -- "$D/api/dashboard-config.json"
cap runtime-config-js -- "$D/runtime-config.js"
cap dashboard-index -- "$D/"
cap dashboard-invalid-url -- "$D/no-such-page"
cap dashboard-agents -- "$D/api/dashboard/agents"
cap dashboard-agents-no-agents -- "$N/api/dashboard/agents"
cap dashboard-agents-selected -- "$D/api/dashboard/agents/selected"
cap dashboard-agents-check-status -- "${JSONH[@]}" -X POST -d '{"id":"agent-env-baseline-json"}' "$D/api/dashboard/agents/check-status"
cap dashboard-agents-check-status-down -- "${JSONH[@]}" -X POST -d '{"id":"agent-env-baseline-down"}' "$D/api/dashboard/agents/check-status"
cap dashboard-agents-check-status-wrong-agent -- "${JSONH[@]}" -X POST -d '{"id":"no-such-agent"}' "$D/api/dashboard/agents/check-status"
cap dashboard-alerts-webhooks -- "$D/api/dashboard/alerts/webhooks"
cap dashboard-alerts-rules -- "$D/api/dashboard/alerts/rules"
cap dashboard-alerts-history -- "$D/api/dashboard/alerts/history"
cap dashboard-alerts-stats -- "$D/api/dashboard/alerts/stats"
cap dashboard-alerts-webhook-create-unauthenticated -- "${JSONH[@]}" -X POST -d '{"name":"x","type":"webhook","url":"http://127.0.0.1:1/x"}' "$D/api/dashboard/alerts/webhooks"
cap dashboard-alerts-run-unauthenticated -- -X POST "$D/api/dashboard/alerts/run"
cap dashboard-location-status -- "$D/api/location/status"
cap dashboard-location-lookup -- "${JSONH[@]}" -X POST -d '{"ips":["192.0.2.10","2001:db8::1","10.0.0.5"]}' "$D/api/location/lookup"
cap dashboard-location-lookup-invalid -- "${JSONH[@]}" -X POST -d '{"ips":"192.0.2.10"}' "$D/api/location/lookup"
cap dashboard-proxy-logs-access -- -H "X-Agent-Id: agent-env-baseline-json" "$D/api/logs/access?lines=5"
cap dashboard-proxy-logs-status -- -H "X-Agent-Id: agent-env-baseline-json" "$D/api/logs/status"
cap dashboard-proxy-system-resources --volatile-numbers -- -H "X-Agent-Id: agent-env-baseline-json" "$D/api/system/resources"
cap dashboard-proxy-logs-error -- -H "X-Agent-Id: agent-env-baseline-json" "$D/api/logs/error?lines=5"
cap dashboard-proxy-logs-get -- -H "X-Agent-Id: agent-env-baseline-json" "$D/api/logs/get?filename=01-access.json.log&lines=3"
cap dashboard-proxy-logs-stream -- -H "X-Agent-Id: agent-env-baseline-json" "$D/api/logs/stream"
cap dashboard-proxy-system-logs -- -H "X-Agent-Id: agent-env-baseline-json" "$D/api/system/logs"
cap dashboard-proxy-missing-agent-header -- "$D/api/logs/access"
cap dashboard-proxy-wrong-agent -- -H "X-Agent-Id: no-such-agent" "$D/api/logs/access"
cap dashboard-proxy-wrong-token -- -H "X-Agent-Id: agent-env-baseline-denied" "$D/api/logs/access?lines=5"
cap dashboard-proxy-agent-down -- -H "X-Agent-Id: agent-env-baseline-down" "$D/api/logs/access?lines=5"

# Mobile API (needs its key).
cap mobile-agents-unauthenticated -- "$D/api/mobile/agents"
cap mobile-agents-wrong-key -- -H "X-API-Key: wrong-key" "$D/api/mobile/agents"
cap mobile-agents -- "${MOB[@]}" "$D/api/mobile/agents"
cap mobile-agent -- "${MOB[@]}" "$D/api/mobile/agents/agent-env-baseline-json"
cap mobile-agent-wrong-agent -- "${MOB[@]}" "$D/api/mobile/agents/no-such-agent"
cap mobile-agent-geo -- "${MOB[@]}" "$D/api/mobile/agents/agent-env-baseline-json/geo"
cap mobile-config -- "${MOB[@]}" "$D/api/mobile/config"
cap mobile-overview -- "${MOB[@]}" "$D/api/mobile/overview"
cap mobile-alerts-rules -- "${MOB[@]}" "$D/api/mobile/alerts/rules"
cap mobile-alerts-webhooks -- "${MOB[@]}" "$D/api/mobile/alerts/webhooks"
cap mobile-alerts-history -- "${MOB[@]}" "$D/api/mobile/alerts/history"
cap mobile-alerts-stats -- "${MOB[@]}" "$D/api/mobile/alerts/stats"
cap mobile-location-status -- "${MOB[@]}" "$D/api/mobile/location/status"
cap mobile-location-status-unauthenticated -- "$D/api/mobile/location/status"
cap mobile-location-lookup -- "${MOB[@]}" "${JSONH[@]}" -X POST -d '{"ips":["198.51.100.7"]}' "$D/api/mobile/location/lookup"
cap mobile-location-lookup-unauthenticated -- "${JSONH[@]}" -X POST -d '{"ips":["198.51.100.7"]}' "$D/api/mobile/location/lookup"

# Changes, last, on throwaway agents so the screens still see the six above.
body_id() { python3 -I -c 'import json,sys; print(json.load(open(sys.argv[1])).get("id", ""))' "$raw/$1.b" 2>/dev/null || true; }
cap dashboard-agents-create -- "${JSONH[@]}" -X POST \
  -d '{"name":"Baseline temporary","url":"http://127.0.0.1:'"$AGENT_EMPTY_PORT"'","token":"'"$AGENT_TOKEN"'","location":"off-site"}' \
  "$D/api/dashboard/agents"
temp=$(body_id dashboard-agents-create)
cap dashboard-agents-create-invalid -- "${JSONH[@]}" -X POST -d '{"name":""}' "$D/api/dashboard/agents"
cap dashboard-agents-update -- "${JSONH[@]}" -X PATCH -d '{"id":"'"$temp"'","name":"Baseline temporary renamed"}' "$D/api/dashboard/agents"
cap dashboard-agents-update-wrong-agent -- "${JSONH[@]}" -X PATCH -d '{"id":"no-such-agent","name":"x"}' "$D/api/dashboard/agents"
cap dashboard-agents-select -- "${JSONH[@]}" -X POST -d '{"id":"agent-env-baseline-json"}' "$D/api/dashboard/agents/selected"
cap dashboard-agents-select-wrong-agent -- "${JSONH[@]}" -X POST -d '{"id":"no-such-agent"}' "$D/api/dashboard/agents/selected"
cap dashboard-agents-import -- "${JSONH[@]}" -X POST \
  -d '{"agents":[{"name":"Baseline imported","url":"http://127.0.0.1:'"$AGENT_EMPTY_PORT"'","token":"'"$AGENT_TOKEN"'"}]}' \
  "$D/api/dashboard/agents/import"
cap dashboard-agents-import-invalid -- "${JSONH[@]}" -X POST -d '{}' "$D/api/dashboard/agents/import"
cap dashboard-agents-delete -- -X DELETE "$D/api/dashboard/agents?id=$temp"
cap dashboard-agents-delete-wrong-agent -- -X DELETE "$D/api/dashboard/agents?id=no-such-agent"
curl -s --max-time 3 "$D/api/dashboard/agents" | python3 -I -c '
import json, sys
for agent in json.load(sys.stdin):
    if agent.get("name") == "Baseline imported":
        print(agent["id"])' | while read -r id; do
  curl -s -o /dev/null --max-time 3 -X DELETE "$D/api/dashboard/agents?id=$id"
done
