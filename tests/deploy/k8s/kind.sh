#!/usr/bin/env bash
# Rehearses the Kubernetes manifests and the Helm chart on a disposable kind
# cluster. Called by k8s-test.sh kind|all.
#
# Needs Docker, kind, helm, kustomize (or kubectl on the host), jq and
# Python's yaml module, and the images named by TLD_AGENT_IMAGE,
# TLD_DASHBOARD_IMAGE and TLD_IMAGE_TAG, built locally; they are loaded into
# the cluster, never pulled or pushed. kubectl runs inside the cluster's node
# (docker exec), so the host needs none. The PostgreSQL scenario pulls the
# pinned image that scripts/postgres-test.sh uses.
#
# Scenarios, in order:
#   kustomize  k8s/ with the test images (and no IngressRoute, as the
#              cluster has no Traefik CRDs): server-side dry run, apply,
#              both pods ready as user 65532, the agent finding a log
#              written on the node, the dashboard ready with the agent
#              scaled to 0 (#216), a deleted dashboard pod replaced
#   helm       the chart in a second namespace: install, upgrade with a
#              changed value while counting dashboard pods (never more than
#              one), rollback, values as deployed equal values as given,
#              uninstall
#   postgres   the chart with dashboard.database.store=postgres and a
#              disposable PostgreSQL: ready on PostgreSQL, ready again after
#              the database pod restarts with the dashboard not restarted,
#              no SQLite store opened
#
# TLD_KIND_CLUSTER names the cluster (default tld-v4-test); it is created
# from kind-config.yaml when missing and deleted at the end unless
# TLD_KIND_KEEP=1. TLD_K8S_EVIDENCE names a folder for pod events and logs.
# Exit status 1 when any check failed.
set -euo pipefail

here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
root=$(cd "$here/../../.." && pwd)
chart=$root/charts/traefik-log-dashboard
cluster=${TLD_KIND_CLUSTER:-tld-v4-test}
node=$cluster-control-plane
agent_image=${TLD_AGENT_IMAGE:?set TLD_AGENT_IMAGE, TLD_DASHBOARD_IMAGE and TLD_IMAGE_TAG to locally built images}
dashboard_image=${TLD_DASHBOARD_IMAGE:?set TLD_DASHBOARD_IMAGE}
tag=${TLD_IMAGE_TAG:?set TLD_IMAGE_TAG}
postgres_image=$(sed -n "s/^image='\(.*\)'$/\1/p" "$root/scripts/postgres-test.sh")
evidence=${TLD_K8S_EVIDENCE:-}
failures=0
ok() { echo "ok: $1"; }
fail() {
  echo "FAIL: $1" >&2
  if [[ -n ${2:-} ]]; then sed 's/^/  /' <<<"$2" | head -20 >&2; fi
  failures=$((failures + 1))
}
note() { echo "-- $1"; }

for tool in docker kind helm jq python3; do
  command -v $tool >/dev/null || { echo "$tool is needed" >&2; exit 2; }
done

