# Seeds v3 state through the v3 API, as a v3 user would have it. Sourced by
# rollback.sh, faults.sh and mixed.sh after lib.sh; not run alone.
#
# v3_seed [--no-alert] starts the pinned v3 pair on the layout's folders and
# leaves behind:
#   - access.log with lines 1 to 1,000 (/rh/line/N);
#   - two agents, rh-agent-a (this project's agent) and rh-agent-b (a host
#     that does not exist);
#   - one webhook to the receiver (http) and one interval rule, rh-v3-rule,
#     every 5 minutes for rh-agent-a;
#   - the agent's saved position after reading the 1,000 lines;
#   - one alert delivered to the receiver (skipped with --no-alert);
# then stops the pair. It sets v3_agent_a, v3_rule_id, v3_history_count and
# v3_position_bytes.
# shellcheck shell=bash

v3_position_file() {
  case $layout in
    compose) echo "$work/data/positions/.position" ;;
    shared) echo "$work/data/v3-shared/.position" ;;
  esac
}

# v3_sent_count: deliveries v3's own history records as sent.
v3_sent_count() { v3_get /api/dashboard/alerts/history | jq '[.[]? | select(.status == "success")] | length' 2>/dev/null || echo "?"; }

v3_seed() {
  local hook n out
  dc3 up -d traefik-agent traefik-dashboard >/dev/null 2>&1
  if wait_http "$(v3_url)/api/dashboard/agents" 120 && wait_http "$(agent_url)/api/logs/status" 60; then
    ok "$rh_name: v3.1.1 pair started by digest"
  else
    fail "$rh_name: the v3 pair did not start" "$(dc3 logs --no-color --tail 20 2>&1)"
    return 1
  fi
  write_lines 1 1000

  v3_agent_a=$(v3_post /api/dashboard/agents "{\"name\":\"rh-agent-a\",\"url\":\"http://traefik-agent:5000\",\"token\":\"$agent_token\",\"location\":\"on-site\"}" | jq -r '.id // empty')
  v3_post /api/dashboard/agents '{"name":"rh-agent-b","url":"http://traefik-agent-b:5000","token":"rh-agent-b-token","location":"off-site"}' >/dev/null
  hook=$(v3_post /api/dashboard/alerts/webhooks '{"name":"rh-receiver","type":"webhook","url":"http://receiver:8080/v3"}' | jq -r '.id // empty')
  v3_rule_id=$(v3_post /api/dashboard/alerts/rules "{\"name\":\"rh-v3-rule\",\"trigger_type\":\"interval\",\"interval\":\"5m\",\"agent_id\":\"$v3_agent_a\",\"webhook_ids\":[\"$hook\"],\"parameters\":[{\"parameter\":\"top_routes\",\"enabled\":true,\"limit\":5}]}" | jq -r '.id // empty')
  n=$(v3_get /api/dashboard/agents | jq '[.[] | select(.name | startswith("rh-agent-"))] | length')
  if [[ -n $v3_agent_a && -n $hook && -n $v3_rule_id && $n == 2 ]]; then
    ok "$rh_name: v3 has two agents, a webhook and an interval rule"
  else
    fail "$rh_name: v3 seed incomplete (agent ${v3_agent_a:-none}, webhook ${hook:-none}, rule ${v3_rule_id:-none}, agents $n)"
  fi

  out=$(v3_agent_read 'position=0&lines=1000' | line_numbers)
  sleep 2
  v3_position_bytes=$(jq -r '."/logs/access.log" // empty' "$(v3_position_file)" 2>/dev/null)
  if [[ $(grep -c . <<<"$out") == 1000 && $v3_position_bytes == "$(stat -c %s "$work/data/logs/access.log")" ]]; then
    ok "$rh_name: the v3 agent read lines 1 to 1,000 and saved its position ($v3_position_bytes bytes)"
  else
    fail "$rh_name: v3 position not saved after 1,000 lines" "read $(grep -c . <<<"$out") lines; position file: $(cat "$(v3_position_file)" 2>&1)"
  fi

  if [[ ${1:-} != --no-alert ]]; then
    if n=$(wait_delivery v3 rh-v3-rule 0 180); then
      ok "$rh_name: v3 delivered $n alert(s) to the receiver"
    else
      fail "$rh_name: v3 delivered no alert within 180 s" "$(dc3 logs --no-color --tail 20 traefik-dashboard 2>&1)"
    fi
  fi
  v3_history_count=$(v3_sent_count)
  v3_get /api/dashboard/agents | jq '[.[] | {id, name, url}]' | evidence "$rh_name/v3-agents-seeded.json"
  v3_get /api/dashboard/alerts/rules | jq . | evidence "$rh_name/v3-rules-seeded.json"
  dc3 stop --timeout 30 traefik-agent traefik-dashboard >/dev/null 2>&1
}
