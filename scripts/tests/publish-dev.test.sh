#!/usr/bin/env bash
# Tests scripts/ci/publish-dev.sh with fake gh and docker commands: the
# dev-dashboard tags move only while the branch still points at the run's
# commit, only after every digest file checks out, agent before dashboard on
# both registries, and a tag that resolves elsewhere afterwards fails.
set -euo pipefail

root=$(cd "$(dirname "$0")/../.." && pwd)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
failures=0
sha=1111111111111111111111111111111111111111
agent=sha256:$(printf 'a%.0s' {1..64})
dashboard=sha256:$(printf 'd%.0s' {1..64})

mkdir -p "$work/bin"
# gh answers FAKE_HEAD as the branch head.
cat >"$work/bin/gh" <<'FAKE'
#!/usr/bin/env bash
echo "gh $*" >>"$FAKE_LOG"
echo "$FAKE_HEAD"
FAKE
# docker records each call; inspect answers the digest of the last create,
# or FAKE_RESOLVED when that is set.
cat >"$work/bin/docker" <<'FAKE'
#!/usr/bin/env bash
echo "docker $*" >>"$FAKE_LOG"
if [[ "$*" == *"imagetools create"* ]]; then
  echo "${@: -1}" | sed 's/.*@//' >"$FAKE_LOG.last"
elif [[ "$*" == *"imagetools inspect"* ]]; then
  printf '{"digest":"%s"}\n' "${FAKE_RESOLVED:-$(cat "$FAKE_LOG.last")}"
fi
FAKE
chmod +x "$work/bin/gh" "$work/bin/docker"

fail() {
  echo "FAIL $1"
  failures=$((failures + 1))
}

digests() {
  rm -rf "$work/digests"
  mkdir -p "$work/digests"
  echo "agent $agent v4.0.0" >"$work/digests/agent.digest"
  echo "dashboard $dashboard v4.0.0" >"$work/digests/dashboard.digest"
}

run() {
  local name=$1 want=$2 status=0
  : >"$work/log"
  PATH="$work/bin:$PATH" FAKE_LOG="$work/log" GITHUB_REPOSITORY=hhftechnology/traefik-log-dashboard \
    GITHUB_SHA=$sha bash "$root/scripts/ci/publish-dev.sh" "$work/digests" >"$work/out" 2>&1 || status=$?
  if [[ $status -ne $want ]]; then
    fail "$name: exit $status, want $want"
    sed 's/^/    /' "$work/out"
    return 1
  fi
  echo "ok   $name"
}

creates() { grep -c 'imagetools create' "$work/log" || true; }

digests
if FAKE_HEAD=$sha run 'moves every tag when the branch has not moved' 0; then
  [[ $(creates) -eq 4 ]] || fail 'expected four tag moves'
  order=$(grep 'imagetools create' "$work/log" | sed 's/.* -t //; s/ .*//' | paste -sd ' ' -)
  want='docker.io/hhftechnology/traefik-log-dashboard-agent:dev-dashboard ghcr.io/hhftechnology/traefik-log-dashboard-agent:dev-dashboard docker.io/hhftechnology/traefik-log-dashboard:dev-dashboard ghcr.io/hhftechnology/traefik-log-dashboard:dev-dashboard'
  [[ "$order" == "$want" ]] || fail "moves in the wrong order: $order"
  grep -q "create -t ghcr.io/hhftechnology/traefik-log-dashboard:dev-dashboard ghcr.io/hhftechnology/traefik-log-dashboard@$dashboard" "$work/log" ||
    fail 'the dashboard tag is not moved to its own registry digest'
  grep -q 'gh api repos/hhftechnology/traefik-log-dashboard/git/ref/heads/dev-dashboard --jq .object.sha' "$work/log" ||
    fail 'the branch head is not read'
fi

if FAKE_HEAD=2222222222222222222222222222222222222222 run 'refuses when dev-dashboard moved during the run' 1; then
  [[ $(creates) -eq 0 ]] || fail 'a tag moved although the branch had moved'
  grep -q 'moved to 2222' "$work/out" || fail 'the refusal does not say the branch moved'
fi

digests
echo "agent sha256:abc v4.0.0" >"$work/digests/agent.digest"
if FAKE_HEAD=$sha run 'refuses a malformed digest before anything moves' 1; then
  [[ $(creates) -eq 0 ]] || fail 'a tag moved with a malformed digest'
fi

digests
echo "dashboard $dashboard v4.0.0" >"$work/digests/agent.digest"
FAKE_HEAD=$sha run 'refuses a digest file for the wrong component' 1 || true

digests
echo "dashboard $dashboard 4.0.0" >"$work/digests/dashboard.digest"
if FAKE_HEAD=$sha run 'refuses a version that is not vX.Y.Z' 1; then
  [[ $(creates) -eq 0 ]] || fail 'a tag moved with a bad version'
fi

digests
printf 'dashboard %s v4.0.0\ndashboard %s v4.0.0\n' "$dashboard" "$dashboard" >"$work/digests/dashboard.digest"
FAKE_HEAD=$sha run 'refuses a digest file with more than one line' 1 || true

digests
rm "$work/digests/dashboard.digest"
if FAKE_HEAD=$sha run 'refuses when a digest file is missing' 1; then
  [[ $(creates) -eq 0 ]] || fail 'a tag moved with a digest file missing'
fi

digests
if FAKE_HEAD=$sha FAKE_RESOLVED=sha256:$(printf 'e%.0s' {1..64}) run 'fails when a moved tag resolves elsewhere' 1; then
  [[ $(creates) -eq 1 ]] || fail 'kept moving tags after a mismatch'
fi

if [[ $failures -ne 0 ]]; then
  echo "$failures publish-dev test(s) failed" >&2
  exit 1
fi
echo 'publish-dev tests passed'