kc() { docker exec -i "$node" kubectl "$@"; }
kustomize_build() {
  if command -v kustomize >/dev/null; then kustomize build "$1"; else kubectl kustomize "$1"; fi
}
deployment_images() { # YAML on stdin -> sorted JSON list of Deployment images
  python3 -c 'import json, sys, yaml
print(json.dumps(sorted(d["spec"]["template"]["spec"]["containers"][0]["image"]
  for d in yaml.safe_load_all(sys.stdin) if d and d.get("kind") == "Deployment"), separators=(",", ":")))'
}
random_hex() { head -c "$1" /dev/urandom | od -An -tx1 | tr -d ' \n'; }
# wait_ready NS DEPLOYMENT [SECONDS]
wait_ready() {
  kc -n "$1" rollout status "deployment/$2" --timeout="${3:-180}s" >/dev/null 2>&1
}
pod_of() { # pod_of NS NAME-LABEL
  kc -n "$1" get pod -l "app.kubernetes.io/name=$2" -o jsonpath='{.items[0].metadata.name}'
}
ready_of() { # ready_of NS NAME-LABEL -> True or False
  kc -n "$1" get pod -l "app.kubernetes.io/name=$2" \
    -o jsonpath='{.items[0].status.conditions[?(@.type=="Ready")].status}' 2>/dev/null || true
}
restarts_of() {
  kc -n "$1" get pod -l "app.kubernetes.io/name=$2" -o jsonpath='{.items[0].status.containerStatuses[0].restartCount}'
}
service_get() { # service_get NS SERVICE:PORT PATH, through the API server's proxy
  kc get --raw "/api/v1/namespaces/$1/services/$2/proxy$3" 2>&1
}
collect() { # collect NS: events and logs into the evidence folder
  [[ -n $evidence ]] || return 0
  kc -n "$1" get events --sort-by=.lastTimestamp >"$evidence/events-$1.txt" 2>&1 || true
  kc -n "$1" get pods -o wide >"$evidence/pods-$1.txt" 2>&1 || true
  local name
  for name in agent dashboard; do
    kc -n "$1" logs -l "app.kubernetes.io/name=$name" --tail=200 >"$evidence/logs-$1-$name.txt" 2>&1 || true
  done
}

# A Traefik access log on the node, at the default hostPath, one JSON line a
# second, written as root with mode 0644 so the agent can read it.
start_log_writer() {
  docker exec "$node" mkdir -p /var/log/traefik
  docker exec -d "$node" sh -c 'i=0; while true; do i=$((i+1));
    printf "{\"ClientHost\":\"192.0.2.%d\",\"RequestMethod\":\"GET\",\"RequestPath\":\"/k8s-test/%d\",\"DownstreamStatus\":200,\"Duration\":1000000,\"ServiceName\":\"test@docker\",\"time\":\"%s\"}\n" $((i % 250 + 1)) $i "$(date -u +%Y-%m-%dT%H:%M:%SZ)" >> /var/log/traefik/access.log;
    sleep 1; done'
}

setup_cluster() {
  if kind get clusters 2>/dev/null | grep -qx "$cluster"; then
    note "using the existing cluster $cluster"
  else
    local cfg
    cfg=$(mktemp)
    sed "s/^name: .*/name: $cluster/" "$here/kind-config.yaml" >"$cfg"
    if ! kind create cluster --config "$cfg" --wait 180s >/dev/null 2>&1; then
      rm -f "$cfg"
      fail "kind could not create the cluster $cluster"
      exit 1
    fi
    rm -f "$cfg"
  fi
  ok "cluster $cluster: Kubernetes $(kc version -o json 2>/dev/null | jq -r '.serverVersion.gitVersion'), $(kind version | awk '{print $1, $2}')"
  kind load docker-image --name "$cluster" "$agent_image:$tag" "$dashboard_image:$tag" >/dev/null
  ok "loaded $agent_image:$tag and $dashboard_image:$tag"
  start_log_writer
}

# Checks shared by every scenario: user, ready, the agent reading the log,
# the dashboard answering through its Service.
check_running() { # check_running NAME NS
  local name=$1 ns=$2 app uid status=""
  for app in agent dashboard; do
    uid=$(kc -n "$ns" get pod -l "app.kubernetes.io/name=$app" -o jsonpath='{.items[0].spec.securityContext.runAsUser}')
    if [[ $(ready_of "$ns" $app) == True && $uid == 65532 ]]; then ok "$name: $app ready as user 65532"
    else fail "$name: $app not ready as 65532 (ready $(ready_of "$ns" $app), user $uid)"; fi
  done
  for _ in $(seq 1 30); do
    status=$(service_get "$ns" traefik-agent:5000 /api/logs/status || true)
    [[ $(jq -r '.access_path_exists // false' <<<"$status" 2>/dev/null) == true ]] && break
    sleep 2
  done
  if [[ $(jq -r '.access_path_exists // false' <<<"$status" 2>/dev/null) == true ]]; then
    ok "$name: the agent finds the access log written on the node (access_path_exists)"
    [[ -n $evidence ]] && jq . <<<"$status" >"$evidence/agent-status-$name.json"
  else fail "$name: the agent does not see the access log" "$status"; fi
  local live ready
  live=$(service_get "$ns" traefik-dashboard:3000 /api/v1/health/live || true)
  ready=$(service_get "$ns" traefik-dashboard:3000 /api/v1/health/ready || true)
  [[ -n $evidence ]] && echo "$ready" >"$evidence/dashboard-ready-$name.json"
  if jq -e . <<<"$live" >/dev/null 2>&1 && jq -e . <<<"$ready" >/dev/null 2>&1; then
    ok "$name: the dashboard answers live and ready through its Service"
  else fail "$name: dashboard health through the Service" "live: $live"$'\n'"ready: $ready"; fi
}

