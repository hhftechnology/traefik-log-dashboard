#!/usr/bin/env bash
# Starts a freshly built image and checks that it answers.
#
#   check-image.sh agent IMAGE VERSION      the agent answers at / and reports VERSION
#   check-image.sh dashboard IMAGE          the dashboard serves its client settings and its page
#
# The container is removed afterwards whatever the result.
set -euo pipefail

component=$1 image=$2 want=${3:-}
name="check-${component}-$$"
trap 'docker rm -f "$name" >/dev/null 2>&1 || true' EXIT

env=()
case "$component" in
  # The agent does not start without a credential; this one is synthetic.
  agent) port=5000 path=/ env=(-e TRAEFIK_LOG_DASHBOARD_AUTH_TOKEN=check-image-synthetic-token) ;;
  # Update checks stay off: a CI check never asks GitHub (T23.2).
  dashboard) port=3000 path=/api/v1/settings/client env=(-e DASHBOARD_UPDATE_CHECKS=off) ;;
  *) echo "Unknown component: $component" >&2; exit 1 ;;
esac

docker run -d --name "$name" "${env[@]}" -p "127.0.0.1::$port" "$image" >/dev/null
host_port=$(docker port "$name" "$port/tcp" | head -1 | sed 's/.*://')

body=''
for _ in $(seq 1 30); do
  if body=$(curl -fsS "http://127.0.0.1:${host_port}${path}" 2>/dev/null); then
    break
  fi
  if [[ "$(docker inspect -f '{{.State.Running}}' "$name")" != true ]]; then
    echo "The $component container stopped:" >&2
    docker logs "$name" >&2
    exit 1
  fi
  body=''
  sleep 1
done

if [[ -z "$body" ]]; then
  echo "The $component container did not answer at $path within 30 seconds:" >&2
  docker logs "$name" >&2
  exit 1
fi

if [[ "$component" == agent ]]; then
  got=$(jq -r '.version' <<<"$body")
  if [[ "$got" != "$want" ]]; then
    echo "The agent reports version '$got', expected '$want'." >&2
    exit 1
  fi
  echo "The agent image starts and reports version $got."
else
  page="$(curl -fsS "http://127.0.0.1:${host_port}/")" || page=""
  grep -q '<div id="root"' <<< "$page" \
    || { echo "The dashboard did not serve its page at /." >&2; exit 1; }
  echo "The dashboard image starts and serves its client settings and page."
fi
