#!/usr/bin/env bash
# Checks the Kubernetes manifests (k8s/) and the Helm chart
# (charts/traefik-log-dashboard).
#
#   k8s-test.sh static   render both and check what they say
#   k8s-test.sh kind     rehearse on a disposable kind cluster (kind.sh)
#   k8s-test.sh all      both
#
# The static checks need helm, jq, and either kubectl or kustomize, and no
# cluster; YAML is read with yq or with Python's yaml module. They render the
# chart with its default values and with each option (PostgreSQL, an
# existing token Secret, no ingress, no persistence, a digest, the agent
# scaled to 0) and the k8s/ kustomization alone and with its PostgreSQL
# component, and want in every render:
#   - every image pinned to a release tag or a digest, never latest;
#   - every container non-root, with a read-only root filesystem, no
#     privilege escalation, every capability dropped and the RuntimeDefault
#     seccomp profile, and no service account token mounted;
#   - no init container, so no fixed agent host to wait for (#230);
#   - the dashboard's probes on its own /api/v1/health/live and
#     /api/v1/health/ready, never on the agent (#216);
#   - one dashboard and one agent pod at a time: replicas at most 1 and the
#     Recreate strategy, so a replacement never runs beside the old pod;
#   - the Traefik logs mounted read-only and GOMEMLIMIT set;
#   - the agent token taken from a Secret, never written in a manifest;
#   - every setting name one the dashboard or agent reads
#     (server/internal/config, agent/internal/config) or GOMEMLIMIT.
# The chart must refuse a missing token, two dashboards on SQLite, a latest
# tag, an unknown top-level key and v3-only settings.
#
# The kind rehearsal needs Docker, kind and helm, and the images named by
# TLD_AGENT_IMAGE, TLD_DASHBOARD_IMAGE and TLD_IMAGE_TAG, built locally; see
# kind.sh beside this file. Every check runs and is reported; the exit
# status is 1 when any failed, 2 on a usage error.
set -euo pipefail

here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
root=$(cd "$here/../../.." && pwd)
chart=$root/charts/traefik-log-dashboard
failures=0
ok() { echo "ok: $1"; }
fail() {
  echo "FAIL: $1" >&2
  if [[ -n ${2:-} ]]; then sed 's/^/  /' <<<"$2" | head -20 >&2; fi
  failures=$((failures + 1))
}

# A plainly fake token, so a leak shows.
test_token=k8s-test-token

# yaml2json: a stream of YAML documents on stdin to one JSON array of the
# non-empty documents on stdout.
yaml2json() {
  if command -v yq >/dev/null && yq --version 2>&1 | grep -q mikefarah; then
    yq -o=json -I=0 '.' | jq -s '[.[] | select(. != null)]'
  else
    python3 -c 'import json, sys, yaml
print(json.dumps([d for d in yaml.safe_load_all(sys.stdin) if d]))'
  fi
}

kustomize_build() { # kustomize_build DIR
  if command -v kubectl >/dev/null; then
    kubectl kustomize "$1"
  else
    kustomize build "$1"
  fi
}

# The setting names the two binaries read, from their config loaders.
known_settings() {
  grep -rhoE '"[A-Z][A-Z0-9_]{2,}"' "$root/server/internal/config" "$root/agent/internal/config" \
    --include='*.go' --exclude='*_test.go' | tr -d '"' | sort -u
  echo GOMEMLIMIT
}