scenario_kustomize() {
  local ns=traefik-dashboard tmp out start
  tmp=$(mktemp -d)
  cat >"$tmp/kustomization.yaml" <<EOF
apiVersion: kustomize.config.k8s.io/v1beta1
kind: Kustomization
resources:
  - base
images:
  - name: hhftechnology/traefik-log-dashboard-agent
    newName: $agent_image
    newTag: "$tag"
  - name: hhftechnology/traefik-log-dashboard
    newName: $dashboard_image
    newTag: "$tag"
patches:
  - target: {kind: IngressRoute}
    patch: |-
      \$patch: delete
      apiVersion: traefik.io/v1alpha1
      kind: IngressRoute
      metadata:
        name: traefik-dashboard
EOF
  cp -r "$root/k8s" "$tmp/base"
  kustomize_build "$tmp" >"$tmp/rendered.yaml"
  # The namespace first: a server-side dry run does not create it for the
  # objects after it.
  kc create namespace $ns >/dev/null
  if out=$(kc apply --dry-run=server -f - <"$tmp/rendered.yaml" 2>&1); then ok "kustomize: server-side dry run accepts the manifests"
  else fail "kustomize: server-side dry run" "$out"; fi
  kc apply -f - <"$tmp/rendered.yaml" >/dev/null
  kc -n $ns create secret generic traefik-dashboard-auth --from-literal=auth-token="$(random_hex 32)" >/dev/null
  start=$SECONDS
  if wait_ready $ns traefik-agent && wait_ready $ns traefik-dashboard; then
    ok "kustomize: both Deployments ready $((SECONDS - start))s after the Secret was created"
  else fail "kustomize: rollout" "$(kc -n $ns get pods -o wide 2>&1)"; fi
  check_running kustomize $ns

  local want got
  want=$(deployment_images <"$tmp/rendered.yaml")
  got=$(kc -n $ns get deploy -o json | jq -c '[.items[].spec.template.spec.containers[0].image] | sort')
  if [[ $want == "$got" ]]; then ok "kustomize: deployed images match the render"
  else fail "kustomize: deployed images differ" "render $want"$'\n'"cluster $got"; fi

  # #216: the dashboard stays ready with no agent.
  kc -n $ns scale deployment/traefik-agent --replicas=0 >/dev/null
  kc -n $ns wait --for=delete pod -l app.kubernetes.io/name=agent --timeout=90s >/dev/null 2>&1 || true
  sleep 25
  if [[ $(ready_of $ns dashboard) == True && $(restarts_of $ns dashboard) == 0 ]]; then
    ok "kustomize: the dashboard stays ready, not restarted, with the agent scaled to 0 (#216)"
  else fail "kustomize: dashboard without the agent" "ready $(ready_of $ns dashboard), restarts $(restarts_of $ns dashboard)"; fi
  kc -n $ns scale deployment/traefik-agent --replicas=1 >/dev/null
  wait_ready $ns traefik-agent || fail "kustomize: the agent did not come back"

  # A deleted dashboard pod is replaced and becomes ready.
  local old
  old=$(pod_of $ns dashboard)
  start=$SECONDS
  kc -n $ns delete pod "$old" --wait=true >/dev/null
  if wait_ready $ns traefik-dashboard && [[ $(pod_of $ns dashboard) != "$old" && $(ready_of $ns dashboard) == True ]]; then
    ok "kustomize: a deleted dashboard pod is replaced and ready in $((SECONDS - start))s"
  else fail "kustomize: dashboard pod replacement"; fi
  collect $ns
  kc delete namespace $ns --wait=true >/dev/null
  rm -rf "$tmp"
}

