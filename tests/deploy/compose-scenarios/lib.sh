# Compose scenarios for tests/deploy/compose-test.sh; sourced, not run.
#
# Each scenario_<name> function gets a fresh directory ($work) holding .env
# and synthetic logs, a Compose project named tld-v4-test-<name>, and the
# function dc, which runs docker compose for that project. run_one removes
# the project and its volumes afterwards. Set TLD_COMPOSE_EVIDENCE to a
# directory to keep manifests, docker inspect excerpts and timings there,
# and TLD_COMPOSE_LATE_SECONDS to change how long late_logs waits (60).
# shellcheck shell=bash

# A pinned image with a shell, used only to read and seed volumes. It is the
# PostgreSQL image of docker-compose.postgres.yml, so nothing else is pulled.
helper_image=$(sed -n 's/^ *image: *\(postgres:[^ ]*@sha256:[0-9a-f]*\).*/\1/p' "$root/docker-compose.postgres.yml")

evidence() { # evidence FILE: stdin to the evidence directory, when kept
  if [[ -n ${TLD_COMPOSE_EVIDENCE:-} ]]; then
    mkdir -p "$TLD_COMPOSE_EVIDENCE"
    cat >"$TLD_COMPOSE_EVIDENCE/$1"
  else
    cat >/dev/null
  fi
}

free_port() { python3 -c 'import socket; s=socket.socket(); s.bind(("127.0.0.1",0)); print(s.getsockname()[1])'; }

