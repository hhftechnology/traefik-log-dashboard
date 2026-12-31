#!/usr/bin/env bash
# Create alert webhooks and rules through the dashboard API, trigger them, and
# store the payloads the local receiver got, normalized, in
# tests/baseline/alerts/. Called by run-stack.sh inside the isolated network.
set -euo pipefail
here="$(cd "$(dirname "$0")" && pwd)"
out="$here/../alerts"
api="$here/../api"
mkdir -p "$out" "$api"
# Start clean so a capture dropped from this script cannot linger.
find "$out" -maxdepth 1 -name '*.json' -delete
find "$api" -maxdepth 1 -name 'alerts-*.json' -delete
D="http://127.0.0.1:${DASH_PORT}/api/dashboard/alerts"
HOOK="http://127.0.0.1:${STUB_PORT}/hook"
H=(-H "Content-Type: application/json" -H "X-Alerts-Api-Key: ${ALERTS_KEY}")
raw="$(mktemp -d)"
trap 'rm -rf "$raw"' EXIT

post() { # post <capture-name> <path> <json> -> prints body
  local code
  code=$(curl -sS --max-time 10 -D "$raw/$1.h" -o "$raw/$1.b" -w '%{http_code}' "${H[@]}" -X POST -d "$3" "$D$2")
  python3 -I "$here/normalize.py" "$1" "$code" "$raw/$1.h" "$raw/$1.b" > "$api/$1.json"
  cat "$raw/$1.b"
}

# collect <name> <expected>: wait until the receiver has <expected> payloads
# (up to 20 s), then move what it got since the last call into one file. The
# file is moved before it is read, and the stub reopens it by path, so a late
# payload lands in the next batch instead of being lost.
collect() {
  local i=0
  while [ "$(wc -l 2>/dev/null < "$RECEIVED" || echo 0)" -lt "$2" ] && [ $i -lt 40 ]; do
    sleep 0.5; i=$((i + 1))
  done
  sleep 0.5
  mv "$RECEIVED" "$RECEIVED.batch" 2>/dev/null || : > "$RECEIVED.batch"
  python3 -I - "$RECEIVED.batch" "$out/$1.json" <<'PY'
import json, re, sys
src, dst = sys.argv[1], sys.argv[2]
iso = re.compile(r"\d{4}-\d{2}-\d{2}[T ]\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:Z|[+-]\d{2}:?\d{2})?")
local = re.compile(r"\d{1,2}/\d{1,2}/\d{4},? \d{1,2}:\d{2}(?::\d{2})?(?: ?[AP]M)?")
uuid = re.compile(r"[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}")
def scrub(v):
    if isinstance(v, dict):
        return {k: scrub(x) for k, x in sorted(v.items())}
    if isinstance(v, list):
        return [scrub(x) for x in v]
    if isinstance(v, str):
        return uuid.sub("<uuid>", local.sub("<time>", iso.sub("<time>", v)))
    return v
with open(src) as fh:
    items = [scrub(json.loads(line)) for line in fh if line.strip()]
items.sort(key=lambda item: (item["channel"], json.dumps(item["body"], sort_keys=True)))
with open(dst, "w") as fh:
    json.dump(items, fh, indent=2, sort_keys=True, ensure_ascii=False)
    fh.write("\n")
PY
}

send() { # send <capture-name> <method> <path> <json-or-empty>
  local code data=()
  [ -n "$4" ] && data=(-d "$4")
  code=$(curl -sS --max-time 10 -D "$raw/$1.h" -o "$raw/$1.b" -w '%{http_code}' "${H[@]}" -X "$2" "${data[@]}" "$D$3")
  python3 -I "$here/normalize.py" "$1" "$code" "$raw/$1.h" "$raw/$1.b" > "$api/$1.json"
}

id_of() { python3 -I -c 'import json,sys; print(json.load(sys.stdin)["id"])'; }

: > "$RECEIVED"
discord=$(post alerts-webhook-create-discord /webhooks "{\"name\":\"Baseline Discord\",\"type\":\"discord\",\"url\":\"$HOOK/discord\"}" | id_of)
telegram=$(post alerts-webhook-create-telegram /webhooks "{\"name\":\"Baseline Telegram\",\"type\":\"telegram\",\"url\":\"$HOOK/telegram\"}" | id_of)
generic=$(post alerts-webhook-create-generic /webhooks "{\"name\":\"Baseline Webhook\",\"type\":\"webhook\",\"url\":\"$HOOK/generic\"}" | id_of)
hooks="\"$discord\",\"$telegram\",\"$generic\""

for pair in "discord:$discord" "telegram:$telegram" "generic:$generic"; do
  post "alerts-webhook-test-${pair%%:*}" /webhooks/test "{\"id\":\"${pair#*:}\"}" > /dev/null
  collect "webhook-test-${pair%%:*}" 1
done

threshold=$(post alerts-rule-create-threshold /rules "{\"name\":\"Baseline error rate\",\"agent_id\":\"agent-env-baseline-json\",\"webhook_ids\":[$hooks],\"trigger_type\":\"threshold\",\"snapshot_window_minutes\":60,\"parameters\":[{\"parameter\":\"error_rate\",\"enabled\":true,\"threshold\":1},{\"parameter\":\"request_count\",\"enabled\":true,\"threshold\":10}]}" | id_of)
interval=$(post alerts-rule-create-interval /rules "{\"name\":\"Baseline traffic summary\",\"agent_id\":\"agent-env-baseline-json\",\"webhook_ids\":[$hooks],\"trigger_type\":\"interval\",\"interval\":\"5m\",\"snapshot_window_minutes\":60,\"parameters\":[{\"parameter\":\"request_count\",\"enabled\":true},{\"parameter\":\"top_services\",\"enabled\":true,\"limit\":5},{\"parameter\":\"top_status_codes\",\"enabled\":true,\"limit\":5}]}" | id_of)

post alerts-rule-test-threshold /rules/test "{\"id\":\"$threshold\"}" > /dev/null
collect rule-test-threshold 3
post alerts-rule-test-interval /rules/test "{\"id\":\"$interval\"}" > /dev/null
collect rule-test-interval 3
post alerts-run /run '{}' > /dev/null
collect scheduler-run 6

# Changes and removals, on a throwaway webhook and rule so the ones above stay.
temp_hook=$(post alerts-webhook-create-temporary /webhooks "{\"name\":\"Baseline temporary\",\"type\":\"webhook\",\"url\":\"$HOOK/generic\"}" | id_of)
temp_rule=$(post alerts-rule-create-temporary /rules "{\"name\":\"Baseline temporary rule\",\"agent_id\":\"agent-env-baseline-json\",\"webhook_ids\":[\"$temp_hook\"],\"trigger_type\":\"threshold\",\"snapshot_window_minutes\":60,\"parameters\":[{\"parameter\":\"request_count\",\"enabled\":true,\"threshold\":100000}]}" | id_of)
send alerts-webhook-update PATCH /webhooks "{\"id\":\"$temp_hook\",\"enabled\":false}"
send alerts-rule-update PATCH /rules "{\"id\":\"$temp_rule\",\"enabled\":false}"
send alerts-rule-update-wrong-rule PATCH /rules '{"id":"no-such-rule","enabled":false}'
send alerts-rule-delete DELETE "/rules?id=$temp_rule" ''
send alerts-webhook-delete DELETE "/webhooks?id=$temp_hook" ''
send alerts-webhook-delete-wrong-webhook DELETE /webhooks?id=no-such-webhook ''