# check_rendered NAME JSON: the checks that hold for every render.
check_rendered() {
  local name=$1 json=$2 out
  # Each workload's name and pod spec.
  local pods='[.[] | select(.kind == "Deployment" or .kind == "StatefulSet" or .kind == "DaemonSet")
      | {w: .metadata.name, spec: .spec.template.spec}]'

  out=$(jq -r "$pods"' | .[] | .w as $w | (.spec.containers + (.spec.initContainers // []))[]
      | select((.image | test("@sha256:[0-9a-f]{64}$")) | not)
      | select((.image | test(":[^/:@]+$") | not) or (.image | test(":latest$")))
      | "\($w)/\(.name): \(.image)"' <<<"$json")
  if [[ -z $out ]]; then ok "$name: every image has a release tag or a digest, none latest"
  else fail "$name: an image is latest or untagged" "$out"; fi

  out=$(jq -r "$pods"' | .[] | .w as $w | .spec as $p | (.spec.containers + (.spec.initContainers // []))[]
      | .name as $n | (.securityContext // {}) as $c | ($p.securityContext // {}) as $s
      | [ (if (($c.runAsNonRoot // $s.runAsNonRoot) == true) then empty else "runAsNonRoot" end),
          (if (($c.runAsUser // $s.runAsUser // 1) > 0) then empty else "runAsUser 0" end),
          (if $c.readOnlyRootFilesystem == true then empty else "readOnlyRootFilesystem" end),
          (if $c.allowPrivilegeEscalation == false then empty else "allowPrivilegeEscalation false" end),
          (if (($c.capabilities.drop // []) | index("ALL")) != null then empty else "capabilities.drop ALL" end),
          (if (($c.seccompProfile.type // $s.seccompProfile.type) == "RuntimeDefault") then empty else "seccompProfile RuntimeDefault" end)
        ] | select(length > 0) | "\($w)/\($n): missing \(join(", "))"' <<<"$json")
  if [[ -z $out ]]; then ok "$name: every container is non-root and read-only, with no privilege escalation, no capabilities and RuntimeDefault seccomp"
  else fail "$name: a container is not locked down" "$out"; fi

  out=$(jq -r "$pods"' | .[] | select(.spec.automountServiceAccountToken != false) | .w' <<<"$json")
  if [[ -z $out ]]; then ok "$name: no pod mounts a service account token"
  else fail "$name: a pod mounts a service account token" "$out"; fi

  out=$(jq -r "$pods"' | .[] | .w as $w | (.spec.initContainers // [])[] | "\($w)/\(.name): \(.image)"' <<<"$json")
  if [[ -z $out ]]; then ok "$name: no init container waits for the agent"
  else fail "$name: an init container is left" "$out"; fi

  local dash
  dash=$(jq -c '[.[] | select(.kind == "Deployment" and .metadata.name == "traefik-dashboard")] | first // empty' <<<"$json")
  if [[ -z $dash ]]; then
    fail "$name: no traefik-dashboard Deployment"
  else
    out=$(jq -r '.spec.template.spec.containers[] | select(.name == "dashboard")
        | [ (if .livenessProbe.httpGet.path == "/api/v1/health/live" then empty else "liveness on \(.livenessProbe.httpGet.path // "nothing")" end),
            (if .readinessProbe.httpGet.path == "/api/v1/health/ready" then empty else "readiness on \(.readinessProbe.httpGet.path // "nothing")" end),
            (if (.startupProbe == null or .startupProbe.httpGet.path == "/api/v1/health/live") then empty else "startup on \(.startupProbe.httpGet.path)" end)
          ] | join(", ")' <<<"$dash")
    if [[ -z $out ]]; then ok "$name: the dashboard probes its own /api/v1/health/live and /api/v1/health/ready"
    else fail "$name: dashboard probes" "$out"; fi
  fi

  out=$(jq -r '.[] | select(.kind == "Deployment") | select((.spec.replicas // 1) > 1 or .spec.strategy.type != "Recreate")
      | "\(.metadata.name): replicas \(.spec.replicas // 1), strategy \(.spec.strategy.type // "RollingUpdate")"' <<<"$json")
  if [[ -z $out ]]; then ok "$name: at most one pod per Deployment, replaced with Recreate"
  else fail "$name: a Deployment can run two pods at once" "$out"; fi

  local logs
  logs=$(jq -r "$pods"' | .[] | .spec.containers[] | .volumeMounts[]? | select(.mountPath == "/logs") | .name' <<<"$json")
  out=$(jq -r "$pods"' | .[] | .w as $w | .spec.containers[] | .name as $n
      | .volumeMounts[]? | select(.mountPath == "/logs" and .readOnly != true) | "\($w)/\($n)"' <<<"$json")
  if [[ -z $logs ]]; then fail "$name: no container mounts the Traefik logs at /logs"
  elif [[ -z $out ]]; then ok "$name: the Traefik logs are mounted read-only"
  else fail "$name: the Traefik logs are writable" "$out"; fi

  out=$(jq -r "$pods"' | .[] | .w as $w | .spec.containers[]
      | select(([.env[]?.name] | index("GOMEMLIMIT")) == null) | "\($w)/\(.name)"' <<<"$json")
  if [[ -z $out ]]; then ok "$name: every container sets GOMEMLIMIT"
  else fail "$name: GOMEMLIMIT is missing" "$out"; fi

  out=$(jq -r "$pods"' | .[] | .w as $w | .spec.containers[] | .env[]?
      | select(.name | test("TOKEN|PASSWORD|DATABASE_URL$")) | select(.value != null)
      | "\($w): \(.name) has a literal value"' <<<"$json")
  out+=$(jq -r '.[] | select(.kind == "ConfigMap") | .metadata.name as $m | (.data // {}) | keys[]
      | select(test("TOKEN|PASSWORD|DATABASE_URL$")) | "\($m): \(.)"' <<<"$json")
  out+=$(jq -r '.[] | select(.kind == "Secret") | select((.stringData // {}) | tostring | test("REPLACE|CHANGE_ME"))
      | "\(.metadata.name): a placeholder token"' <<<"$json")
  if [[ -z $out ]]; then ok "$name: tokens and database URLs come from Secrets, none written in a manifest"
  else fail "$name: a credential is written in a manifest" "$out"; fi

  local cms used unknown
  cms=$(jq '[.[] | select(.kind == "ConfigMap") | {key: .metadata.name, value: ((.data // {}) | keys)}] | from_entries' <<<"$json")
  used=$(jq -r --argjson cms "$cms" "$pods"' | .[] | .spec.containers[]
      | ((.env[]?.name), (.envFrom[]?.configMapRef.name | $cms[.][]?))' <<<"$json" | sort -u)
  unknown=$(comm -23 <(echo "$used") <(known_settings | sort -u))
  if [[ -z $used ]]; then fail "$name: no settings found"
  elif [[ -z $unknown ]]; then ok "$name: every setting ($(wc -l <<<"$used" | tr -d ' ')) is one the binaries read"
  else fail "$name: settings that no binary reads" "$unknown"; fi
}

render_chart() { # render_chart ARGS... -> JSON
  helm template tld "$chart" --namespace traefik-dashboard "$@" | yaml2json
}

static() {
  local tool
  for tool in helm jq; do command -v $tool >/dev/null || { echo "$tool is needed" >&2; exit 2; }; done
  command -v kubectl >/dev/null || command -v kustomize >/dev/null || { echo "kubectl or kustomize is needed" >&2; exit 2; }
  command -v yq >/dev/null || python3 -c 'import yaml' 2>/dev/null || { echo "yq or Python's yaml module is needed" >&2; exit 2; }

  local json out
  if out=$(helm lint --strict "$chart" --set auth.token=$test_token 2>&1); then ok "helm lint --strict passes"
  else fail "helm lint --strict" "$out"; fi

  local zeros
  zeros=$(printf '%064d' 0)
  local -a variants=(
    "default|--set auth.token=$test_token"
    "existing-secret|--set auth.existingSecret=tld-auth"
    "postgres|--set auth.token=$test_token --set dashboard.database.store=postgres --set dashboard.database.existingSecret=tld-db"
    "no-ingress|--set auth.token=$test_token --set ingress.enabled=false"
    "no-persistence|--set auth.token=$test_token --set agent.persistence.enabled=false --set dashboard.persistence.enabled=false"
    "digest|--set auth.token=$test_token --set agent.image.digest=sha256:$zeros --set dashboard.image.digest=sha256:$zeros"
    "no-agent|--set auth.token=$test_token --set agent.replicaCount=0"
  )
  local v name args
  for v in "${variants[@]}"; do
    name=helm-${v%%|*} args=${v#*|}
    # shellcheck disable=SC2086 # args is a list of words
    if json=$(render_chart $args 2>&1) && jq -e 'length > 0' <<<"$json" >/dev/null 2>&1; then
      ok "$name: the chart renders"
      check_rendered "$name" "$json"
    else
      fail "$name: the chart does not render" "$json"
    fi
  done

  local appver
  appver=$(sed -n 's/^appVersion: *"\{0,1\}\([^"]*\)"\{0,1\}$/\1/p' "$chart/Chart.yaml")
  json=$(render_chart --set auth.token=$test_token)
  if [[ -n $appver && $appver != latest && $(jq -r --arg t ":$appver" '[.[] | select(.kind == "Deployment") | .spec.template.spec.containers[].image | endswith($t)] | all' <<<"$json") == true ]]; then
    ok "helm: images default to the chart's appVersion ($appver)"
  else fail "helm: images do not default to the appVersion" "$(jq -r '.[] | select(.kind == "Deployment") | .spec.template.spec.containers[].image' <<<"$json")"; fi
  json=$(render_chart --set auth.token=$test_token --set ingress.enabled=true)
  if jq -e 'any(.[]; .kind == "IngressRoute")' <<<"$json" >/dev/null; then ok "helm: the IngressRoute renders when enabled"
  else fail "helm: no IngressRoute with ingress.enabled=true"; fi
  json=$(render_chart --set auth.token=$test_token --set ingress.enabled=false)
  if jq -e 'any(.[]; .kind == "IngressRoute") | not' <<<"$json" >/dev/null; then ok "helm: no IngressRoute when disabled"
  else fail "helm: an IngressRoute renders with ingress.enabled=false"; fi
  json=$(render_chart --set auth.token=$test_token --set dashboard.database.store=postgres --set dashboard.database.existingSecret=tld-db)
  if jq -e 'any(.[]; .kind == "Deployment" and .metadata.name == "traefik-dashboard"
      and (.spec.template.spec.containers[0].env | any(.name == "DASHBOARD_STORE" and .value == "postgres"))
      and (.spec.template.spec.containers[0].env | any(.name == "DASHBOARD_DATABASE_URL_FILE"))
      and (.spec.template.spec.volumes | any(.secret.secretName == "tld-db")))' <<<"$json" >/dev/null; then
    ok "helm-postgres: the dashboard reads its database URL from a mounted Secret file"
  else fail "helm-postgres: no PostgreSQL settings or Secret mount"; fi

  # What must not deploy.
  local -a refused=(
    "a missing token|"
    "a latest dashboard tag|--set auth.token=$test_token --set dashboard.image.tag=latest"
    "a latest agent tag|--set auth.token=$test_token --set agent.image.tag=latest"
    "two dashboards on SQLite|--set auth.token=$test_token --set dashboard.replicaCount=2"
    "two agents|--set auth.token=$test_token --set agent.replicaCount=2"
    "PostgreSQL without a Secret|--set auth.token=$test_token --set dashboard.database.store=postgres"
    "an unknown top-level key|--set auth.token=$test_token --set nosuchkey=1"
    "a v3 setting|--set auth.token=$test_token --set dashboard.config.geoipEnabled=true"
  )
  local r
  for r in "${refused[@]}"; do
    name=${r%%|*} args=${r#*|}
    # shellcheck disable=SC2086
    if out=$(helm template tld "$chart" $args 2>&1); then
      fail "helm: the chart renders with $name"
    else
      ok "helm: the chart refuses $name"
    fi
  done

  # The kustomization, alone and with its PostgreSQL component.
  if json=$(kustomize_build "$root/k8s" 2>&1 | yaml2json 2>&1) && jq -e 'length > 0' <<<"$json" >/dev/null 2>&1; then
    ok "kustomize: k8s/ builds"
    check_rendered kustomize "$json"
  else
    fail "kustomize: k8s/ does not build" "$json"
  fi
  if [[ -d $root/k8s/components/postgres ]]; then
    local tmp
    tmp=$(mktemp -d)
    cp -r "$root/k8s" "$tmp/k8s"
    printf '\ncomponents:\n  - components/postgres\n' >>"$tmp/k8s/kustomization.yaml"
    if json=$(kustomize_build "$tmp/k8s" 2>&1 | yaml2json 2>&1) && jq -e 'length > 0' <<<"$json" >/dev/null 2>&1; then
      ok "kustomize-postgres: k8s/ with components/postgres builds"
      check_rendered kustomize-postgres "$json"
      if jq -e 'any(.[]; .kind == "Deployment" and .metadata.name == "traefik-dashboard"
          and (.spec.template.spec.containers[0].env | any(.name == "DASHBOARD_STORE" and .value == "postgres")))' <<<"$json" >/dev/null; then
        ok "kustomize-postgres: the dashboard uses the PostgreSQL store"
      else fail "kustomize-postgres: DASHBOARD_STORE is not postgres"; fi
    else
      fail "kustomize-postgres: does not build" "$json"
    fi
    rm -rf "$tmp"
  else
    fail "kustomize: k8s/components/postgres is missing"
  fi
}

case "${1:-}" in
  static) static ;;
  kind) bash "$here/kind.sh" ;;
  all)
    static
    bash "$here/kind.sh" || failures=$((failures + 1))
    ;;
  *)
    sed -n '2,7p' "$0" | sed 's/^# \{0,1\}//'
    exit 2
    ;;
esac

if [[ $failures -gt 0 ]]; then
  echo "$failures check(s) failed" >&2
  exit 1
fi
echo "all checks passed"