run_one() {
  local name=$1
  project=tld-v4-test-${name//_/-}
  work=$(mktemp -d)
  compose_files=(-f "$root/docker-compose.yml")
  dashboard_svc=traefik-dashboard agent_svc=traefik-agent
  mkdir -p "$work/data/logs"
  dashboard_port=$(free_port)
  agent_port=$(free_port)
  {
    echo "TLD_IMAGE_TAG=$TLD_IMAGE_TAG"
    echo "TLD_AGENT_IMAGE=$TLD_AGENT_IMAGE"
    echo "TLD_DASHBOARD_IMAGE=$TLD_DASHBOARD_IMAGE"
    echo "TLD_AGENT_TOKEN=$(openssl rand -hex 32)"
    echo "TLD_DASHBOARD_PORT=$dashboard_port"
    echo "TLD_DASHBOARD_BIND=127.0.0.1"
    echo "TLD_AGENT_PORT=$agent_port"
  } >"$work/.env"
  local before=$failures
  # A scenario reports through ok and fail; a command that fails inside it
  # must not end the whole run.
  set +e
  "scenario_$name"
  set -e
  dc down -v --remove-orphans --timeout 30 >/dev/null 2>&1 || true
  docker volume rm -f "${project}_dashboard-data" >/dev/null 2>&1 || true
  rm -rf "$work"
  if [[ $failures -eq $before ]]; then echo "== scenario $name passed"; else echo "== scenario $name failed" >&2; fi
}

dc() { docker compose -p "$project" --project-directory "$work" "${compose_files[@]}" "$@"; }

cid() { dc ps -a -q "$1"; }

# wait_healthy SERVICE [SECONDS]: wait for the container's health check.
wait_healthy() {
  local svc=$1 limit=${2:-60} i state=
  for ((i = 0; i < limit; i++)); do
    state=$(docker inspect -f '{{if .State.Health}}{{.State.Health.Status}}{{end}}' "$(cid "$svc")" 2>/dev/null || true)
    if [[ $state == healthy ]]; then
      ok "$svc is healthy after ${i}s"
      echo "$svc $i" | evidence "startup-$project-$svc.txt"
      return 0
    fi
    sleep 1
  done
  fail "$svc is not healthy after ${limit}s (state: ${state:-none})" "$(dc logs --no-color --tail 20 "$svc" 2>&1)"
  return 1
}

# probe SERVICE [BINARY]: run the image's own health check now, without
# waiting for the next interval.
probe() { docker exec "$(cid "$1")" "/usr/local/bin/${2:-dashboard}" healthcheck >/dev/null 2>&1; }

status_code() { curl -s -o /dev/null -w '%{http_code}' --max-time 5 "$1" || true; }

ready_ok() { # ready_ok LABEL: dashboard readiness is 200
  local code
  code=$(status_code "http://127.0.0.1:$dashboard_port/api/v1/health/ready")
  if [[ $code == 200 ]]; then ok "$1: dashboard ready"; else
    fail "$1: dashboard readiness answered ${code:-nothing}" "$(curl -s --max-time 5 "http://127.0.0.1:$dashboard_port/api/v1/health/ready")"
  fi
}

agent_status() { curl -s --max-time 5 "http://127.0.0.1:$agent_port/api/logs/status"; }

write_log_line() { # write_log_line PATH: one synthetic Traefik JSON access line
  printf '{"ClientHost":"192.0.2.%d","RequestMethod":"GET","RequestPath":"/compose-test","RequestHost":"example.test","DownstreamStatus":200,"DownstreamContentSize":12,"Duration":1200000,"ServiceName":"web@docker","RouterName":"web@docker","time":"%s"}\n' \
    $((RANDOM % 250 + 1)) "$(date -u +%Y-%m-%dT%H:%M:%SZ)" >>"$1"
}

# first_log LABEL: a line written to access.log is parsed by the agent.
first_log() {
  local i n
  write_log_line "$work/data/logs/access.log"
  for ((i = 0; i < 20; i++)); do
    n=$(agent_status | jq -r '.parser_metrics.json // 0' 2>/dev/null || echo 0)
    if [[ ${n:-0} -ge 1 ]]; then ok "$1: the agent read the first log line after ${i}s"; return 0; fi
    sleep 1
  done
  fail "$1: the agent did not read the log line" "$(agent_status)"
}

# hardened SERVICE: what Docker actually applied.
hardened() {
  local c out
  c=$(cid "$1")
  docker inspect -f 'user={{.Config.User}} read_only={{.HostConfig.ReadonlyRootfs}} cap_drop={{.HostConfig.CapDrop}} security_opt={{.HostConfig.SecurityOpt}} memory={{.HostConfig.Memory}} nano_cpus={{.HostConfig.NanoCpus}} restart_count={{.RestartCount}} privileged={{.HostConfig.Privileged}}' "$c" |
    evidence "inspect-$project-$1.txt"
  out=$(docker inspect -f '{{.Config.User}}|{{.HostConfig.ReadonlyRootfs}}|{{.HostConfig.CapDrop}}|{{.HostConfig.SecurityOpt}}|{{.RestartCount}}|{{.HostConfig.Privileged}}|{{.HostConfig.Memory}}|{{.HostConfig.NanoCpus}}' "$c")
  local mem cpus
  IFS='|' read -r _ _ _ _ _ _ mem cpus <<<"$out"
  case "$out" in
    *'|true|[ALL]|[no-new-privileges:true]|0|false|'*)
      if [[ ${out%%|*} =~ ^[1-9][0-9]*(:[0-9]+)?$ && ${mem:-0} -gt 0 && ${cpus:-0} -gt 0 ]]; then
        ok "$1 runs as ${out%%|*}, read-only, no capabilities, limited, never restarted"
        return 0
      fi
      ;;
  esac
  fail "$1 is not run as configured" "$out"
}

restart_count_zero() {
  local svc n
  for svc in "$@"; do
    n=$(docker inspect -f '{{.RestartCount}}' "$(cid "$svc")")
    if [[ $n == 0 ]]; then ok "$svc restart count 0"; else fail "$svc restarted $n times"; fi
  done
}

