#!/usr/bin/env bash
# Checks that one built image keeps the v4 image contract.
#
#   image-contract.sh IMAGE COMPONENT [VERSION]
#
# COMPONENT is agent or dashboard. VERSION, when given, must appear in the
# output of "IMAGE version" and in the org.opencontainers.image.version
# label.
#
# Every image, whatever its platform:
#   - the configured user is numeric and not 0 (no root);
#   - the image has a HEALTHCHECK that runs the binary itself, with no
#     shell, wget or curl;
#   - the OCI labels source, revision, version and licenses are set;
#   - the filesystem holds no shell, wget, curl, Node runtime or
#     node_modules, no database file, no hidden file or folder (which
#     covers .env files and tool or editor folders), no Markdown file, and
#     no mobile/ or docs/ folder;
#   - the binary is built for the image's own platform (read with file).
# An image for the machine's own platform is also started:
#   - "IMAGE healthcheck --help" and "IMAGE version" exit 0 with a read-only
#     root filesystem, every capability dropped and no-new-privileges;
#   - the image runs read-only, with its log folder mounted read-only (agent)
#     and a fresh volume on /data, and "healthcheck" reports it healthy
#     within 20 seconds.
# The filesystem is read with docker create and docker export, so nothing
# runs inside the image for it. Every check runs and is reported; the exit
# status is 1 when any failed, 2 on a usage error. Containers carry the
# label tld-v4-test and are removed afterwards whatever the result.
set -euo pipefail

if [[ $# -lt 2 || $# -gt 3 ]]; then
  echo "Usage: image-contract.sh IMAGE agent|dashboard [VERSION]" >&2
  exit 2
fi
image=$1 component=$2 want_version=${3:-}
case "$component" in
  agent) binary=/usr/local/bin/agent ;;
  dashboard) binary=/usr/local/bin/dashboard ;;
  *)
    echo "Unknown component: $component (want agent or dashboard)" >&2
    exit 2
    ;;
esac

