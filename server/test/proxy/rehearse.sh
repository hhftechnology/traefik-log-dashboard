#!/usr/bin/env bash
# T09.8 real Traefik basicAuth rehearsal. Run after
#   docker compose -f server/test/proxy/compose.yml up -d --wait --build
# It enrolls the first administrator, signs in through Traefik's basicAuth,
# creates an API token, calls the API with it in X-TLD-Token, opens the log
# stream, resumes it with Last-Event-ID, and checks that no credential
# reached the agent's or the dashboard's log. Synthetic credentials only.
# Prints redacted results; exits non-zero on the first failure.
set -euo pipefail

here="$(cd "$(dirname "$0")" && pwd)"
compose=(docker compose -f "$here/compose.yml")
base="http://127.0.0.1:${TLD_REHEARSAL_PORT:-18080}"
basic="synthetic-proxy-user:synthetic-proxy-pass-0001"
admin="synthetic-admin"
password="synthetic-password-rehearsal-0001"
work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
jar="$work/cookies"

fail() { echo "FAIL: $*" >&2; exit 1; }
pass() { echo "ok: $*"; }
code() { curl -s -o "$work/body" -w '%{http_code}' "$@"; }

[[ "$(code "$base/api/v1/health/live")" == 401 ]] || fail "Traefik let a request without Basic through"
pass "Traefik refuses requests without its Basic credential"

[[ "$(code -u "$basic" "$base/api/v1/users")" == 401 ]] || fail "the Basic credential was taken as an app identity"
pass "Basic alone is not an app identity (401 from the dashboard)"

setup_token="$("${compose[@]}" exec -T dashboard cat /data/v4/dashboard/setup-token)"
body=$(printf '{"setupToken":"%s","username":"%s","password":"%s"}' "$setup_token" "$admin" "$password")
[[ "$(code -u "$basic" -H 'Content-Type: application/json' -d "$body" "$base/api/v1/setup")" == 201 ]] || fail "setup: $(cat "$work/body")"
pass "first administrator enrolled through the proxy"

body=$(printf '{"username":"%s","password":"%s"}' "$admin" "$password")
[[ "$(code -u "$basic" -c "$jar" -H 'Sec-Fetch-Site: same-origin' -H 'Content-Type: application/json' -d "$body" "$base/api/v1/sessions")" == 201 ]] || fail "sign-in: $(cat "$work/body")"
[[ "$(code -u "$basic" -b "$jar" -H 'Sec-Fetch-Site: same-origin' "$base/api/v1/sessions/current")" == 200 ]] || fail "session through the proxy"
pass "browser-style sign-in with a cookie through the proxy"

[[ "$(code -u "$basic" -b "$jar" -H 'Sec-Fetch-Site: same-origin' -H 'Content-Type: application/json' \
  -d '{"name":"synthetic-rehearsal","scopes":["logs:read","users:read"]}' "$base/api/v1/me/tokens")" == 201 ]] || fail "create token: $(cat "$work/body")"
token="$(sed -n 's/.*"token":"\([^"]*\)".*/\1/p' "$work/body")"
[[ -n "$token" ]] || fail "no token in the answer"
[[ "$(code -u "$basic" -H "X-TLD-Token: $token" "$base/api/v1/users")" == 200 ]] || fail "token in X-TLD-Token behind Basic"
pass "API token in X-TLD-Token behind Basic Auth"

# Traefik logs our own requests, so the agent has records to stream.
curl -s -m 6 -N -u "$basic" -H "X-TLD-Token: $token" "$base/api/v1/agents/agent-1/logs/stream?tail=5" >"$work/stream1" || true
grep -q '^event: log' "$work/stream1" || fail "no log event on the stream"
last_id="$(grep '^id: ' "$work/stream1" | tail -n 1 | cut -c5-)"
[[ -n "$last_id" ]] || fail "no event id to resume from"
curl -s -u "$basic" -o /dev/null "$base/api/v1/health/live" || true
curl -s -m 6 -N -u "$basic" -H "X-TLD-Token: $token" -H "Last-Event-ID: $last_id" "$base/api/v1/agents/agent-1/logs/stream" >"$work/stream2" || true
grep -q '^event: log' "$work/stream2" || fail "no log event after the reconnect"
pass "stream opened and resumed with Last-Event-ID"

logs="$("${compose[@]}" logs --no-color 2>&1)"
for secret in "synthetic-proxy-pass-0001" "$(printf %s "$basic" | base64)" "${token##*_}" "$password" "synthetic-rehearsal-agent-secret-0001" "$setup_token"; do
  if grep -qF -- "$secret" <<<"$logs"; then
    fail "a credential (${#secret} characters) is in the container logs"
  fi
done
pass "no credential in the Traefik, agent or dashboard logs"
echo "rehearsal passed"
