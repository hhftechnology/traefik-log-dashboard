#!/usr/bin/env bash
# Checks the Compose quick start.
#
#   compose-test.sh static     render the Compose files and check them
#   compose-test.sh scenarios  start every scenario in compose-scenarios/lib.sh
#   compose-test.sh all        both
#   compose-test.sh NAME...    the named scenarios, such as fresh or postgres
#
# The static checks need docker compose and jq, and no engine. They render
# docker-compose.yml alone and with docker-compose.postgres.yml, with
# placeholder values, and want:
#   - the agent and dashboard images tagged ${TLD_IMAGE_TAG}, never latest or
#     dev-dashboard, and every other image pinned by digest;
#   - the start refused while TLD_IMAGE_TAG or TLD_AGENT_TOKEN is unset, and
#     no token, password or database URL written in a Compose file;
#   - the Traefik logs mounted read-only, and each service with writable
#     storage of its own that no other service mounts;
#   - health checks that run the binary's own healthcheck subcommand (or
#     pg_isready), with no shell, wget or curl;
#   - every service read-only, with every capability dropped,
#     no-new-privileges, a CPU and a memory limit and a stop grace period;
#   - no fixed container name, no external network and no start order that
#     waits for another service to be healthy.
#
# The scenarios need a running engine and the images named by
# TLD_AGENT_IMAGE, TLD_DASHBOARD_IMAGE and TLD_IMAGE_TAG, built locally.
# Each runs as its own Compose project named tld-v4-test-<scenario> in a
# temporary directory with synthetic logs, and is removed with its volumes
# afterwards. Every check runs and is reported; the exit status is 1 when
# any failed, 2 on a usage error.
set -euo pipefail

here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
root=$(cd "$here/../.." && pwd)
scenario_dir=$here/compose-scenarios
failures=0
ok() { echo "ok: $1"; }
fail() {
  echo "FAIL: $1" >&2
  if [[ -n ${2:-} ]]; then sed 's/^/  /' <<<"$2" | head -20 >&2; fi
  failures=$((failures + 1))
}

# Placeholder values, plainly fake so a leak shows.
placeholder_env=(
  TLD_IMAGE_TAG=compose-test-tag
  TLD_AGENT_TOKEN=compose-test-agent-token
  TLD_SECRETS_DIR=/run/compose-test-secrets
)

# compose ENV_ARRAY_NAME ARGS...: docker compose in the repository root with
# only PATH, HOME and the given variables, so the caller's .env and
# environment do not leak in.
compose_clean() {
  local -n vars=$1
  shift
  (cd "$root" && env -i PATH="$PATH" HOME="${HOME:-/tmp}" "${vars[@]}" \
    docker compose --project-directory "$root" -p tld-static --env-file /dev/null "$@")
}

render() { # render FILE... -> JSON on stdout
  local args=() f
  for f in "$@"; do args+=(-f "$root/$f"); done
  compose_clean placeholder_env "${args[@]}" config --format json
}