# Manifests: path, type, mode, owner, size, mtime and SHA-256 of every
# entry, so any write, rename, chmod or touch shows in a diff.
manifest_dir() {
  (cd "$1" && find . -printf '%p %y %m %U:%G %s %T@\n' | sort && find . -type f -exec sha256sum {} + | sort -k2)
}
manifest_volume() {
  docker run --rm --network none -v "$1:/m:ro" --entrypoint sh "$helper_image" -c \
    'cd /m && find . -printf "%p %y %m %U:%G %s %T@\n" | sort && find . -type f -exec sha256sum {} + | sort -k2'
}
same_manifest() { # same_manifest LABEL BEFORE AFTER
  local d
  if d=$(diff <(echo "$2") <(echo "$3")); then
    ok "$1: v3 files byte, mode, owner and mtime identical ($(grep -c . <<<"$2") manifest lines)"
  else
    fail "$1: v3 files changed" "$d"
  fi
}

# v3 files as v3 wrote them, with old times and root ownership.
seed_v3_agent_dir() {
  mkdir -p "$1"
  printf 'access.log:4096\n' >"$1/.position"
  printf 'access.log:4000\n' >"$1/.position.tmp"
  printf 'kept by the operator\n' >"$1/notes.txt"
  chmod 600 "$1/.position"
  touch -d '2025-06-01 12:00:00' "$1"/.position "$1"/.position.tmp "$1"/notes.txt "$1"
}
seed_v3_dashboard_files() { # in a directory
  head -c 8192 /dev/urandom >"$1/dashboard.db"
  head -c 4096 /dev/urandom >"$1/dashboard.db-wal"
  head -c 1024 /dev/urandom >"$1/dashboard.db-shm"
  printf 'unrelated\n' >"$1/unrelated.txt"
  touch -d '2025-06-01 12:00:00' "$1"/dashboard.db* "$1/unrelated.txt" "$1"
}
seed_v3_dashboard_volume() { # a Compose-owned volume named like v3's
  local vol=${project}_dashboard-data seed
  docker volume create --label "com.docker.compose.project=$project" \
    --label com.docker.compose.volume=dashboard-data "$vol" >/dev/null
  seed=$(mktemp -d)
  seed_v3_dashboard_files "$seed"
  docker run --rm --network none -v "$vol:/m" -v "$seed:/seed:ro" --entrypoint sh "$helper_image" -c \
    'cp -a /seed/. /m/ && chown -R 0:0 /m && chmod 755 /m && touch -d "2025-06-01 12:00:00" /m'
  rm -rf "$seed"
}

dashboard_logs() { dc logs --no-color "$dashboard_svc" 2>&1; }

# agent_connected LABEL: the dashboard holds its agent stream. Each failed
# attempt logs "agent stream reconnecting" and the waits grow from one
# second, so an unreachable agent logs at least three more within 15
# seconds; one attempt may fail while Compose registers the agent's name.
agent_connected() {
  local n
  sleep 15
  n=$(dashboard_logs | grep -c '"agent stream reconnecting"')
  if [[ $n -le 1 ]]; then ok "$1: the dashboard holds the agent stream ($n early retry)"
  else fail "$1: the dashboard keeps reconnecting to the agent ($n attempts)" "$(dashboard_logs | grep reconnecting | tail -2)"; fi
}

setup_admin() { # setup_admin LABEL: completes first-administrator setup
  local token code
  dc cp "$dashboard_svc:/data/v4/dashboard/setup-token" "$work/setup-token" >/dev/null 2>&1
  token=$(tr -d '\n' <"$work/setup-token" 2>/dev/null || true)
  rm -f "$work/setup-token"
  code=$(curl -s -o /dev/null -w '%{http_code}' --max-time 10 -H 'Content-Type: application/json' \
    -d "{\"setupToken\":\"$token\",\"username\":\"admin\",\"password\":\"compose-test-password-1\"}" \
    "http://127.0.0.1:$dashboard_port/api/v1/setup")
  if [[ $code == 201 ]]; then ok "$1: first administrator created"; else fail "$1: setup answered ${code:-nothing}"; fi
}
setup_required() { curl -s --max-time 5 "http://127.0.0.1:$dashboard_port/api/v1/setup" | jq -r '.required'; }

