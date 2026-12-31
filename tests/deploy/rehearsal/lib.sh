# Shared helpers for the v3/v4 rehearsals (rollback.sh, faults.sh,
# mixed.sh). Sourced, not run.
#
# Each rehearsal runs one Compose project named tld-v4-test-rh-<name> in a
# temporary folder with synthetic numbered logs, a local webhook receiver
# (receiver.js) and the pinned v3.1.1 pair. The v3 pair and the v4 pair use
# the same service names, traefik-agent and traefik-dashboard, so moving from
# one to the other is what an operator does: stop one set and start the
# other on the same folders and volumes.
#
# Layouts:
#   compose  v3's Compose file: the agent's ./data/positions at /data and the
#            dashboard's dashboard-data volume at /data
#   shared   v3's README: one folder (./data/v3-shared) at /data for both
#
# Needs Docker with Compose, jq, curl and openssl, and the v4 images named by
# TLD_AGENT_IMAGE, TLD_DASHBOARD_IMAGE and TLD_IMAGE_TAG, built locally.
# Set TLD_REHEARSAL_EVIDENCE to a folder to keep manifests, receiver counts,
# messages and logs there.
# shellcheck shell=bash

rh_dir=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
root=$(cd "$rh_dir/../../.." && pwd)

# The pinned v3.1.1 pair: index digests, identical on Docker Hub and GHCR
# (T21.4 evidence). The tag is 3.1.1, with no v.
V3_AGENT_IMAGE=${TLD_V3_AGENT_IMAGE:-hhftechnology/traefik-log-dashboard-agent@sha256:4c9853d486a0e3108678fd00aeda86ce1b269c0ae1b1c2ab9e5c81760e12d53a}
V3_DASHBOARD_IMAGE=${TLD_V3_DASHBOARD_IMAGE:-hhftechnology/traefik-log-dashboard@sha256:f982908e6d0665fd361eeef893d50d7743be09e1c95d3a087d4f7d47a651bead}

failures=0
ok() { echo "ok: $1"; }
fail() {
  echo "FAIL: $1" >&2
  if [[ -n ${2:-} ]]; then sed 's/^/  /' <<<"$2" | head -20 >&2; fi
  failures=$((failures + 1))
}
note() { echo "-- $1"; }

for tool in docker jq curl openssl; do
  command -v "$tool" >/dev/null || { echo "$tool is needed" >&2; exit 2; }
done

evidence() { # evidence FILE: stdin into the evidence folder, when kept
  if [[ -n ${TLD_REHEARSAL_EVIDENCE:-} ]]; then
    mkdir -p "$(dirname "$TLD_REHEARSAL_EVIDENCE/$1")"
    cat >"$TLD_REHEARSAL_EVIDENCE/$1"
  else
    cat >/dev/null
  fi
}

free_port() { python3 -c 'import socket; s=socket.socket(); s.bind(("127.0.0.1",0)); print(s.getsockname()[1])'; }