# check_rendered NAME JSON: the checks that hold for every rendered set.
check_rendered() {
  local name=$1 json=$2 svc out test services
  services=$(jq -r '.services | keys[]' <<<"$json")

  out=$(jq -r '.services[] | .image' <<<"$json" | while read -r img; do
    case "$img" in
      *traefik-log-dashboard*:compose-test-tag | *@sha256:*) ;;
      *) echo "$img" ;;
    esac
  done)
  if [[ -z $out ]]; then ok "$name: project images use TLD_IMAGE_TAG, others are pinned by digest"
  else fail "$name: images not from TLD_IMAGE_TAG or a digest" "$out"; fi
  out=$(jq -r '.services[] | .image | select(test(":(latest|dev-dashboard)$"))' <<<"$json")
  if [[ -z $out ]]; then ok "$name: no latest or dev-dashboard tag"
  else fail "$name: a moving tag is used" "$out"; fi

  out=$(jq -r '.services[] | .volumes[]? | select(.target == "/logs" and .read_only != true) | .source' <<<"$json")
  if [[ -z $out ]]; then ok "$name: Traefik logs mounted read-only"
  else fail "$name: the log mount is writable" "$out"; fi

  for svc in $services; do
    out=$(jq -r --arg s "$svc" '.services[$s].volumes[]? | select(.read_only != true and .type != "tmpfs") | .source' <<<"$json")
    if [[ -n $out ]]; then ok "$name: $svc has writable storage: $(tr '\n' ' ' <<<"$out")"
    else fail "$name: $svc has no writable volume"; fi
  done
  out=$(jq -r '[.services[] | .volumes[]? | select(.read_only != true and .type != "tmpfs") | .source]
    | group_by(.) | map(select(length > 1) | .[0]) | .[]' <<<"$json")
  if [[ -z $out ]]; then ok "$name: no writable volume is shared"
  else fail "$name: a writable volume is shared" "$out"; fi

  for svc in $services; do
    test=$(jq -c --arg s "$svc" '.services[$s].healthcheck.test // empty' <<<"$json")
    case "$test" in
      '["CMD","/usr/local/bin/agent","healthcheck"]' | '["CMD","/usr/local/bin/dashboard","healthcheck"]' | '["CMD","pg_isready"'*)
        ok "$name: $svc health check runs $(jq -r '.[1]' <<<"$test")" ;;
      *) fail "$name: $svc health check is not the binary's own" "${test:-none}" ;;
    esac
  done

  for svc in $services; do
    out=$(jq -r --arg s "$svc" '.services[$s] |
      [ (if .read_only == true then empty else "read_only" end),
        (if ((.cap_drop // []) | index("ALL")) then empty else "cap_drop ALL" end),
        (if ((.security_opt // []) | index("no-new-privileges:true")) then empty else "no-new-privileges" end),
        (if (.cpus // .deploy.resources.limits.cpus) then empty else "a CPU limit" end),
        (if (.mem_limit // .deploy.resources.limits.memory) then empty else "a memory limit" end),
        (if .stop_grace_period then empty else "stop_grace_period" end),
        (if .container_name then "no fixed container_name" else empty end),
        (if .privileged == true then "not privileged" else empty end) ] | join(", ")' <<<"$json")
    if [[ -z $out ]]; then ok "$name: $svc is read-only, drops every capability, has limits and a grace period"
    else fail "$name: $svc needs $out"; fi
  done

  out=$(jq -r '(.networks // {}) | to_entries[] | select(.value.external == true) | .key' <<<"$json")
  if [[ -z $out ]]; then ok "$name: needs no external network"
  else fail "$name: an external network is required" "$out"; fi
  out=$(jq -r '.services[] | (.depends_on // {}) | to_entries[] | select(.value.condition == "service_healthy") | .key' <<<"$json")
  if [[ -z $out ]]; then ok "$name: nothing waits for another service to be healthy"
  else fail "$name: a service waits for a healthy service" "$out"; fi
}

static() {
  command -v jq >/dev/null || { echo "jq is needed" >&2; exit 2; }
  local json out var
  if json=$(render docker-compose.yml 2>&1); then
    ok "docker-compose.yml renders"
    check_rendered default "$json"
  else
    fail "docker-compose.yml does not render" "$json"
  fi
  if [[ ! -f $root/docker-compose.postgres.yml ]]; then
    fail "docker-compose.postgres.yml is missing"
  elif json=$(render docker-compose.yml docker-compose.postgres.yml 2>&1); then
    ok "docker-compose.yml with docker-compose.postgres.yml renders"
    check_rendered postgres "$json"
    if [[ $(jq -r '.services["traefik-dashboard"].environment.DASHBOARD_STORE // ""' <<<"$json") == postgres ]]; then
      ok "postgres: the dashboard uses the PostgreSQL store"
    else fail "postgres: DASHBOARD_STORE is not postgres"; fi
    if [[ $(jq -r '.services["traefik-dashboard"].environment.DASHBOARD_DATABASE_URL_FILE // ""' <<<"$json") == /run/secrets/* ]]; then
      ok "postgres: the database URL comes from a secret file"
    else fail "postgres: no DASHBOARD_DATABASE_URL_FILE secret"; fi
    if [[ $(jq -r '.services.postgres.environment.POSTGRES_PASSWORD_FILE // ""' <<<"$json") == /run/secrets/* ]]; then
      ok "postgres: the password comes from a secret file"
    else fail "postgres: no POSTGRES_PASSWORD_FILE secret"; fi
  else
    fail "the PostgreSQL override does not render" "$json"
  fi

  for var in TLD_IMAGE_TAG TLD_AGENT_TOKEN; do
    # shellcheck disable=SC2034 # read by compose_clean through a nameref
    local without=()
    mapfile -t without < <(printf '%s\n' "${placeholder_env[@]}" | grep -v "^$var=")
    if out=$(compose_clean without config --quiet 2>&1); then
      fail "the default file renders with $var unset"
    elif grep -q "$var" <<<"$out"; then
      ok "the default file refuses to start without $var"
    else
      fail "unset $var gives an unclear error" "$out"
    fi
  done

  local files=("$root"/docker-compose*.yml)
  [[ -f $root/compose.env.example ]] && files+=("$root/compose.env.example")
  # A hex string as long as a token, or a TOKEN or PASSWORD setting whose
  # value is not a variable, a secret file path or empty.
  out=$(grep -nE '[0-9a-fA-F]{32,}|(TOKEN|PASSWORD)[A-Z_]*(=|:[[:space:]]+)' "${files[@]}" |
    grep -v '@sha256:' |
    grep -vE '(TOKEN|PASSWORD)[A-Z_]*(=|:[[:space:]]+)("?\$\{|/run/secrets/|$)' || true)
  if [[ -z $out ]]; then ok "no literal token or password in the Compose files"
  else fail "a literal credential is written in a Compose file" "$out"; fi
}

case "${1:-}" in
  static) static ;;
  scenarios | all)
    [[ $1 == all ]] && static
    # shellcheck source=compose-scenarios/lib.sh
    source "$scenario_dir/lib.sh"
    run_scenarios
    ;;
  "" | -h | --help)
    sed -n '2,7p' "$0" | sed 's/^# \{0,1\}//'
    exit 2
    ;;
  *)
    # shellcheck source=compose-scenarios/lib.sh
    source "$scenario_dir/lib.sh"
    run_scenarios "$@"
    ;;
esac

if [[ $failures -gt 0 ]]; then
  echo "$failures check(s) failed" >&2
  exit 1
fi
echo "all checks passed"