work=$(mktemp -d)
containers=()
volumes=()
cleanup() {
  if [[ ${#containers[@]} -gt 0 ]]; then
    docker rm -f "${containers[@]}" >/dev/null 2>&1 || true
  fi
  if [[ ${#volumes[@]} -gt 0 ]]; then
    docker volume rm -f "${volumes[@]}" >/dev/null 2>&1 || true
  fi
  rm -rf "$work"
}
trap cleanup EXIT
failures=0
ok() { echo "ok: $1"; }
fail() {
  echo "FAIL: $1" >&2
  if [[ -n ${2:-} ]]; then sed 's/^/  /' <<<"$2" | head -20 >&2; fi
  failures=$((failures + 1))
}

inspect() { docker image inspect -f "$1" "$image"; }

# 1. The user.
user=$(inspect '{{.Config.User}}')
uid=${user%%:*}
if [[ $uid =~ ^[0-9]+$ && $uid != 0 ]]; then
  ok "runs as numeric non-root user $user"
else
  fail "the user is '$user', not a numeric non-root user"
fi

# 2. The health check runs the binary directly.
health=$(inspect '{{if .Config.Healthcheck}}{{json .Config.Healthcheck.Test}}{{end}}')
if [[ $health == "[\"CMD\",\"$binary\",\"healthcheck\"]" ]]; then
  ok "HEALTHCHECK runs $binary healthcheck"
else
  fail "HEALTHCHECK is '${health:-none}', want [\"CMD\",\"$binary\",\"healthcheck\"]"
fi

# 3. The OCI labels.
for key in source revision version licenses; do
  value=$(inspect "{{index .Config.Labels \"org.opencontainers.image.$key\"}}")
  if [[ -n $value && $value != "<no value>" ]]; then
    ok "label org.opencontainers.image.$key=$value"
  else
    fail "label org.opencontainers.image.$key is not set"
  fi
  if [[ $key == version && -n $want_version && $value != "$want_version" ]]; then
    fail "label org.opencontainers.image.version is '$value', want '$want_version'"
  fi
done

# 4. The filesystem.
created=$(docker create --label tld-v4-test "$image")
containers+=("$created")
docker export "$created" | tar -t | sed 's|^\./||; s|/$||' >"$work/files"
forbidden='(^|/)(sh|bash|ash|busybox|wget|curl|node|nodejs|npm|npx|pnpm|yarn|corepack)$'
forbidden+='|(^|/)(node_modules|mobile|docs)(/|$)'
# Any hidden name, except the empty marker Docker itself adds to every
# container's root.
forbidden+='|(^|/)\.[^/]'
forbidden+='|\.[mM][dD]$|\.db(-wal|-shm|-journal)?$|\.sqlite[^/]*$|\.node$'
found=$(grep -E "$forbidden" "$work/files" | grep -vx '\.dockerenv' | head -20 || true)
if [[ -z $found ]]; then
  ok "no shell, download tool, Node file, database, hidden or Markdown file ($(wc -l <"$work/files") paths)"
else
  fail "the image holds files it must not" "$found"
fi
if grep -qx "${binary#/}" "$work/files"; then
  ok "holds $binary"
else
  fail "$binary is missing"
fi

# 5. The binary's architecture matches the image's platform.
os=$(inspect '{{.Os}}') arch=$(inspect '{{.Architecture}}') variant=$(inspect '{{.Variant}}')
platform="$os/$arch${variant:+/$variant}"
described=''
if docker cp "$created:$binary" "$work/binary" >/dev/null 2>&1; then
  described=$(file -b "$work/binary")
fi
case "$arch" in
  amd64) expect='x86-64' ;;
  arm64) expect='ARM aarch64' ;;
  arm) expect='32-bit LSB.*ARM' ;;
  *) expect="$arch" ;;
esac
if grep -Eq "$expect" <<<"$described" && grep -q 'statically linked' <<<"$described"; then
  ok "$platform image holds a static $platform binary"
else
  fail "the binary does not match $platform or is not static" "${described:-$binary could not be copied out}"
fi

# 6. Started, on the machine's own platform only.
host_arch=$(docker version -f '{{.Server.Arch}}')
if [[ $arch != "$host_arch" ]]; then
  echo "note: $platform cannot run on this $host_arch machine; the start checks were not run for it"
else
  locked=(--rm --label tld-v4-test --read-only --cap-drop ALL --security-opt no-new-privileges)

  # 7. The subcommands under the tightest settings.
  if out=$(timeout 20 docker run "${locked[@]}" "$image" healthcheck --help 2>&1); then
    ok "'healthcheck --help' exits 0 read-only with no capabilities"
  else
    fail "'healthcheck --help' failed read-only with no capabilities" "$out"
  fi
  if out=$(timeout 20 docker run "${locked[@]}" "$image" version 2>&1); then
    if [[ -z $want_version || $out == *"$want_version"* ]]; then
      ok "'version' prints: $out"
    else
      fail "'version' printed '$out', want it to name $want_version"
    fi
  else
    fail "'version' failed" "$out"
  fi

  # 8. Running read-only with a fresh /data volume and, for the agent,
  # read-only logs.
  name="tld-v4-test-$component-$$"
  volume="tld-v4-test-$component-$$"
  docker volume create --label tld-v4-test "$volume" >/dev/null
  volumes+=("$volume")
  args=(-d --name "$name" --label tld-v4-test --read-only --cap-drop ALL
    --security-opt no-new-privileges -v "$volume:/data")
  if [[ $component == agent ]]; then
    mkdir -p "$work/logs"
    printf '{"ClientHost":"192.0.2.1","RequestMethod":"GET","RequestPath":"/","DownstreamStatus":200}\n' \
      >"$work/logs/access.log"
    : >"$work/logs/traefik.log"
    chmod 0755 "$work/logs"
    chmod 0644 "$work/logs/access.log" "$work/logs/traefik.log"
    args+=(-v "$work/logs:/var/log/traefik:ro")
    # The agent does not start without a credential; this one is synthetic.
    args+=(-e TRAEFIK_LOG_DASHBOARD_AUTH_TOKEN=image-contract-synthetic-token)
  fi
  containers+=("$name")
  started=yes
  docker run "${args[@]}" "$image" >/dev/null 2>"$work/run.err" || started=''
  healthy=''
  for _ in $(seq 1 40); do
    if [[ -z $started || $(docker inspect -f '{{.State.Running}}' "$name" 2>/dev/null) != true ]]; then
      break
    fi
    if docker exec "$name" "$binary" healthcheck >/dev/null 2>&1; then
      healthy=yes
      break
    fi
    sleep 0.5
  done
  if [[ -n $healthy ]]; then
    ok "runs read-only with a fresh /data volume and reports healthy"
  else
    fail "did not report healthy within 20 seconds read-only with a fresh /data volume" \
      "$(cat "$work/run.err"; docker logs "$name" 2>&1)"
  fi
fi

if [[ $failures -ne 0 ]]; then
  echo "$failures check(s) failed for $image ($component)" >&2
  exit 1
fi
echo "All checks passed for $image ($component)"