# rh_start NAME LAYOUT: a fresh folder, .env, receiver and Compose file sets.
rh_start() {
  rh_name=$1 layout=$2
  project=tld-v4-test-rh-${rh_name//_/-}
  work=$(mktemp -d)
  mkdir -p "$work/data/logs" "$work/receiver/tls" "$work/receiver/out"
  : >"$work/data/logs/access.log"
  : >"$work/receiver/out/deliveries.jsonl"
  chmod 777 "$work/receiver/out"
  openssl req -x509 -newkey rsa:2048 -nodes -days 2 -subj /CN=receiver -addext subjectAltName=DNS:receiver \
    -keyout "$work/receiver/tls/key.pem" -out "$work/receiver/tls/cert.pem" >/dev/null 2>&1
  chmod 644 "$work/receiver/tls/"*.pem
  dashboard_port=$(free_port)
  agent_port=$(free_port)
  agent_token=$(openssl rand -hex 32)
  {
    echo "TLD_IMAGE_TAG=${TLD_IMAGE_TAG:?set TLD_IMAGE_TAG}"
    echo "TLD_AGENT_IMAGE=${TLD_AGENT_IMAGE:?set TLD_AGENT_IMAGE}"
    echo "TLD_DASHBOARD_IMAGE=${TLD_DASHBOARD_IMAGE:?set TLD_DASHBOARD_IMAGE}"
    echo "TLD_V3_AGENT_IMAGE=$V3_AGENT_IMAGE"
    echo "TLD_V3_DASHBOARD_IMAGE=$V3_DASHBOARD_IMAGE"
    echo "TLD_REHEARSAL_DIR=$rh_dir"
    echo "TLD_AGENT_TOKEN=$agent_token"
    echo "TLD_DASHBOARD_PORT=$dashboard_port"
    echo "TLD_DASHBOARD_BIND=127.0.0.1"
    echo "TLD_AGENT_PORT=$agent_port"
  } >"$work/.env"
  v3_files=(-f "$rh_dir/v3-pair.yml" -f "$rh_dir/receiver.yml")
  v4_files=(-f "$root/docker-compose.yml" -f "$rh_dir/v4-rehearsal.yml" -f "$rh_dir/receiver.yml")
  case $layout in
    compose) mkdir -p "$work/data/positions" ;;
    shared)
      mkdir -p "$work/data/v3-shared"
      v3_files+=(-f "$rh_dir/v3-shared.yml")
      v4_files+=(-f "$root/tests/deploy/compose-scenarios/readme-shared.yml")
      ;;
    *) echo "unknown layout $layout" >&2; exit 2 ;;
  esac
  dc3 up -d receiver >/dev/null 2>&1 || fail "$rh_name: the receiver did not start" "$(dc3 logs --no-color receiver 2>&1 | tail -5)"
}

# rh_end: remove the project, its volumes and the folder.
rh_end() {
  if [[ -n ${TLD_REHEARSAL_EVIDENCE:-} ]]; then
    dc4 logs --no-color --timestamps >"$TLD_REHEARSAL_EVIDENCE/$rh_name/compose-logs.txt" 2>&1 || true
    cp "$work/receiver/out/deliveries.jsonl" "$TLD_REHEARSAL_EVIDENCE/$rh_name/deliveries.jsonl" 2>/dev/null || true
  fi
  dc4 down -v --remove-orphans --timeout 30 >/dev/null 2>&1 || true
  dc3 down -v --remove-orphans --timeout 30 >/dev/null 2>&1 || true
  docker volume rm -f "${project}_dashboard-data" >/dev/null 2>&1 || true
  # Files the root v3 images wrote into bind mounts.
  docker run --rm --network none -v "$work:/w" --entrypoint sh "$V3_AGENT_IMAGE" -c 'rm -rf /w/data /w/receiver' >/dev/null 2>&1 || true
  rm -rf "$work"
}

dc3() { docker compose -p "$project" --project-directory "$work" "${v3_files[@]}" "$@"; }
dc4() { docker compose -p "$project" --project-directory "$work" "${v4_files[@]}" "$@"; }
# cid SERVICE: the service's own container, never a one-off "compose run" one.
cid() { docker ps -a -q --filter "label=com.docker.compose.project=$project" --filter "label=com.docker.compose.service=$1" --filter "label=com.docker.compose.oneoff=False" | head -1; }

v3_url() { echo "http://127.0.0.1:$dashboard_port"; }
v4_url() { echo "http://127.0.0.1:$dashboard_port/api/v1"; }
agent_url() { echo "http://127.0.0.1:$agent_port"; }

# wait_http URL [SECONDS]: wait for a 2xx answer.
wait_http() {
  local i
  for ((i = 0; i < ${2:-60}; i++)); do
    if curl -sf -o /dev/null --max-time 3 "$1"; then return 0; fi
    sleep 1
  done
  return 1
}