install_id() { # install_id SERVICE PATH
  dc cp "$1:$2" - 2>/dev/null | tar -xO 2>/dev/null | jq -r '.install_id // empty'
}

# --- scenarios ---------------------------------------------------------------

scenario_fresh() {
  local t0 t1 a1 d1 a2 d2 i codes
  t0=$(date +%s)
  if ! dc up -d >"$work/up.txt" 2>&1; then fail "fresh: up failed" "$(tail -5 "$work/up.txt")"; return; fi
  wait_healthy "$agent_svc" && wait_healthy "$dashboard_svc" || return
  t1=$(date +%s)
  echo "up to both healthy: $((t1 - t0))s" | evidence "timing-fresh.txt"
  ready_ok fresh
  hardened "$agent_svc"
  hardened "$dashboard_svc"
  first_log fresh
  agent_connected fresh
  docker stats --no-stream --format '{{.Name}} {{.MemUsage}} {{.CPUPerc}}' "$(cid "$agent_svc")" "$(cid "$dashboard_svc")" |
    evidence "idle-memory-fresh.txt"

  # #216: the dashboard stays live and ready with the agent stopped.
  dc stop "$agent_svc" >/dev/null 2>&1
  sleep 5
  if probe "$dashboard_svc"; then ok "fresh: dashboard healthy with the agent stopped"; else fail "fresh: dashboard unhealthy with the agent stopped"; fi
  ready_ok "fresh, agent stopped"
  dc start "$agent_svc" >/dev/null 2>&1
  wait_healthy "$agent_svc" >/dev/null || true

  # Restarted twice: the same v4 state, created once.
  a1=$(install_id "$agent_svc" /data/v4/agent/state.json)
  d1=$(install_id "$dashboard_svc" /data/v4/dashboard/state.json)
  for i in 1 2; do
    dc restart >/dev/null 2>&1
    { wait_healthy "$agent_svc" >/dev/null && wait_healthy "$dashboard_svc" >/dev/null; } ||
      fail "fresh: not healthy after restart $i"
  done
  a2=$(install_id "$agent_svc" /data/v4/agent/state.json)
  d2=$(install_id "$dashboard_svc" /data/v4/dashboard/state.json)
  if [[ -n $a1 && $a1 == "$a2" && -n $d1 && $d1 == "$d2" ]]; then
    ok "fresh: both services keep their install ID over two restarts"
  else
    fail "fresh: install IDs changed over restarts (agent '$a1' -> '$a2', dashboard '$d1' -> '$d2')"
  fi
  if [[ $(dashboard_logs | grep -c '"v4 state created"') == 1 ]]; then ok "fresh: dashboard state created once"
  else fail "fresh: dashboard state not created exactly once"; fi
  restart_count_zero "$agent_svc" "$dashboard_svc"

  # Signal handling: stop within the grace period, exit 0.
  t0=$(date +%s)
  dc stop >/dev/null 2>&1
  t1=$(date +%s)
  echo "docker compose stop: $((t1 - t0))s" | evidence "timing-stop.txt"
  if ((t1 - t0 < 30)); then ok "fresh: stopped in $((t1 - t0))s, within the 30s grace period"
  else fail "fresh: stop took $((t1 - t0))s"; fi
  codes=$(docker inspect -f '{{.Name}}={{.State.ExitCode}}' "$(cid "$agent_svc")" "$(cid "$dashboard_svc")")
  if ! grep -qv '=0$' <<<"$codes"; then ok "fresh: both exit 0 on SIGTERM"
  else fail "fresh: exit codes after stop" "$codes"; fi
  dc logs --no-color --tail 4 2>&1 | evidence "shutdown-logs-fresh.txt"
}

