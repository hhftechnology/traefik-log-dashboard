#!/usr/bin/env bash
# Rehearses faults on the v4 dashboard's state beside v3 data (T21.4 step 3),
# on the Compose layout, each in its own project after a v3 seed:
#
#   two_dashboards  two dashboards started at once on one empty state volume
#   killed_init     the dashboard killed during its first initialization,
#                   then started again
#   full_disk       the state on a tmpfs too small for the database
#   read_only       the state volume mounted read-only
#   corrupt_db      the v4 database overwritten with junk, then started
#
# Each must fail readiness with a clear message, or recover with the same
# install, and never start afresh in silence; every v3 file is unchanged.
# The messages go to the evidence folder.
#
#   faults.sh [--evidence DIR] [NAME...]
#
# Needs what lib.sh lists. Exit status 1 when any check failed.
set -euo pipefail

names=()
while [[ $# -gt 0 ]]; do
  case $1 in
    --evidence) export TLD_REHEARSAL_EVIDENCE=$2; shift 2 ;;
    -h | --help) sed -n '2,19p' "$0"; exit 0 ;;
    *) names+=("$1"); shift ;;
  esac
done
[[ ${#names[@]} -gt 0 ]] || names=(two_dashboards killed_init full_disk read_only corrupt_db)

# shellcheck source=tests/deploy/rehearsal/lib.sh
source "$(dirname "${BASH_SOURCE[0]}")/lib.sh"
# shellcheck source=tests/deploy/rehearsal/v3-seed.sh
source "$rh_dir/v3-seed.sh"

ready_body() { curl -s --max-time 5 "$(v4_url)/health/ready"; }
ready_code() { curl -s -o /dev/null -w '%{http_code}' --max-time 5 "$(v4_url)/health/ready" || true; }
state_listing() { # the dashboard state volume, for the evidence
  docker run --rm --network none -v "${project}_dashboard-state:/s:ro" --entrypoint sh "$V3_AGENT_IMAGE" -c 'ls -la /s; cat /s/state.json 2>/dev/null' 2>&1
}

# ready_in CONTAINER: the dashboard in that container answers readiness 200.
ready_in() {
  docker run --rm --network "container:$1" --entrypoint wget "$V3_AGENT_IMAGE" -q -O /dev/null \
    http://127.0.0.1:3000/api/v1/health/ready >/dev/null 2>&1
}

# not_ready LABEL SECONDS: readiness answers 503 with a failed required
# check that has a message; the message goes to the evidence.
not_ready() {
  local i body code msg
  for ((i = 0; i < $2; i++)); do
    code=$(ready_code)
    [[ $code == 503 ]] && break
    sleep 1
  done
  body=$(ready_body)
  msg=$(jq -r '[.checks[]? | select(.status != "ok" and .required) | "\(.name): \(.message)"] | join("; ")' <<<"$body" 2>/dev/null)
  echo "$body" | jq . 2>/dev/null | evidence "$rh_name/readiness.json"
  if [[ $code == 503 && -n $msg ]]; then ok "$1: readiness fails with a message: $msg"
  else fail "$1: readiness answered ${code:-nothing}, want 503 with a message" "$body"; fi
}

v3_intact() {
  local after
  dc4 stop --timeout 30 >/dev/null 2>&1 || true
  docker ps -aq --filter "label=com.docker.compose.project=$project" --filter label=com.docker.compose.oneoff=True | xargs -r docker rm -f >/dev/null
  after=$(v3_manifest)
  same_manifest "$rh_name" "$v3_before" "$after"
}

begin() {
  rh_start "fault_$1" compose
  v3_seed --no-alert || return 1
  v3_before=$(v3_manifest)
  echo "$v3_before" | evidence "$rh_name/manifest-v3-before.txt"
}

fault_two_dashboards() {
  local other logs1 logs2 ids n
  dc4 up -d --no-start traefik-dashboard >/dev/null 2>&1
  # Both started within a second of each other on the same empty volume.
  dc4 start traefik-dashboard >/dev/null 2>&1 &
  other=$(dc4 run -d --no-deps --name "${project}-second" traefik-dashboard 2>/dev/null)
  wait
  sleep 20
  logs1=$(dc4 logs --no-color traefik-dashboard 2>&1)
  logs2=$(docker logs "$other" 2>&1)
  { echo "# first"; echo "$logs1"; echo "# second"; echo "$logs2"; } | evidence "$rh_name/logs.txt"
  # Readiness from inside each container's network: the image's own
  # health check is liveness only, and the second publishes no port.
  n=0
  for c in "$(cid traefik-dashboard)" "$other"; do
    if ready_in "$c"; then n=$((n + 1)); fi
    # wget exits non-zero on the 503 of the one that is not ready.
    { docker run --rm --network "container:$c" --entrypoint wget "$V3_AGENT_IMAGE" -qO- \
      http://127.0.0.1:3000/api/v1/health/ready 2>&1 || true; } | evidence "$rh_name/readiness-${c:0:12}.json"
  done
  ids=$(state_listing)
  echo "$ids" | evidence "$rh_name/state.txt"
  if [[ $n == 1 ]]; then ok "$rh_name: exactly one of the two dashboards is ready"
  else fail "$rh_name: $n of two dashboards ready on one state volume" "$(grep -hiE 'lock|held|error' <<<"$logs1$logs2" | tail -4)"; fi
  if grep -qiE 'held|lock|another dashboard' <<<"$logs1"$'\n'"$logs2"; then
    ok "$rh_name: the other one says why: $(grep -hiE 'another dashboard|held' <<<"$logs1"$'\n'"$logs2" | head -1 | cut -c1-300)"
  else fail "$rh_name: no message about the held state" "$(tail -3 <<<"$logs2")"; fi
  if [[ $(grep -c '"install_id"' <<<"$ids") == 1 ]]; then ok "$rh_name: one marker, one install"; else fail "$rh_name: state marker" "$ids"; fi
  docker rm -f "$other" >/dev/null 2>&1 || true
}

fault_killed_init() {
  local before after listing
  dc4 up -d --no-start traefik-dashboard >/dev/null 2>&1
  dc4 start traefik-dashboard >/dev/null 2>&1
  sleep 0.3
  docker kill "$(cid traefik-dashboard)" >/dev/null 2>&1 || true
  listing=$(state_listing)
  before=$(sed -n 's/.*"install_id": *"\([^"]*\)".*/\1/p' <<<"$listing")
  echo "$listing" | evidence "$rh_name/state-after-kill.txt"
  dc4 up -d traefik-dashboard >/dev/null 2>&1
  if wait_healthy traefik-dashboard 60; then ok "$rh_name: starts again after the kill"
  else fail "$rh_name: not healthy after the kill" "$(dc4 logs --no-color --tail 10 traefik-dashboard 2>&1)"; return; fi
  after=$(v4_install_id)
  if [[ -z $before || $before == "$after" ]]; then
    ok "$rh_name: no second fresh start: install ${after} (marker at the kill: ${before:-not written yet})"
  else fail "$rh_name: a new install after the kill ($before -> $after)"; fi
  if v4_setup; then ok "$rh_name: setup completes after the interrupted start"; else fail "$rh_name: setup after the kill"; fi
}

fault_full_disk() {
  v4_files+=(-f "$rh_dir/faults-full-disk.yml")
  dc4 up -d traefik-dashboard >/dev/null 2>&1
  not_ready "$rh_name" 60
  dc4 logs --no-color traefik-dashboard 2>&1 | evidence "$rh_name/logs.txt"
}

fault_read_only() {
  local logs
  v4_files+=(-f "$rh_dir/faults-read-only.yml")
  dc4 up -d traefik-dashboard >/dev/null 2>&1
  sleep 8
  logs=$(dc4 logs --no-color traefik-dashboard 2>&1)
  echo "$logs" | evidence "$rh_name/logs.txt"
  if [[ $(ready_code) == 503 ]]; then not_ready "$rh_name" 5
  elif grep -qiE 'read-only|permission denied' <<<"$logs"; then
    ok "$rh_name: the dashboard stops and says why: $(grep -hiE 'read-only|permission denied' <<<"$logs" | head -1 | cut -c1-300)"
  else fail "$rh_name: no clear failure on a read-only state volume" "$(tail -5 <<<"$logs")"; fi
}

fault_corrupt_db() {
  local db sum_before sum_after
  dc4 up -d traefik-dashboard >/dev/null 2>&1
  wait_healthy traefik-dashboard 60 || { fail "$rh_name: not healthy before the fault"; return; }
  v4_setup || fail "$rh_name: setup before the fault"
  dc4 stop --timeout 30 traefik-dashboard >/dev/null 2>&1
  db=$(docker run --rm --network none -v "${project}_dashboard-state:/s" --entrypoint sh "$V3_AGENT_IMAGE" -c \
    'f=$(ls /s/*.db | head -1); head -c 65536 /dev/urandom > "$f"; rm -f "$f-wal" "$f-shm"; sha256sum "$f"')
  sum_before=${db%% *}
  echo "overwritten: ${db##*/}" | evidence "$rh_name/corrupted.txt"
  dc4 start traefik-dashboard >/dev/null 2>&1
  not_ready "$rh_name" 60
  dc4 logs --no-color traefik-dashboard 2>&1 | evidence "$rh_name/logs.txt"
  if [[ $(curl -s --max-time 5 "$(v4_url)/setup" | jq -r '.required // empty') == true ]]; then
    fail "$rh_name: the dashboard started afresh and asks for setup"
  else ok "$rh_name: no silent fresh start (no new setup offered)"; fi
  dc4 stop --timeout 30 traefik-dashboard >/dev/null 2>&1
  sum_after=$(docker run --rm --network none -v "${project}_dashboard-state:/s:ro" --entrypoint sh "$V3_AGENT_IMAGE" -c "sha256sum /s/${db##*/}" | cut -d' ' -f1)
  if [[ $sum_before == "$sum_after" ]]; then ok "$rh_name: the damaged database was left for the operator, not replaced"
  else fail "$rh_name: the damaged database was changed"; fi
}

for n in "${names[@]}"; do
  if begin "$n"; then "fault_$n"; v3_intact; fi
  rh_end
done
echo "== fault rehearsal: $failures failed check(s)"
[[ $failures -eq 0 ]]