# watch_pods NS FILE: counts dashboard pods that are pending or running
# every half second until FILE.stop exists, keeping the largest count in
# FILE. An old pod whose process has exited (phase Succeeded or Failed) can
# still be listed while it is removed; it holds no state, so it is not
# counted.
watch_pods() {
  local ns=$1 file=$2 max=0 n
  while [[ ! -e $file.stop ]]; do
    n=$(kc -n "$ns" get pod -l app.kubernetes.io/name=dashboard --no-headers \
      -o custom-columns=P:.status.phase 2>/dev/null | grep -cE 'Pending|Running|Unknown' || true)
    ((n > max)) && max=$n
    echo "$max" >"$file"
    sleep 0.5
  done
}

image_args=(--set agent.image.repository="$agent_image" --set agent.image.tag="$tag"
  --set agent.image.pullPolicy=Never
  --set dashboard.image.repository="$dashboard_image" --set dashboard.image.tag="$tag"
  --set dashboard.image.pullPolicy=Never --set ingress.enabled=false)

scenario_helm() {
  local ns=tld-helm kubeconfig out start token
  kubeconfig=$(mktemp)
  kind get kubeconfig --name "$cluster" >"$kubeconfig"
  local -a h=(helm --kubeconfig "$kubeconfig")
  token=$(random_hex 32)
  kc create namespace $ns >/dev/null
  if out=$("${h[@]}" template tld "$chart" --namespace $ns --set namespace=$ns --set auth.token="$token" "${image_args[@]}" |
    kc apply --dry-run=server -f - 2>&1); then ok "helm: server-side dry run accepts the render"
  else fail "helm: server-side dry run" "$out"; fi

  start=$SECONDS
  if out=$("${h[@]}" install tld "$chart" --namespace $ns --set namespace=$ns --set auth.token="$token" "${image_args[@]}" \
    --wait=watcher --timeout 4m 2>&1); then
    ok "helm: install --wait=watcher finished in $((SECONDS - start))s"
  else fail "helm: install" "$out"; fi
  check_running helm $ns

  local rendered deployed
  rendered=$("${h[@]}" get manifest tld -n $ns | deployment_images)
  deployed=$(kc -n $ns get deploy -o json | jq -c '[.items[].spec.template.spec.containers[0].image] | sort')
  if [[ $rendered == "$deployed" ]]; then ok "helm: deployed images match the release manifest"
  else fail "helm: deployed images differ" "manifest $rendered"$'\n'"cluster $deployed"; fi

  # Upgrade with a changed value; never two dashboard pods.
  local count old watcher
  count=$(mktemp)
  old=$(pod_of $ns dashboard)
  watch_pods $ns "$count" &
  watcher=$!
  start=$SECONDS
  if out=$("${h[@]}" upgrade tld "$chart" --namespace $ns --reuse-values --set dashboard.config.basePath=/logs \
    --wait=watcher --timeout 4m 2>&1); then ok "helm: upgrade with a changed value finished in $((SECONDS - start))s"
  else fail "helm: upgrade" "$out"; fi
  sleep 2
  touch "$count.stop"
  wait $watcher || true
  if [[ $(cat "$count") -le 1 ]]; then ok "helm: at most $(cat "$count") dashboard pod pending or running at any time during the upgrade"
  else fail "helm: $(cat "$count") dashboard pods at once during the upgrade"; fi
  if [[ $(pod_of $ns dashboard) != "$old" && $(kc -n $ns get cm dashboard-config -o jsonpath='{.data.DASHBOARD_BASE_PATH}') == /logs ]]; then
    ok "helm: the upgrade replaced the dashboard pod with DASHBOARD_BASE_PATH=/logs"
  else fail "helm: the changed value did not reach a new pod"; fi
  if grep -qi '<html' <<<"$(service_get $ns traefik-dashboard:3000 /logs/ | head -c 2000)"; then
    ok "helm: the web app answers under /logs/"
  else fail "helm: no web app under /logs/ after the upgrade"; fi

  start=$SECONDS
  if out=$("${h[@]}" rollback tld 1 --namespace $ns --wait=watcher --timeout 4m 2>&1) &&
    [[ -z $(kc -n $ns get cm dashboard-config -o jsonpath='{.data.DASHBOARD_BASE_PATH}') ]] && wait_ready $ns traefik-dashboard; then
    ok "helm: rollback to revision 1 restored the setting in $((SECONDS - start))s"
  else fail "helm: rollback" "$out"; fi

  local given
  given=$("${h[@]}" get values tld -n $ns -o json | jq -c 'del(.auth.token) | del(.auth | select(. == {}))')
  if [[ $(jq -r '[.dashboard.image.tag, .agent.image.tag, .namespace, (.dashboard.config.basePath // "unset")] | join(" ")' <<<"$given") == "$tag $tag $ns unset" ]]; then
    ok "helm: the rolled-back release holds the values it was installed with"
  else fail "helm: release values after the rollback" "$given"; fi
  collect $ns

  if out=$("${h[@]}" uninstall tld --namespace $ns --wait 2>&1); then ok "helm: uninstall"
  else fail "helm: uninstall" "$out"; fi
  if [[ $(kc -n $ns get pvc -o name 2>/dev/null | sort | tr '\n' ' ') == "persistentvolumeclaim/agent-position-data persistentvolumeclaim/dashboard-data " &&
    -z $(kc -n $ns get deploy -o name 2>/dev/null) ]]; then
    ok "helm: uninstall removed the Deployments and kept both claims"
  else fail "helm: after uninstall" "$(kc -n $ns get all,pvc 2>&1)"; fi
  kc delete namespace $ns --wait=true >/dev/null 2>&1 || true
  rm -f "$kubeconfig" "$count" "$count.stop"
}