# wait_healthy SERVICE [SECONDS]: wait for the container's own health check.
wait_healthy() {
  local i state=
  for ((i = 0; i < ${2:-90}; i++)); do
    state=$(docker inspect -f '{{if .State.Health}}{{.State.Health.Status}}{{end}}' "$(cid "$1")" 2>/dev/null || true)
    [[ $state == healthy ]] && return 0
    sleep 1
  done
  return 1
}

restarts() { docker inspect -f '{{.RestartCount}}' "$(cid "$1")" 2>/dev/null || echo "?"; }

# --- synthetic logs ----------------------------------------------------------

# write_lines FROM TO: numbered Traefik JSON access lines; line N asks for
# /rh/line/N, so a reader's first and last line show replays and gaps.
write_lines() {
  local n now
  now=$(date -u +%Y-%m-%dT%H:%M:%SZ)
  for ((n = $1; n <= $2; n++)); do
    printf '{"ClientHost":"192.0.2.%d","RequestMethod":"GET","RequestPath":"/rh/line/%d","RequestHost":"rehearsal.test","DownstreamStatus":200,"DownstreamContentSize":12,"Duration":1200000,"ServiceName":"web@docker","RouterName":"web@docker","time":"%s"}\n' \
      $((n % 250 + 1)) "$n" "$now"
  done >>"$work/data/logs/access.log"
}

# write_lines_over FROM TO SECONDS: the same lines, in ten batches spread
# over SECONDS, so whole minutes of traffic close while v4 runs (a v4
# threshold rule measures only complete minutes).
write_lines_over() {
  local from=$1 to=$2 step i
  step=$(((to - from + 1 + 9) / 10))
  for ((i = from; i <= to; i += step)); do
    write_lines "$i" $((i + step - 1 > to ? to : i + step - 1))
    sleep $(($3 / 10))
  done
}

# line_numbers: the line numbers in an agent's /api/logs/access answer.
line_numbers() { jq -r '.logs[]? | (.RequestPath // .request_path // .path // "") | capture("/rh/line/(?<n>[0-9]+)").n' 2>/dev/null; }

# --- manifests ----------------------------------------------------------------

# v3_manifest: the v3 files of this layout, as manifest.sh lists them.
v3_manifest() {
  case $layout in
    compose)
      echo "# ./data/positions"
      bash "$rh_dir/manifest.sh" "$work/data/positions"
      echo "# volume dashboard-data"
      bash "$rh_dir/manifest.sh" --volume "${project}_dashboard-data"
      ;;
    shared)
      echo "# ./data/v3-shared"
      bash "$rh_dir/manifest.sh" "$work/data/v3-shared"
      ;;
  esac
}

# same_manifest LABEL BEFORE AFTER
same_manifest() {
  local d
  if d=$(diff <(echo "$2") <(echo "$3")); then
    ok "$1: v3 files identical in bytes, mode, owner and mtime ($(grep -c . <<<"$2") manifest lines)"
  else
    fail "$1: v3 files changed" "$d"
  fi
}

# --- receiver -----------------------------------------------------------------