scenario_v3_compose() {
  # The v3 Compose layout: the agent's ./data/positions bind and the
  # dashboard's dashboard-data volume, both written by v3 as root.
  local agent_before vol_before agent_after vol_after
  seed_v3_agent_dir "$work/data/positions"
  seed_v3_dashboard_volume
  agent_before=$(manifest_dir "$work/data/positions")
  vol_before=$(manifest_volume "${project}_dashboard-data")
  printf '# ./data/positions\n%s\n# dashboard-data\n%s\n' "$agent_before" "$vol_before" | evidence "manifest-v3-compose-before.txt"
  dc up -d >/dev/null 2>&1
  wait_healthy "$agent_svc" && wait_healthy "$dashboard_svc" || return
  ready_ok v3_compose
  if [[ $(agent_status | jq -r .legacy_detected) == true ]]; then ok "v3_compose: the agent reports v3 data"
  else fail "v3_compose: the agent did not see the v3 position file"; fi
  if dashboard_logs | grep -q '"legacy_detected":true'; then ok "v3_compose: the dashboard reports v3 data"
  else fail "v3_compose: the dashboard did not see the v3 database" "$(dashboard_logs | tail -5)"; fi
  first_log v3_compose
  dc restart >/dev/null 2>&1
  { wait_healthy "$agent_svc" >/dev/null && wait_healthy "$dashboard_svc" >/dev/null; } || fail "v3_compose: not healthy after restart"
  dc down --timeout 30 >/dev/null 2>&1
  agent_after=$(manifest_dir "$work/data/positions")
  vol_after=$(manifest_volume "${project}_dashboard-data")
  printf '# ./data/positions\n%s\n# dashboard-data\n%s\n' "$agent_after" "$vol_after" | evidence "manifest-v3-compose-after.txt"
  same_manifest "v3_compose agent folder" "$agent_before" "$agent_after"
  same_manifest "v3_compose dashboard volume" "$vol_before" "$vol_after"
}

scenario_readme_shared() {
  # The v3 README layout: one folder shared by both services.
  local before after
  compose_files+=(-f "$scenario_dir/readme-shared.yml")
  seed_v3_agent_dir "$work/data/v3-shared"
  seed_v3_dashboard_files "$work/data/v3-shared"
  touch -d '2025-06-01 12:00:00' "$work/data/v3-shared"
  before=$(manifest_dir "$work/data/v3-shared")
  echo "$before" | evidence "manifest-readme-shared-before.txt"
  dc up -d >/dev/null 2>&1
  wait_healthy "$agent_svc" && wait_healthy "$dashboard_svc" || return
  ready_ok readme_shared
  if [[ $(agent_status | jq -r .legacy_detected) == true ]] && dashboard_logs | grep -q '"legacy_detected":true'; then
    ok "readme_shared: both services report v3 data"
  else fail "readme_shared: v3 data not reported by both services"; fi
  first_log readme_shared
  dc restart >/dev/null 2>&1
  wait_healthy "$dashboard_svc" >/dev/null || fail "readme_shared: not healthy after restart"
  dc down --timeout 30 >/dev/null 2>&1
  after=$(manifest_dir "$work/data/v3-shared")
  echo "$after" | evidence "manifest-readme-shared-after.txt"
  same_manifest readme_shared "$before" "$after"
}

scenario_custom_ports() {
  # #217: two distinct ports from one env file, the agent open to the host.
  echo "TLD_AGENT_BIND=0.0.0.0" >>"$work/.env"
  dc up -d >/dev/null 2>&1
  wait_healthy "$agent_svc" && wait_healthy "$dashboard_svc" || return
  if [[ $(status_code "http://127.0.0.1:$dashboard_port/api/v1/health/live") == 200 ]]; then
    ok "custom_ports: dashboard answers on $dashboard_port"
  else fail "custom_ports: dashboard does not answer on $dashboard_port"; fi
  if [[ $(status_code "http://127.0.0.1:$agent_port/api/logs/status") == 200 ]]; then
    ok "custom_ports: agent answers on $agent_port"
  else fail "custom_ports: agent does not answer on $agent_port"; fi
  first_log custom_ports
}

