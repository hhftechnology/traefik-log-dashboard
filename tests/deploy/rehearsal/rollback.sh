#!/usr/bin/env bash
# Rehearses the clean break and the way back (T21.4 steps 1, 2, 6 and 7):
#
#   1. Seed real v3 state with the pinned v3.1.1 pair (v3-seed.sh) and record
#      manifests of every v3 file. Check the harness itself: a one-byte
#      change in a copy of the seeded v3 files must show in its manifest.
#   2. Start the v4 pair on the same folders and volumes: v4 writes only its
#      own state volumes, both services report the v3 data, the migration
#      notice is in the settings payload, no v3 agent, rule, history or
#      position shows in v4. Add a v4 rule and destination, write lines
#      1,001 to 1,200, restart v4 twice: the install, the rule and the
#      administrator survive, and the notice, once dismissed, stays
#      dismissed. Every v3 file is unchanged.
#   6. Roll back: stop v4 and start the pinned v3 pair on the original
#      mounts. The v3 agent resumes at its saved position (first line read
#      is 1,001, so nothing is replayed and the lines written while v3 was
#      offline are not lost); agents, the rule and the webhook are there.
#      Feed 500 more lines and compare v3's delivery count with the
#      receiver's. Then stop v3, start v4 again: v4's state survived.
#   7. Every alert window reaches the receiver once, and no rule is
#      delivered by both versions.
#
#   rollback.sh [--layout compose|shared|all] [--evidence DIR]
#
# Needs what lib.sh lists. Exit status 1 when any check failed, 2 on a usage
# error.
set -euo pipefail

layouts=(compose shared)
while [[ $# -gt 0 ]]; do
  case $1 in
    --layout) [[ $2 == all ]] || layouts=("$2"); shift 2 ;;
    --evidence) export TLD_REHEARSAL_EVIDENCE=$2; shift 2 ;;
    -h | --help) sed -n '2,27p' "$0"; exit 0 ;;
    *) echo "unknown argument $1" >&2; exit 2 ;;
  esac
done

# shellcheck source=tests/deploy/rehearsal/lib.sh
source "$(dirname "${BASH_SOURCE[0]}")/lib.sh"
# shellcheck source=tests/deploy/rehearsal/v3-seed.sh
source "$rh_dir/v3-seed.sh"

v3_folder() { case $layout in compose) echo "$work/data/positions" ;; shared) echo "$work/data/v3-shared" ;; esac; }

# selftest: the manifest notices a one-byte change in a copy of the seeded
# v3 files, with size and mtime put back, and nothing when nothing changed.
selftest() {
  local copy a b c f
  copy=$(mktemp -d)
  cp -a "$(v3_folder)/." "$copy/"
  f=$copy/.position
  a=$(bash "$rh_dir/manifest.sh" "$copy")
  b=$(bash "$rh_dir/manifest.sh" "$copy")
  if [[ $a == "$b" ]]; then ok "$rh_name: harness: two manifests of unchanged files are equal"
  else fail "$rh_name: harness: manifest not repeatable"; fi
  cp -a "$f" "$copy/.ref"
  printf 'X' | dd of="$f" bs=1 seek=3 conv=notrunc status=none
  touch -r "$copy/.ref" "$f"
  rm -f "$copy/.ref"
  touch -d "$(stat -c %y "$(v3_folder)")" "$copy"
  b=$(bash "$rh_dir/manifest.sh" "$copy")
  c=$(diff <(echo "$a") <(echo "$b") || true)
  { echo "# one byte changed at offset 3 of .position, size and mtime put back"; echo "$c"; } | evidence "$rh_name/selftest-one-byte.diff"
  if [[ $(grep -c '^[<>].*\./\.position$' <<<"$c") == 2 ]]; then
    ok "$rh_name: harness: a one-byte change with the same size and mtime shows as a SHA-256 change"
  else
    fail "$rh_name: harness missed a one-byte change" "$c"
  fi
  if bash "$rh_dir/manifest.sh" --diff <(echo "$a") <(echo "$b") >/dev/null; then
    fail "$rh_name: harness: manifest.sh --diff did not report the change"
  else ok "$rh_name: harness: manifest.sh --diff exits 1 on the change"; fi
  docker run --rm --network none -v "$copy:/c" --entrypoint sh "$V3_AGENT_IMAGE" -c 'rm -rf /c/* /c/.[!.]*' >/dev/null 2>&1 || true
  rm -rf "$copy"
}

