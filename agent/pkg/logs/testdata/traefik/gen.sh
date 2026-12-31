#!/usr/bin/env bash
# Regenerates the real Traefik fixture lines in <tag>/ from a disposable
# Traefik at the digest pinned in compose.fixtures.yml, then rewrites
# manifest.json and characterization.json with the fixture tests' -update flag.
# For maintainers only; never shipped in an image.
#
# Usage: bash gen.sh [scratch-dir]
#   scratch-dir  an empty or missing directory Docker can bind-mount
#                (default /mnt/g/fixtures/traefik/<tag>). Containers carry the
#                label tld-v4-test and are removed at the end.
#
# Needs bash 4, docker with the compose plugin, gh, gzip and go.
#
# Each request is numbered by its path (/seq/NNNNNN) and its X-Seq header, so
# every output line maps to exactly one request. The rename rotation run writes
# requests 1-120 to multi/access.log.1 and 121-200 to multi/access.log; the
# script stops if any number is missing or duplicated.
set -euo pipefail

tag=v3.8.2
here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
dir="$here/$tag"
agent="$(cd "$here/../../../.." && pwd)"

# Latest stable only: stop when upstream moved, so the owner decides the bump.
latest="$(gh api repos/traefik/traefik/releases/latest --jq 'select(.prerelease == false and .draft == false) | .tag_name')"
if [ "$latest" != "$tag" ]; then
	echo "gen.sh: the latest stable Traefik is '${latest:-unknown}', these fixtures are for $tag." >&2
	echo "gen.sh: moving to a new tag is an owner decision; nothing was changed." >&2
	exit 1
fi

scratch="$(realpath -m "${1:-/mnt/g/fixtures/traefik/$tag}")"
if [ -e "$scratch" ] && [ -n "$(ls -A "$scratch")" ]; then
	echo "gen.sh: $scratch is not empty; pass an empty or new directory." >&2
	exit 2
fi
mkdir -p "$scratch/out"
cp -R "$dir/config" "$scratch/config"

compose() { docker compose -f "$here/compose.fixtures.yml" "$@"; }
export FIXTURE_DYNAMIC="$scratch/config/dynamic.yml"
export FIXTURE_CONFIG="$scratch/config/json-keep.yml" FIXTURE_OUT="$scratch/out/unused"
trap 'compose --profile client down -v --remove-orphans >/dev/null 2>&1 || true' EXIT

# Every request names the documentation host example.test.
curl_opts='-s -o /dev/null -H "Host: example.test:8080"'
client() { compose run --rm client "$1"; }

start() { # start <config> <out-name>: fresh Traefik and backend for one run
	export FIXTURE_CONFIG="$scratch/config/$1.yml" FIXTURE_OUT="$scratch/out/$2"
	mkdir -p "$FIXTURE_OUT"
	chmod 0777 "$FIXTURE_OUT"
	compose up -d traefik whoami
	# Readiness probe on a path no router matches; stop() removes its lines.
	client "until curl $curl_opts -f http://traefik:8080/seq/ready-probe; do sleep 0.2; done" >/dev/null
}

stop() { # stop <out-name>: let Traefik write out, stop it, drop the readiness probes
	sleep 1
	compose down --remove-orphans
	local f
	for f in "$scratch/out/$1"/access.log*; do
		grep -v '/seq/ready-probe' "$f" >"$f.tmp" || true
		mv "$f.tmp" "$f"
	done
}

numbered() { # numbered <first> <last>: one request per number
	client "for i in \$(seq -f '%06g' $1 $2); do curl $curl_opts -H \"X-Seq: \$i\" -A \"fixture/\$i\" -e \"https://example.test/ref/\$i\" http://traefik:8080/seq/\$i; done"
}

edges() {
	client "curl $curl_opts -H 'X-Seq: xff' -H 'X-Forwarded-For: 203.0.113.9, 198.51.100.2' http://traefik:8080/seq/xff"
	client "curl $curl_opts -H 'X-Seq: quote' -A 'quote\"inside' -e 'https://example.test/?q=\"x\"' http://traefik:8080/seq/quote"
	client "curl $curl_opts -6 -H 'X-Seq: ipv6' http://traefik:8080/seq/ipv6"
	client "curl $curl_opts -H 'X-Seq: auth' -H 'Authorization: sample' http://traefik:8080/seq/auth"
	client "curl $curl_opts -H 'X-Seq: broken' http://traefik:8080/broken"
	# Client abort: the backend waits 2 s, the client gives up after 0.5 s.
	# The logged status (0 or 499) is recorded in the manifest, not assumed.
	client "curl $curl_opts --max-time 0.5 -H 'X-Seq: abort' 'http://traefik:8080/seq/abort?wait=2s'" || true
	sleep 3
}

for cfg in json-keep json-redact json-drop common genericclf; do
	start "$cfg" "$cfg"
	numbered 1 50
	edges
	stop "$cfg"
done

# Rename rotation: requests 1-120 land in access.log.1 (Traefik still holds
# the renamed file until USR1), the rest in the reopened access.log.
start json-keep multi
numbered 1 100
mv "$scratch/out/multi/access.log" "$scratch/out/multi/access.log.1"
numbered 101 120
compose kill -s USR1 traefik
sleep 1
numbered 121 200
stop multi

check_numbers() { # check_numbers <file> <first> <last>
	local got want
	got="$(grep -o '"request_X-Seq":"[0-9]*"' "$1" | sed 's/.*:"\([0-9]*\)"/\1/' | sort)"
	want="$(seq -f '%06g' "$2" "$3")"
	if [ "$got" != "$want" ]; then
		echo "gen.sh: $1 does not hold requests $2-$3 exactly once." >&2
		exit 1
	fi
}
check_numbers "$scratch/out/multi/access.log.1" 1 120
check_numbers "$scratch/out/multi/access.log" 121 200

install_file() { # install_file <from> <path under the tag directory>
	mkdir -p "$(dirname "$dir/$2")"
	cp "$1" "$dir/$2"
}
o="$scratch/out"
install_file "$o/json-keep/access.log" json/access.log
install_file "$o/json-redact/access.log" json/access-redact.log
install_file "$o/json-drop/access.log" json/access-drop.log
install_file "$o/common/access.log" common/access.log
install_file "$o/genericclf/access.log" genericclf/access.log
install_file "$o/json-keep/traefik.log" error/traefik.json.log
install_file "$o/common/traefik.log" error/traefik.common.log
install_file "$o/multi/access.log.1" multi/access.log.1
install_file "$o/multi/access.log" multi/access.log
mkdir -p "$dir/rotated"
gzip -n -c "$o/multi/access.log.1" >"$dir/rotated/access.log.1.gz"

abort_status="$(grep '/seq/abort' "$dir/json/access.log" | sed -n 's/.*"DownstreamStatus":\([0-9]*\).*/\1/p' | head -n 1)"
echo "gen.sh: client abort logged DownstreamStatus ${abort_status:-<none>}"

cd "$agent"
FIXTURE_GENERATED_AT="$(date -u +%Y-%m-%dT%H:%M:%SZ)" FIXTURE_ABORT_STATUS="${abort_status:-}" \
	go test -count=1 -run 'TestFixture' ./pkg/logs/ -args -update
go test -count=1 -run 'TestFixture' ./pkg/logs/
echo "gen.sh: fixtures for $tag regenerated; review the diff before committing."
