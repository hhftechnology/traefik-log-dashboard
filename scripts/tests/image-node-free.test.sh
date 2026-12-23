#!/usr/bin/env bash
# Checks that a dashboard image runs the Go server with the web app and
# carries no Node runtime.
#
#   image-node-free.test.sh IMAGE
#
# Fails when the image's filesystem holds node, npm, npx, pnpm, yarn or
# corepack, a node_modules directory or a compiled Node addon (*.node);
# when it runs as root; when GET /api/v1/health/live does not answer
# {"status":"ok"} within 5 seconds of the start; when / or a deep link does
# not return the web app's page; when the same image started with
# DASHBOARD_BASE_PATH=/logs does not serve the page under /logs/ with
# <base href="/logs/">; or when "IMAGE healthcheck" does not report the
# running server healthy. Every check runs and is reported; the exit status
# is 1 when any failed. The image's filesystem is read with docker create
# and docker export, so no shell is needed inside it. Containers are
# removed afterwards whatever the result.
set -euo pipefail

if [[ $# -ne 1 ]]; then
  echo "Usage: image-node-free.test.sh IMAGE" >&2
  exit 2
fi

image=$1
tag="node-free-$$"
work=$(mktemp -d)
containers=()
cleanup() {
  if [[ ${#containers[@]} -gt 0 ]]; then
    docker rm -f "${containers[@]}" >/dev/null 2>&1 || true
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

# 1. The filesystem.
created=$(docker create "$image")
containers+=("$created")
docker export "$created" | tar -t >"$work/files"
found=$(grep -E '(^|/)(node|nodejs|npm|npx|pnpm|yarn|corepack)$|(^|/)node_modules(/|$)|\.node$' "$work/files" | head -20 || true)
if [[ -z $found ]]; then
  ok "no Node runtime, package manager, node_modules or *.node file ($(wc -l <"$work/files") paths)"
else
  fail "the image holds Node files" "$found"
fi

# 2. The user.
user=$(docker image inspect -f '{{.Config.User}}' "$image")
if [[ -n $user && ${user%%:*} != root && ${user%%:*} != 0 ]]; then
  ok "runs as user $user"
else
  fail "runs as root (Config.User is '${user}')"
fi

# start NAME [ENV...] runs the image and prints its host port for 3000.
start() {
  local name=$1
  shift
  local args=()
  for e in "$@"; do args+=(-e "$e"); done
  docker run -d --name "$name" "${args[@]}" -p 127.0.0.1::3000 "$image" >/dev/null
  docker port "$name" 3000/tcp | head -1 | sed 's/.*://'
}

# 3. Live health within 5 seconds of the start.
root_name="$tag-root"
containers+=("$root_name")
started=$(date +%s%N)
port=$(start "$root_name")
live=''
for _ in $(seq 1 50); do
  # Only the health body counts: a server that answers every path with
  # its page would pass a status check alone.
  if live=$(curl -fsS --max-time 1 "http://127.0.0.1:$port/api/v1/health/live" 2>/dev/null) \
    && grep -q '"status":"ok"' <<<"$live"; then
    break
  fi
  live=''
  sleep 0.1
done
ready_ms=$((($(date +%s%N) - started) / 1000000))
if [[ -n $live ]]; then
  ok "live health answered ${ready_ms} ms after docker run: $live"
else
  fail "live health did not answer {\"status\":\"ok\"} within 5 seconds" "$(docker logs "$root_name" 2>&1)"
fi

# 4. The web app at / and at a deep link.
for path in / /settings/alerts; do
  page=$(curl -fsS --max-time 5 "http://127.0.0.1:$port$path" 2>/dev/null || true)
  if grep -q '<div id="root"' <<<"$page"; then
    ok "serves the web app at $path"
  else
    fail "does not serve the web app at $path"
  fi
done

# 5. The health probe built into the image, next to the running server.
if out=$(docker run --rm --network "container:$root_name" "$image" healthcheck 2>&1); then
  ok "'healthcheck' reports the running server healthy"
else
  fail "'healthcheck' did not report the running server healthy" "$out"
fi

# 6. The same image under a base path.
sub_name="$tag-sub"
containers+=("$sub_name")
sub_port=$(start "$sub_name" DASHBOARD_BASE_PATH=/logs)
page=''
for _ in $(seq 1 50); do
  if page=$(curl -fsS --max-time 1 "http://127.0.0.1:$sub_port/logs/" 2>/dev/null); then
    break
  fi
  page=''
  sleep 0.1
done
if grep -q '<base href="/logs/">' <<<"$page" && grep -q '<div id="root"' <<<"$page"; then
  ok "serves the web app under /logs/ with its base href"
else
  fail "does not serve the web app under /logs/ with <base href=\"/logs/\">" "$(docker logs "$sub_name" 2>&1)"
fi

if [[ $failures -ne 0 ]]; then
  echo "$failures check(s) failed for $image" >&2
  exit 1
fi
echo "All checks passed for $image"