v4_checks_fresh() {
  local s n rules hist names svc want
  if [[ $(agent_status | jq -r .legacy_detected) == true ]]; then
    ok "$rh_name: the v4 agent reports v3 data (legacy_detected)"
  else fail "$rh_name: the v4 agent does not report v3 data" "$(agent_status)"; fi
  if dc4 logs --no-color traefik-dashboard 2>&1 | grep -q 'v3 data was found and left untouched'; then
    ok "$rh_name: the v4 dashboard logs the migration notice"
  else fail "$rh_name: no migration notice in the dashboard log"; fi
  # Writable mounts: only the v4 state volumes.
  for svc in traefik-agent traefik-dashboard; do
    docker inspect -f '{{range .Mounts}}{{.Destination}} rw={{.RW}} {{.Type}} {{.Name}}{{.Source}}{{"\n"}}{{end}}' "$(cid $svc)" |
      sed "s#$work#.#" | evidence "$rh_name/v4-mounts-$svc.txt"
    n=$(docker inspect -f '{{range .Mounts}}{{if .RW}}{{.Destination}} {{end}}{{end}}' "$(cid $svc)")
    case $svc in traefik-agent) want='/data/v4/agent ' ;; *) want='/data/v4/dashboard ' ;; esac
    if [[ $n == "$want" ]]; then ok "$rh_name: $svc writes only to $want"
    else fail "$rh_name: $svc has writable mounts '$n', want '$want'"; fi
  done
  if v4_setup; then ok "$rh_name: v4 first administrator created"; else fail "$rh_name: v4 setup failed"; return 1; fi
  s=$(v4_get /settings)
  echo "$s" | jq . 2>/dev/null | evidence "$rh_name/v4-settings-first-start.json"
  if [[ $(jq -r '.migration.legacyDetected' <<<"$s" 2>/dev/null) == true && $(jq -r '.migration.dismissed' <<<"$s") == false ]]; then
    ok "$rh_name: GET /settings carries the migration notice (legacyDetected, not dismissed), which the web app's banner reads"
  else fail "$rh_name: GET /settings has no migration notice, so the web app shows none" "$s"; fi
  names=$(v4_get '/agents?limit=100' | jq -r '.items[].name')
  rules=$(v4_get /alerts/rules | jq '.items | length')
  hist=$(v4_get /alerts/history | jq '.items | length')
  if [[ -n $names ]] && ! grep -q '^rh-agent-' <<<"$names" && [[ $rules == 0 && $hist == 0 ]]; then
    ok "$rh_name: no v3 agent, rule or alert history in v4 (agents: $(tr '\n' ' ' <<<"$names"))"
  else fail "$rh_name: v3 state appears in v4" "agents: $names; rules: $rules; history: $hist"; fi
  n=$(docker run --rm --network none -v "${project}_agent-state:/s:ro" --entrypoint sh "$V3_AGENT_IMAGE" -c 'find /s -name ".position*" | wc -l')
  if [[ $n == 0 ]]; then ok "$rh_name: no v3 position file in the v4 agent's state"; else fail "$rh_name: v3 position file in v4 state"; fi
  agent_status | jq . | evidence "$rh_name/v4-agent-status-first-start.json"
}