scenario_renamed() {
  # #230: renamed services and arbitrary container names. The dashboard
  # finds the agent through TLD_AGENT_URL.
  sed -e 's/^  traefik-agent:/  logs-collector:/' -e 's/^  traefik-dashboard:/  logs-ui:/' \
    "$root/docker-compose.yml" >"$work/renamed.yml"
  compose_files=(-f "$work/renamed.yml" -f "$scenario_dir/container-names.yml")
  agent_svc=logs-collector dashboard_svc=logs-ui
  echo "TLD_TEST_NAME=$project" >>"$work/.env"
  echo "TLD_AGENT_URL=http://$project-collector-box:5000" >>"$work/.env"
  dc up -d >/dev/null 2>&1
  wait_healthy "$agent_svc" && wait_healthy "$dashboard_svc" || return
  if [[ $(docker inspect -f '{{.Name}}' "$(cid "$dashboard_svc")") == "/$project-ui-box" ]]; then
    ok "renamed: container names are the configured ones"
  else fail "renamed: container name not applied"; fi
  agent_connected renamed

  # An unresolvable agent host: a clear error, and the dashboard stays up.
  TLD_AGENT_URL=http://no-such-agent:5000 dc up -d "$dashboard_svc" >/dev/null 2>&1
  wait_healthy "$dashboard_svc" >/dev/null || true
  sleep 3
  if dashboard_logs | grep 'no-such-agent' | grep -q 'no such host'; then
    ok "renamed: an unknown agent host is reported by name"
  else fail "renamed: no clear error for an unknown agent host" "$(dashboard_logs | tail -5)"; fi
  if probe "$dashboard_svc"; then ok "renamed: dashboard healthy with an unknown agent host"
  else fail "renamed: dashboard unhealthy with an unknown agent host"; fi
  ready_ok "renamed, unknown agent host"
}

scenario_no_agent() {
  compose_files+=(-f "$scenario_dir/no-agent.yml")
  dc up -d "$dashboard_svc" >/dev/null 2>&1
  wait_healthy "$dashboard_svc" || return
  ready_ok no_agent
  sleep 3
  if ! dashboard_logs | grep -q 'agent stream'; then ok "no_agent: no agent connection attempted"
  else fail "no_agent: the dashboard tried to reach an agent" "$(dashboard_logs | tail -3)"; fi
  hardened "$dashboard_svc"
}

scenario_late_logs() {
  local late=${TLD_COMPOSE_LATE_SECONDS:-60}
  dc up -d >/dev/null 2>&1
  wait_healthy "$agent_svc" && wait_healthy "$dashboard_svc" || return
  if [[ $(agent_status | jq -r .access_path_exists) == false ]]; then ok "late_logs: no access log yet, agent healthy"
  else fail "late_logs: access log unexpectedly present"; fi
  sleep "$late"
  first_log "late_logs (${late}s)"
  restart_count_zero "$agent_svc" "$dashboard_svc"
}

scenario_subpath() {
  local code type
  echo "TLD_BASE_PATH=/logs" >>"$work/.env"
  dc up -d >/dev/null 2>&1
  wait_healthy "$dashboard_svc" || return
  code=$(status_code "http://127.0.0.1:$dashboard_port/logs/")
  type=$(curl -s -o /dev/null -w '%{content_type}' --max-time 5 "http://127.0.0.1:$dashboard_port/logs/")
  if [[ $code == 200 && $type == text/html* ]]; then ok "subpath: the web app is served under /logs/"
  else fail "subpath: /logs/ answered $code ($type)"; fi
  ready_ok subpath
}