deliveries() { cat "$work/receiver/out/deliveries.jsonl"; }
delivery_count() { # delivery_count VERSION [RULE]
  jq -s --arg v "$1" --arg r "${2:-}" '[.[] | select(.version == $v and ($r == "" or .rule == $r))] | length' "$work/receiver/out/deliveries.jsonl"
}
# wait_delivery VERSION RULE ABOVE SECONDS: wait for a count above ABOVE.
wait_delivery() {
  local i n
  for ((i = 0; i < $4; i += 5)); do
    n=$(delivery_count "$1" "$2")
    if [[ $n -gt $3 ]]; then echo "$n"; return 0; fi
    sleep 5
  done
  delivery_count "$1" "$2"
  return 1
}
# windows_once LABEL: no rule's window was delivered twice, and no rule was
# delivered by both versions.
windows_once() {
  local dup both
  dup=$(jq -s -c 'group_by([.rule, .windowStart, .windowEnd]) | map(select(length > 1) | {rule: .[0].rule, windowStart: .[0].windowStart, windowEnd: .[0].windowEnd, count: length}) | .[]' "$work/receiver/out/deliveries.jsonl")
  both=$(jq -s -c 'group_by(.rule) | map(select(([.[].version] | unique | length) > 1) | .[0].rule) | .[]' "$work/receiver/out/deliveries.jsonl")
  jq -s -c 'group_by([.version, .rule, .windowStart, .windowEnd]) | map({version: .[0].version, rule: .[0].rule, windowStart: .[0].windowStart, windowEnd: .[0].windowEnd, count: length}) | .[]' \
    "$work/receiver/out/deliveries.jsonl" | evidence "$rh_name/receiver-windows.jsonl"
  if [[ -z $dup && -z $both ]]; then ok "$1: every alert window delivered once, each rule by one version only ($(grep -c . "$work/receiver/out/deliveries.jsonl") deliveries)"
  else fail "$1: an alert window was delivered twice or by both versions" "$dup $both"; fi
}

# --- v3 -------------------------------------------------------------------------

# agent_status: the agent's status with the agent token (v4 reports
# legacy_detected only to a caller with the system scope).
agent_status() { curl -s --max-time 5 -H "Authorization: Bearer $agent_token" "$(agent_url)/api/logs/status"; }

v3_get() { curl -s --max-time 10 "$(v3_url)$1"; }
v3_post() { curl -s --max-time 10 -H 'Content-Type: application/json' -d "$2" "$(v3_url)$1"; }
v3_agent_read() { # v3_agent_read QUERY: the v3 agent's /api/logs/access
  curl -s --max-time 20 -H "Authorization: Bearer $agent_token" "$(agent_url)/api/logs/access?$1"
}

# --- v4 -------------------------------------------------------------------------

v4_password=rehearsal-password-1
v4_jar() { echo "$work/v4.cookies"; }
v4_get() { curl -s --max-time 10 -b "$(v4_jar)" "$(v4_url)$1"; }
v4_send() { # v4_send METHOD PATH BODY
  curl -s --max-time 10 -b "$(v4_jar)" -X "$1" -H 'Content-Type: application/json' -d "$3" "$(v4_url)$2"
}

# v4_setup: the first administrator, with the setup token read out of the
# dashboard's state volume, as the Compose file's header says.
v4_setup() {
  local token code
  dc4 cp traefik-dashboard:/data/v4/dashboard/setup-token "$work/setup-token" >/dev/null 2>&1 || true
  token=$(tr -d '\n' <"$work/setup-token" 2>/dev/null || true)
  rm -f "$work/setup-token"
  code=$(curl -s -o /dev/null -w '%{http_code}' --max-time 10 -c "$(v4_jar)" -H 'Content-Type: application/json' \
    -d "{\"setupToken\":\"$token\",\"username\":\"admin\",\"password\":\"$v4_password\"}" "$(v4_url)/setup")
  [[ $code == 201 ]] && v4_login
}
v4_login() {
  local code
  code=$(curl -s -o /dev/null -w '%{http_code}' --max-time 10 -c "$(v4_jar)" -H 'Content-Type: application/json' \
    -d "{\"username\":\"admin\",\"password\":\"$v4_password\"}" "$(v4_url)/sessions")
  [[ $code == 201 ]]
}
v4_install_id() { dc4 cp traefik-dashboard:/data/v4/dashboard/state.json - 2>/dev/null | tar -xO 2>/dev/null | jq -r '.install_id // empty'; }
v4_agent_install_id() { dc4 cp traefik-agent:/data/v4/agent/state.json - 2>/dev/null | tar -xO 2>/dev/null | jq -r '.install_id // empty'; }