v4_add_rule() {
  local dest
  dest=$(v4_send POST /notifications/destinations '{"name":"rh-receiver","type":"webhook","webhookUrl":"https://receiver:8443/v4"}' | jq -r '.id // empty')
  v4_rule_id=$(v4_send POST /alerts/rules "{\"name\":\"rh-v4-rule\",\"destinationIds\":[\"$dest\"],\"triggerType\":\"threshold\",\"windowMinutes\":1,\"parameters\":[{\"parameter\":\"request_count\",\"threshold\":1}]}" | jq -r '.id // empty')
  if [[ -n $dest && -n $v4_rule_id ]]; then ok "$rh_name: v4 destination and threshold rule created"
  else fail "$rh_name: v4 rule not created" "destination ${dest:-none}, rule ${v4_rule_id:-none}"; fi
}

# v4_still_there LABEL: after a restart, the same install, rule and admin.
v4_still_there() {
  local id aid
  if ! wait_healthy traefik-agent || ! wait_healthy traefik-dashboard; then
    fail "$1: v4 not healthy" "$(dc4 logs --no-color --tail 20 2>&1)"
    return 1
  fi
  id=$(v4_install_id) aid=$(v4_agent_install_id)
  if [[ -n $id && $id == "$v4_install" && $aid == "$v4_agent_install" ]]; then ok "$1: same dashboard and agent install IDs"
  else fail "$1: install ID changed (dashboard $v4_install -> $id, agent $v4_agent_install -> $aid)"; fi
  if [[ $(curl -s --max-time 5 "$(v4_url)/setup" | jq -r .required) == false ]] && v4_login; then
    ok "$1: no new setup; the administrator signs in"
  else fail "$1: v4 asks for setup again or the administrator can't sign in"; fi
  if [[ $(v4_get /alerts/rules | jq -r '[.items[].name] | join(",")') == rh-v4-rule ]]; then ok "$1: the v4 rule is still there"
  else fail "$1: v4 rule lost" "$(v4_get /alerts/rules)"; fi
}

# gap_report: the alert windows each version sent, for the evidence.
gap_report() {
  jq -s -r 'sort_by(.at) | .[] | "\(.version) \(.rule) window \(.windowStart) .. \(.windowEnd), delivered \(.at)"' "$work/receiver/out/deliveries.jsonl"
  echo "lines 1,001-1,200 written at: $lines_offline_at (v3 offline, v4 running)"
  echo "lines 1,201-1,700 written at: $lines_rollback_at (after the rollback)"
}

