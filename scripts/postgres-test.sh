#!/usr/bin/env bash
# Starts the two disposable PostgreSQL servers the server module's tests
# need, with a password generated at run time, and stops them again.
#
# Usage:
#   scripts/postgres-test.sh run [command...]   start both, run the command
#                                              (default: go test -race
#                                              -count=1 ./... in server/) with
#                                              the test variables set, stop both
#   scripts/postgres-test.sh start ENVFILE      start both and append the test
#                                              variables to ENVFILE as NAME=value
#                                              lines (CI passes $GITHUB_ENV)
#   scripts/postgres-test.sh stop               stop and remove both
#
# PGPASS, when set, is used as the password; otherwise one is generated.
# Ports: TLD_PG_PORT (default 55432) and TLD_PG_RESTART_PORT (default
# 55433). The containers carry the label tld-v4-test and are removed on
# stop. They are for tests only: never point the variables at a database
# that holds anything else.
set -euo pipefail

# The current stable PostgreSQL major, pinned by digest (multi-arch index).
image='postgres:19.0-trixie@sha256:a3b48114862b375a73475637947e96ac529f8833eb805f85e9b3c7257e5f03e8'
main=tld-v4-pg-test
restart=tld-v4-pg-test-restart
port="${TLD_PG_PORT:-55432}"
restart_port="${TLD_PG_RESTART_PORT:-55433}"

usage() {
	echo "usage: ${0##*/} run [command...] | start ENVFILE | stop" >&2
	exit 2
}

stop() {
	docker rm -f "$main" "$restart" >/dev/null 2>&1 || true
}

wait_ready() { # wait_ready <container>
	local tries=60
	while [ "$tries" -gt 0 ]; do
		tries=$((tries - 1))
		if docker exec "$1" pg_isready -q -U postgres -h 127.0.0.1 2>/dev/null; then
			return 0
		fi
		sleep 1
	done
	echo "${0##*/}: $1 did not become ready" >&2
	docker logs "$1" >&2 || true
	return 1
}

start() { # start <envfile>
	local envfile="$1" pass
	command -v docker >/dev/null || { echo "${0##*/}: docker not found" >&2; exit 1; }
	pass="${PGPASS:-$(head -c 24 /dev/urandom | od -An -tx1 | tr -d ' \n')}"
	stop
	docker run -d --label tld-v4-test --name "$main" -p "127.0.0.1:$port:5432" \
		-e POSTGRES_PASSWORD="$pass" "$image" >/dev/null
	docker run -d --label tld-v4-test --name "$restart" -p "127.0.0.1:$restart_port:5432" \
		-e POSTGRES_PASSWORD="$pass" "$image" >/dev/null
	wait_ready "$main"
	wait_ready "$restart"
	{
		echo "TLD_TEST_POSTGRES_DSN=postgres://postgres:$pass@127.0.0.1:$port/postgres?sslmode=disable"
		echo "TLD_TEST_POSTGRES_RESTART_DSN=postgres://postgres:$pass@127.0.0.1:$restart_port/postgres?sslmode=disable"
		echo "TLD_TEST_POSTGRES_RESTART=docker restart $restart"
	} >>"$envfile"
	echo "${0##*/}: started $main and $restart from $image" >&2
}

[ $# -ge 1 ] || usage
case "$1" in
start)
	[ $# -eq 2 ] || usage
	start "$2"
	;;
stop)
	[ $# -eq 1 ] || usage
	stop
	;;
run)
	shift
	root="$(git rev-parse --show-toplevel)"
	envfile="$(mktemp)"
	trap 'stop; rm -f "$envfile"' EXIT
	start "$envfile"
	# NAME=value lines, as GitHub reads them; values hold spaces.
	while IFS= read -r line; do
		export "${line%%=*}=${line#*=}"
	done <"$envfile"
	if [ $# -eq 0 ]; then
		cd "$root/server"
		set -- go test -race -count=1 ./...
	fi
	"$@"
	;;
*) usage ;;
esac