scenario_postgres() {
  local files i ready=no out
  compose_files+=(-f "$root/docker-compose.postgres.yml")
  # The secret files, made as the header of docker-compose.postgres.yml says.
  install -d -m 700 "$work/secrets"
  openssl rand -hex 32 >"$work/secrets/postgres-password"
  printf 'postgres://tld:%s@postgres:5432/tld?sslmode=disable\n' \
    "$(cat "$work/secrets/postgres-password")" >"$work/secrets/database-url"
  chmod 644 "$work/secrets/postgres-password" "$work/secrets/database-url"
  dc up -d >/dev/null 2>&1
  wait_healthy postgres 90 && wait_healthy "$agent_svc" && wait_healthy "$dashboard_svc" || return
  ready_ok postgres
  hardened postgres
  if dashboard_logs | grep '"store opened"' | grep -q '"engine":"postgres"'; then ok "postgres: the dashboard opened the PostgreSQL store"
  else fail "postgres: store not PostgreSQL" "$(dashboard_logs | grep -i store | tail -3)"; fi
  files=$(docker run --rm --network none -v "${project}_dashboard-state:/m:ro" --entrypoint ls "$helper_image" -A /m)
  if ! grep -q 'dashboard.db' <<<"$files"; then ok "postgres: no SQLite file in the dashboard state ($(tr '\n' ' ' <<<"$files"))"
  else fail "postgres: a SQLite file appeared in the dashboard state" "$files"; fi
  if ! docker inspect -f '{{.Config.Env}}' "$(cid "$dashboard_svc")" | grep -qi 'sslmode\|postgres://'; then
    ok "postgres: the database URL is not in the container environment"
  else fail "postgres: the database URL is in the environment"; fi
  setup_admin postgres

  # The database restarts under a running dashboard.
  dc restart postgres >/dev/null 2>&1
  wait_healthy postgres 90 >/dev/null || true
  for ((i = 0; i < 60; i++)); do
    if [[ $(status_code "http://127.0.0.1:$dashboard_port/api/v1/health/ready") == 200 ]]; then ready=yes; break; fi
    sleep 1
  done
  if [[ $ready == yes ]]; then ok "postgres: ready again ${i}s after the database restarted"
  else fail "postgres: not ready after the database restarted"; fi
  restart_count_zero "$dashboard_svc"
  dc restart "$dashboard_svc" >/dev/null 2>&1
  wait_healthy "$dashboard_svc" >/dev/null || fail "postgres: not healthy after a dashboard restart"

  # Backup and restore round trip (T08.5): pg_dump, seal, verify, then an
  # emptied schema is restored with pg_restore.
  # The dump is written to the host through stdout, then sealed by the
  # dashboard image from a backups folder owned by its user.
  install -d -o 65532 -g 65532 -m 700 "$work/backups"
  dc exec -T postgres pg_dump --username=tld --dbname=tld --format=custom --schema=public >"$work/backups/tld.dump" 2>"$work/dump.txt"
  chown 65532:65532 "$work/backups/tld.dump"
  if dc run --rm --no-deps -T -v "$work/backups:/backups" "$dashboard_svc" backup --seal /backups/tld.dump >"$work/seal.txt" 2>&1 &&
    dc run --rm --no-deps -T -v "$work/backups:/backups:ro" "$dashboard_svc" backup --verify /backups/tld.dump >>"$work/seal.txt" 2>&1; then
    ok "postgres: pg_dump sealed and verified"
  else fail "postgres: seal or verify failed" "$(cat "$work/dump.txt" "$work/seal.txt")"; fi
  # The schema is lost, then restored with the command restore prints.
  dc stop "$dashboard_svc" >/dev/null 2>&1
  dc exec -T postgres psql --username=tld --dbname=tld -q -c 'DROP SCHEMA public CASCADE;' >/dev/null 2>&1
  if out=$(dc run --rm --no-deps -T -v "$work/backups:/backups:ro" "$dashboard_svc" restore --in /backups/tld.dump 2>&1); then
    ok "postgres: restore checks pass"
  else fail "postgres: restore refused" "$out"; fi
  echo "$out" | sed -E 's#postgres://[^ "]*#postgres://[redacted]#g' | evidence "restore-postgres.txt"
  if dc exec -T postgres pg_restore --clean --if-exists --no-owner --single-transaction \
    --username=tld --dbname=tld <"$work/backups/tld.dump" >"$work/pgr.txt" 2>&1; then
    ok "postgres: pg_restore into the emptied database"
  else fail "postgres: pg_restore failed" "$(cat "$work/pgr.txt")"; fi
  dc start "$dashboard_svc" >/dev/null 2>&1
  wait_healthy "$dashboard_svc" >/dev/null || true
  ready_ok "postgres after restore"
  if [[ $(setup_required) == false ]]; then ok "postgres: the restored state keeps the administrator"
  else fail "postgres: setup required again after restore"; fi
}

