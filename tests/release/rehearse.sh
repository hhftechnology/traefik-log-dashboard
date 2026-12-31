#!/usr/bin/env bash
# Release rehearsal: runs scripts/release.mjs against two disposable local
# registries, a local Git origin and a fake gh, and checks every failure and
# resume path (cases/R01-R14, X01-X10). Nothing here can reach Docker Hub,
# GHCR or GitHub: the release process gets a dead proxy, a docker that only
# accepts the local registries (bin/docker) and a gh that only serves a local
# state file (fake-gh.mjs).
#
# Usage:
#   tests/release/rehearse.sh up          start the registries (compose.yml)
#   tests/release/rehearse.sh seed        copy the v3.1.1 pair by digest from Docker Hub
#                                         into the local seed (the only read from Docker Hub)
#   tests/release/rehearse.sh all         run every case
#   tests/release/rehearse.sh R13 X03 ... run some cases
#   tests/release/rehearse.sh list        list the cases
#   tests/release/rehearse.sh down        stop the registries and remove their volumes
#
# Needs Docker with Compose and Buildx, Node 22 or later, Git, flock and
# git-cliff 2.14.2 (on PATH, or GIT_CLIFF=/path/to/git-cliff). Output goes to
# REHEARSE_OUT (default /tmp/tld-v4-rehearsal); REHEARSE_KEEP_WORK=1 keeps the
# work folders. REHEARSE_NO_JOURNAL=1 with R13 is the reproduce-first check:
# the journal is dropped, so the restore must fail.
set -euo pipefail
if ((BASH_VERSINFO[0] < 4 || (BASH_VERSINFO[0] == 4 && BASH_VERSINFO[1] < 3))); then
	echo "${0##*/}: needs bash 4.3 or later (this is $BASH_VERSION)." >&2
	exit 2
fi
here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
compose=(docker compose -f "$here/compose.yml")
registries=(127.0.0.1:5101 127.0.0.1:5102)

need() {
	command -v "$1" >/dev/null 2>&1 || {
		echo "${0##*/}: $1 is not installed." >&2
		exit 2
	}
}

registries_up() {
	local r
	for r in "${registries[@]}"; do
		curl -fsS --noproxy '127.0.0.1' -o /dev/null "http://$r/v2/" || return 1
	done
}

case "${1:-}" in
up)
	need docker
	"${compose[@]}" up -d --wait
	exit 0
	;;
down)
	need docker
	"${compose[@]}" down -v
	exit 0
	;;
'' | -h | --help)
	sed -n '2,24p' "$0" | sed 's/^# \{0,1\}//'
	exit 2
	;;
esac

for tool in node git docker flock curl; do need "$tool"; done
docker buildx version >/dev/null
docker compose version >/dev/null
cliff="${GIT_CLIFF:-$(command -v git-cliff || true)}"
if [ "${1:-}" != seed ] && [ "${1:-}" != list ]; then
	if [ -z "$cliff" ] || [ "$("$cliff" --version)" != 'git-cliff 2.14.2' ]; then
		echo "${0##*/}: git-cliff 2.14.2 is needed (on PATH or GIT_CLIFF), as in release.yml." >&2
		exit 2
	fi
	if ! registries_up; then
		echo "${0##*/}: the registries are not running; start them with: $0 up" >&2
		exit 2
	fi
fi

REHEARSE_REAL_DOCKER="$(command -v docker)" \
	REHEARSE_GIT_CLIFF_DIR="${cliff:+$(dirname "$cliff")}" \
	REHEARSE_REGISTRIES="localhost:5101,localhost:5102" \
	exec node "$here/rehearse.mjs" "$@"