rehearse() {
  local before after s n out first last count pre post sent
  rh_start "rollback_$1" "$1"
  note "layout $1 ($project)"

  # 1. v3 state and the harness check.
  if ! v3_seed; then rh_end; return; fi
  selftest
  before=$(v3_manifest)
  echo "$before" | evidence "$rh_name/manifest-v3-before.txt"

  # 2. Fresh v4 beside v3.
  dc4 up -d traefik-agent traefik-dashboard >/dev/null 2>&1
  if wait_healthy traefik-agent && wait_healthy traefik-dashboard; then ok "$rh_name: v4 pair healthy beside v3 data"
  else fail "$rh_name: v4 pair not healthy" "$(dc4 logs --no-color --tail 30 2>&1)"; rh_end; return; fi
  v4_install=$(v4_install_id) v4_agent_install=$(v4_agent_install_id)
  v4_checks_fresh
  v4_add_rule
  lines_offline_at=$(date -u +%FT%TZ)
  write_lines_over 1001 1200 150
  if n=$(wait_delivery v4 rh-v4-rule 0 150); then ok "$rh_name: v4 delivered $n alert(s) to the receiver"
  else fail "$rh_name: v4 delivered no alert within 5 minutes" "$(v4_get /alerts/rules | jq -c '.items[].state')"; fi

  dc4 restart traefik-agent traefik-dashboard >/dev/null 2>&1
  v4_still_there "$rh_name restart 1"
  s=$(v4_send PATCH /settings '{"migrationDismissed":true}')
  if [[ $(jq -r '.migration.dismissed' <<<"$s" 2>/dev/null) == true ]]; then ok "$rh_name: migration notice dismissed"
  else fail "$rh_name: dismissing the migration notice failed" "$s"; fi
  dc4 restart traefik-agent traefik-dashboard >/dev/null 2>&1
  v4_still_there "$rh_name restart 2"
  s=$(v4_get /settings)
  echo "$s" | jq . 2>/dev/null | evidence "$rh_name/v4-settings-after-restarts.json"
  if [[ $(jq -r '.migration.legacyDetected' <<<"$s" 2>/dev/null) == true && $(jq -r '.migration.dismissed' <<<"$s") == true ]]; then
    ok "$rh_name: after two restarts the notice stays dismissed and v3 data is still reported, with no reset"
  else fail "$rh_name: migration notice state after restarts" "$s"; fi
  dc4 stop --timeout 30 traefik-agent traefik-dashboard >/dev/null 2>&1
  after=$(v3_manifest)
  echo "$after" | evidence "$rh_name/manifest-v3-after-v4.txt"
  same_manifest "$rh_name after two v4 restarts" "$before" "$after"

  # 6. Roll back to the pinned v3 pair on the original mounts.
  dc3 up -d --no-deps traefik-agent >/dev/null 2>&1
  wait_http "$(agent_url)/api/logs/status" 60 || fail "$rh_name: v3 agent did not come back"
  out=$(v3_agent_read 'lines=5000' | line_numbers)
  first=$(head -1 <<<"$out") last=$(tail -1 <<<"$out") count=$(grep -c . <<<"$out" || true)
  echo "first $first last $last count $count" | evidence "$rh_name/rollback-v3-agent-first-read.txt"
  if [[ $first == 1001 && $last == 1200 && $count == 200 ]]; then
    ok "$rh_name: the v3 agent resumed at its saved position: lines 1,001 to 1,200, written while v3 was offline, read once, none replayed"
  else fail "$rh_name: v3 agent position after rollback" "first ${first:-none}, last ${last:-none}, $count lines"; fi
  dc3 up -d --no-deps traefik-dashboard >/dev/null 2>&1
  wait_http "$(v3_url)/api/dashboard/agents" 120 || fail "$rh_name: v3 dashboard did not come back"
  n=$(v3_get /api/dashboard/agents | jq '[.[] | select(.name | startswith("rh-agent-"))] | length')
  s=$(v3_get /api/dashboard/alerts/rules | jq -r '[.[].name] | join(",")')
  if [[ $n == 2 && $s == rh-v3-rule && $(v3_get /api/dashboard/alerts/webhooks | jq length) == 1 ]]; then
    ok "$rh_name: v3 agents, rule and webhook back as seeded"
  else fail "$rh_name: v3 state after rollback" "agents $n, rules $s"; fi
  pre=$(delivery_count v3 rh-v3-rule)
  lines_rollback_at=$(date -u +%FT%TZ)
  write_lines 1201 1700
  if n=$(wait_delivery v3 rh-v3-rule "$pre" 420); then ok "$rh_name: v3 alerts again after the rollback ($pre -> $n at the receiver)"
  else fail "$rh_name: v3 sent no alert within 420 s of the rollback"; fi
  sleep 5
  sent=$(v3_sent_count) post=$(delivery_count v3 rh-v3-rule)
  if [[ $sent == "$post" ]]; then ok "$rh_name: v3's own history counts $sent sent alerts, the receiver $post"
  else fail "$rh_name: v3 history ($sent sent) and receiver ($post) disagree"; fi
  gap_report | evidence "$rh_name/rollback-gaps.txt"

  # Back to v4: its state survived the rollback.
  dc3 stop --timeout 30 traefik-agent traefik-dashboard >/dev/null 2>&1
  dc4 up -d traefik-agent traefik-dashboard >/dev/null 2>&1
  v4_still_there "$rh_name v4 after the rollback"

  # 7. One scheduler per window.
  windows_once "$rh_name"
  rh_end
}

for l in "${layouts[@]}"; do rehearse "$l"; done
echo "== rollback rehearsal: $failures failed check(s)"
[[ $failures -eq 0 ]]