scenario_backup_sqlite() {
  local out
  dc up -d >/dev/null 2>&1
  wait_healthy "$agent_svc" && wait_healthy "$dashboard_svc" || return
  setup_admin backup_sqlite
  # A host folder owned by the dashboard's user, made as the header of
  # docker-compose.yml says.
  install -d -o 65532 -g 65532 -m 700 "$work/backups"
  if out=$(dc run --rm --no-deps -T -v "$work/backups:/backups" "$dashboard_svc" backup --out /backups/state.db 2>&1); then
    ok "backup_sqlite: backup taken while the dashboard runs"
  else fail "backup_sqlite: backup failed" "$out"; return; fi
  echo "$out" | evidence "backup-sqlite.txt"
  if dc run --rm --no-deps -T -v "$work/backups:/backups:ro" "$dashboard_svc" backup --verify /backups/state.db >/dev/null 2>&1; then
    ok "backup_sqlite: backup verifies"
  else fail "backup_sqlite: backup does not verify"; fi

  # Restore into a new, empty state volume.
  dc rm -s -f "$dashboard_svc" >/dev/null 2>&1
  docker volume rm "${project}_dashboard-state" >/dev/null 2>&1
  dc up -d "$dashboard_svc" >/dev/null 2>&1
  wait_healthy "$dashboard_svc" >/dev/null || { fail "backup_sqlite: new volume did not start"; return; }
  if [[ $(setup_required) == true ]]; then ok "backup_sqlite: the new volume starts empty"
  else fail "backup_sqlite: the new volume is not empty"; fi
  dc stop "$dashboard_svc" >/dev/null 2>&1
  if out=$(dc run --rm --no-deps -T -v "$work/backups:/backups:ro" "$dashboard_svc" restore --in /backups/state.db --accept-other-install 2>&1); then
    ok "backup_sqlite: restored into the new volume"
  else fail "backup_sqlite: restore refused" "$out"; fi
  echo "$out" | evidence "restore-sqlite.txt"
  dc start "$dashboard_svc" >/dev/null 2>&1
  wait_healthy "$dashboard_svc" >/dev/null || true
  ready_ok "backup_sqlite after restore"
  if [[ $(setup_required) == false ]]; then ok "backup_sqlite: the restored state keeps the administrator"
  else fail "backup_sqlite: setup required again after restore"; fi
}

run_scenarios() {
  docker info >/dev/null 2>&1 || { echo "the scenarios need a running Docker engine" >&2; exit 2; }
  : "${TLD_AGENT_IMAGE:?set TLD_AGENT_IMAGE to a locally built agent image}"
  : "${TLD_DASHBOARD_IMAGE:?set TLD_DASHBOARD_IMAGE to a locally built v4 dashboard image}"
  : "${TLD_IMAGE_TAG:?set TLD_IMAGE_TAG to the tag of those images}"
  local img s names=("$@")
  for img in "$TLD_AGENT_IMAGE:$TLD_IMAGE_TAG" "$TLD_DASHBOARD_IMAGE:$TLD_IMAGE_TAG"; do
    docker image inspect "$img" >/dev/null 2>&1 || { echo "image $img is not here; build it first" >&2; exit 2; }
  done
  if [[ ${#names[@]} -eq 0 ]]; then
    mapfile -t names < <(sed -n 's/^scenario_\([a-z0-9_]*\)() .*/\1/p' "$scenario_dir/lib.sh")
  fi
  for s in "${names[@]}"; do
    declare -F "scenario_$s" >/dev/null || { echo "no scenario $s" >&2; exit 2; }
    echo "== scenario $s"
    run_one "$s"
  done
}