scenario_postgres() {
  local ns=tld-pg kubeconfig out pass start
  kubeconfig=$(mktemp)
  kind get kubeconfig --name "$cluster" >"$kubeconfig"
  local -a h=(helm --kubeconfig "$kubeconfig")
  # The pinned image for this machine's platform only, tagged for the node:
  # kind load cannot import a multi-platform index.
  local platform
  platform=linux/$(docker version -f '{{.Server.Arch}}')
  docker pull -q --platform "$platform" "$postgres_image" >/dev/null
  docker tag "$postgres_image" tld-v4-test/postgres:pinned
  docker save --platform "$platform" tld-v4-test/postgres:pinned |
    docker exec -i "$node" ctr --namespace=k8s.io images import --snapshotter=overlayfs - >/dev/null 2>&1 ||
    fail "postgres: could not load $postgres_image into the node"
  pass=$(random_hex 24)
  kc create namespace $ns >/dev/null
  kc -n $ns create secret generic tld-postgres --from-literal=password="$pass" >/dev/null
  kc -n $ns create secret generic tld-db \
    --from-literal=database-url="postgres://tld:$pass@postgres:5432/tld?sslmode=disable" >/dev/null
  kc -n $ns apply -f - >/dev/null <<EOF
apiVersion: v1
kind: PersistentVolumeClaim
metadata: {name: postgres-data}
spec: {accessModes: [ReadWriteOnce], resources: {requests: {storage: 256Mi}}}
---
apiVersion: v1
kind: Service
metadata: {name: postgres}
spec:
  selector: {app: postgres}
  ports: [{port: 5432}]
---
apiVersion: apps/v1
kind: Deployment
metadata: {name: postgres}
spec:
  replicas: 1
  strategy: {type: Recreate}
  selector: {matchLabels: {app: postgres}}
  template:
    metadata: {labels: {app: postgres}}
    spec:
      automountServiceAccountToken: false
      securityContext: {runAsNonRoot: true, runAsUser: 999, runAsGroup: 999, fsGroup: 999}
      containers:
        - name: postgres
          image: tld-v4-test/postgres:pinned
          imagePullPolicy: Never
          env:
            - {name: POSTGRES_USER, value: tld}
            - {name: POSTGRES_DB, value: tld}
            - {name: POSTGRES_PASSWORD, valueFrom: {secretKeyRef: {name: tld-postgres, key: password}}}
            - {name: PGDATA, value: /var/lib/postgresql/data/pg}
          volumeMounts: [{name: data, mountPath: /var/lib/postgresql/data}]
          readinessProbe:
            exec: {command: [pg_isready, --username=tld, --dbname=tld]}
            periodSeconds: 2
      volumes: [{name: data, persistentVolumeClaim: {claimName: postgres-data}}]
EOF
  wait_ready $ns postgres 180 || fail "postgres: the database did not start" "$(kc -n $ns get pods 2>&1)"

  start=$SECONDS
  if out=$("${h[@]}" install tld "$chart" --namespace $ns --set namespace=$ns --set createNamespace=false \
    --set auth.token="$pass" --set dashboard.database.store=postgres --set dashboard.database.existingSecret=tld-db \
    "${image_args[@]}" --wait=watcher --timeout 4m 2>&1); then ok "postgres: install finished in $((SECONDS - start))s"
  else fail "postgres: install" "$out"; fi
  check_running postgres $ns
  local logs opened
  logs=$(kc -n $ns logs -l app.kubernetes.io/name=dashboard --tail=-1 2>&1)
  opened=$(grep -i 'store opened' <<<"$logs" || true)
  if grep -qi postgres <<<"$opened" && ! grep -qi sqlite <<<"$opened"; then
    ok "postgres: the dashboard opened the PostgreSQL store, not SQLite"
  else fail "postgres: no PostgreSQL store opened line" "$(grep -i store <<<"$logs" | head -5)"; fi
  if ! grep -q "$pass" <<<"$logs"; then ok "postgres: the password is not in the dashboard's log"
  else fail "postgres: the password is in the dashboard's log"; fi

  # The database restarts; the dashboard recovers without a restart.
  local before went_unready=no
  before=$(restarts_of $ns dashboard)
  start=$SECONDS
  kc -n $ns delete pod -l app=postgres --wait=false >/dev/null
  for _ in $(seq 1 30); do
    if [[ $(ready_of $ns dashboard) == False ]]; then went_unready=yes; break; fi
    sleep 1
  done
  wait_ready $ns postgres 180 || fail "postgres: the database did not come back"
  for _ in $(seq 1 60); do [[ $(ready_of $ns dashboard) == True ]] && break; sleep 2; done
  if [[ $(ready_of $ns dashboard) == True && $(restarts_of $ns dashboard) == "$before" ]]; then
    ok "postgres: the dashboard is ready again $((SECONDS - start))s after the database pod was deleted, not restarted (went unready: $went_unready)"
  else fail "postgres: after the database restart" "ready $(ready_of $ns dashboard), restarts $(restarts_of $ns dashboard)"; fi
  logs=$(kc -n $ns logs -l app.kubernetes.io/name=dashboard --tail=-1 2>&1)
  if ! grep -i 'store opened' <<<"$logs" | grep -qi sqlite; then ok "postgres: never fell back to SQLite"
  else fail "postgres: a SQLite store was opened"; fi
  collect $ns
  "${h[@]}" uninstall tld --namespace $ns --wait >/dev/null 2>&1 || fail "postgres: uninstall"
  kc delete namespace $ns --wait=true >/dev/null 2>&1 || true
  rm -f "$kubeconfig"
}

if [[ -n $evidence ]]; then mkdir -p "$evidence"; fi
setup_cluster
scenario_kustomize
scenario_helm
scenario_postgres
if [[ ${TLD_KIND_KEEP:-} != 1 ]]; then
  kind delete cluster --name "$cluster" >/dev/null 2>&1 && ok "cluster $cluster deleted"
fi

if [[ $failures -gt 0 ]]; then
  echo "$failures kind check(s) failed" >&2
  exit 1
fi
echo "all kind checks passed"
