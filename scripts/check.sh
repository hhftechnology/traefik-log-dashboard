#!/usr/bin/env bash
# Runs the checks a change must pass before review and prints a summary.
#
# Usage: scripts/check.sh [scope...]
#
# Scopes (default: guard go web):
#   guard     path guard on the staged files and on every commit since the base
#   go        for each Go module: go mod verify, gofmt, go vet, golangci-lint,
#             go test with the race detector (again with -tags testauth
#             where a module has such files), govulncheck and go build
#   web       in dashboard/: frozen install, type checks, lint, unit, component
#             and end-to-end tests, and the build
#   contract  API contract lint (api/tools/lint.sh), the stream event
#             fixtures (api/tools/validate), the drift check, the
#             compatibility gate (api/tools/compat.sh, needs oasdiff), the
#             route map gate (api/tools/check-route-map.sh), the legacy route
#             inventory (api/tools/check-legacy-routes.sh) and the contract
#             artifact build (scripts/build-contract.sh, written to
#             $(git rev-parse --git-path check)/contract/)
#   docker    compose file check and both image builds
#   all       every scope above
#
# Every suite ends as PASS, FAIL or BLOCKED. A suite that a project lacks is a
# FAIL unless scripts/check-pending.txt names the change that will add it; then
# it is BLOCKED, which is never counted as passed. The summary is also written
# to $(git rev-parse --git-path check-summary.txt), and each suite's output to
# $(git rev-parse --git-path check)/logs/.
#
# Environment: CHECK_BASE, the revision the guard compares against (default
# origin/dev-dashboard). The go scope starts two disposable PostgreSQL
# servers with scripts/postgres-test.sh for the server's store tests,
# unless TLD_TEST_POSTGRES_DSN is already set.
#
# Exit status: 0 nothing failed, 1 a suite or tool check failed, 2 usage error.
set -euo pipefail

usage() {
	echo "usage: ${0##*/} [guard|go|web|contract|docker|all]..." >&2
	exit 2
}

# Minimum tool versions (security floors).
go_floor=1.27.5
lint_floor=2.16.0
vuln_floor=1.11.0
pnpm_major=12
node_floor=24

root="$(git rev-parse --show-toplevel)"
cd "$root"
base="${CHECK_BASE:-origin/dev-dashboard}"
state="$(git rev-parse --path-format=absolute --git-path check)"
summary_file="$(git rev-parse --path-format=absolute --git-path check-summary.txt)"
pending_file="$root/scripts/check-pending.txt"

scopes=()
add_scope() {
	local s
	for s in ${scopes[@]+"${scopes[@]}"}; do [ "$s" = "$1" ] && return 0; done
	scopes+=("$1")
}
[ $# -gt 0 ] || set -- guard go web
for arg in "$@"; do
	case "$arg" in
	guard | go | web | contract | docker) add_scope "$arg" ;;
	all) for s in guard go web contract docker; do add_scope "$s"; done ;;
	*) echo "${0##*/}: unknown scope '$arg'" >&2; usage ;;
	esac
done

rm -rf "$state/logs"
mkdir -p "$state/logs" "$state/bin"
names=()
statuses=()
times=()
notes=()
warnings=()
add_row() { # add_row <suite> <PASS|FAIL|BLOCKED> <seconds> [note]
	names+=("$1")
	statuses+=("$2")
	times+=("$3")
	notes+=("${4:-}")
}

run_suite() { # run_suite <suite> <dir> <command...>
	local suite="$1" dir="$2" log start rc
	shift 2
	log="$state/logs/${suite//[:\/]/_}.log"
	echo "== $suite"
	start=$SECONDS
	set +e
	(cd "$dir" && "$@") >"$log" 2>&1
	rc=$?
	set -e
	if [ "$rc" -eq 0 ]; then
		add_row "$suite" PASS $((SECONDS - start))
	else
		tail -n 20 "$log" | sed 's/^/   | /' >&2
		add_row "$suite" FAIL $((SECONDS - start)) "exit $rc, log: $log"
	fi
}

trim() { # trim <text>: prints it without surrounding blanks
	local t="$1"
	t="${t#"${t%%[![:space:]]*}"}"
	printf '%s' "${t%"${t##*[![:space:]]}"}"
}

pending_for() { # pending_for <suite>: prints "owner: ...; reason" when listed
	local suite owner reason
	[ -f "$pending_file" ] || return 1
	while IFS='|' read -r suite owner reason || [ -n "$suite" ]; do
		suite="$(trim "$suite")"
		[[ -z $suite || $suite == \#* ]] && continue
		if [ "$suite" = "$1" ]; then
			echo "owner: $(trim "$owner"); $(trim "$reason")"
			return 0
		fi
	done <"$pending_file"
	return 1
}

missing_suite() { # missing_suite <suite> <what is missing>
	local note
	if note="$(pending_for "$1")"; then
		add_row "$1" BLOCKED 0 "$note"
	else
		add_row "$1" FAIL 0 "missing: $2"
	fi
}

version_ge() { # version_ge <a> <b>: a is at or above b
	[ "$(printf '%s\n%s\n' "$1" "$2" | sort -V | head -n 1)" = "$2" ]
}

tools_ok() { # tools_ok <scope> <problem...>: records the tool check result
	local scope="$1"
	shift
	if [ $# -eq 0 ]; then
		return 0
	fi
	local note
	note="$(printf '%s; ' "$@")"
	add_row "tools:$scope" FAIL 0 "${note%; }"
	echo "== tools:$scope" >&2
	printf '   | %s\n' "$@" >&2
	return 1
}

# --- guard -------------------------------------------------------------------
scope_guard() {
	run_suite guard:staged "$root" scripts/guard-paths.sh --staged
	if git rev-parse --verify --quiet "$base^{commit}" >/dev/null; then
		run_suite guard:range "$root" scripts/guard-paths.sh --range "$base..HEAD"
	else
		add_row guard:range FAIL 0 "$base not found: run git fetch origin"
	fi
}

# --- go ----------------------------------------------------------------------
gofmt_clean() {
	local unformatted
	unformatted="$(gofmt -l .)"
	[ -z "$unformatted" ] || { printf 'not formatted:\n%s\n' "$unformatted"; return 1; }
}

scope_go() {
	local problems=() v module name
	if ! command -v go >/dev/null; then
		problems+=("go not found: install Go $go_floor or later")
	else
		v="$(go env GOVERSION)"
		v="${v#go}"
		version_ge "${v%%[-+ ]*}" "$go_floor" || problems+=("Go $v is below the floor $go_floor")
		command -v gofmt >/dev/null || problems+=("gofmt not found: it ships with Go $go_floor or later")
	fi
	if ! command -v golangci-lint >/dev/null; then
		problems+=("golangci-lint not found: install $lint_floor or later, built with Go $go_floor or later")
	else
		v="$(golangci-lint version 2>&1 | sed -nE 's/.*has version v?([0-9][0-9.]*).*/\1/p' | head -n 1)"
		version_ge "${v:-0}" "$lint_floor" || problems+=("golangci-lint ${v:-of unknown version} is below the floor $lint_floor")
	fi
	if ! command -v govulncheck >/dev/null; then
		problems+=("govulncheck not found: install $vuln_floor or later")
	else
		v="$(govulncheck -version 2>&1 | sed -nE 's/.*govulncheck@v?([0-9][0-9.]*).*/\1/p' | head -n 1)"
		version_ge "${v:-0}" "$vuln_floor" || problems+=("govulncheck ${v:-of unknown version} is below the floor $vuln_floor")
	fi
	tools_ok go ${problems[@]+"${problems[@]}"} || return 0

	# The server's store tests need two disposable PostgreSQL servers.
	# Unless TLD_TEST_POSTGRES_DSN already names them, start them for this
	# run; without Docker the tests fail and say what to set.
	local pg_started=
	if [ -z "${TLD_TEST_POSTGRES_DSN:-}" ] && command -v docker >/dev/null; then
		local envfile line
		envfile="$(mktemp)"
		if scripts/postgres-test.sh start "$envfile" >"$state/logs/postgres-start.log" 2>&1; then
			while IFS= read -r line; do
				export "${line%%=*}=${line#*=}"
			done <"$envfile"
			pg_started=1
		fi
		rm -f "$envfile"
	fi

	while IFS= read -r module; do
		name="$module"
		[ "$name" != . ] || name=root
		run_suite "go:$name:mod-verify" "$module" go mod verify
		run_suite "go:$name:gofmt" "$module" gofmt_clean
		run_suite "go:$name:vet" "$module" go vet ./...
		run_suite "go:$name:lint" "$module" golangci-lint run
		run_suite "go:$name:test" "$module" go test -race -count=1 -coverprofile="$state/coverage-${name//\//_}.out" ./...
		# Tests that need a test-only package, such as the server's stream
		# round trip with its disposable sign-in, carry the testauth tag.
		if grep -rqlx --include='*.go' '//go:build testauth' "$module"; then
			run_suite "go:$name:test-testauth" "$module" go test -race -count=1 -tags testauth ./...
		fi
		run_suite "go:$name:vulncheck" "$module" govulncheck ./...
		run_suite "go:$name:build" "$module" go build -trimpath -o "$state/bin/" ./...
	done < <(git ls-files -z -- 'go.mod' '*/go.mod' | xargs -0 -r -n 1 dirname | sort -u)
	if [ -n "$pg_started" ]; then
		scripts/postgres-test.sh stop
	fi
}

# --- web ---------------------------------------------------------------------
has_script() { # has_script <package.json> <script>
	node -e 'const p = require(process.argv[1]);
		process.exit(p.scripts && Object.prototype.hasOwnProperty.call(p.scripts, process.argv[2]) ? 0 : 1)' "$1" "$2"
}

scope_web() {
	local problems=() v dir="$root/dashboard" script
	if ! command -v node >/dev/null; then
		problems+=("Node.js not found: install Node $node_floor (current LTS)")
	else
		v="$(node --version)"
		v="${v#v}"
		[ "${v%%.*}" -ge "$node_floor" ] 2>/dev/null || problems+=("Node.js $v is below the floor: use Node $node_floor (current LTS)")
	fi
	if ! command -v pnpm >/dev/null; then
		problems+=("pnpm not found: install pnpm $pnpm_major")
	else
		v="$(pnpm --version)"
		[[ $v =~ ^$pnpm_major\.[0-9]+\.[0-9]+$ ]] || problems+=("pnpm $v is not a pnpm $pnpm_major release")
	fi
	tools_ok web ${problems[@]+"${problems[@]}"} || return 0
	if [ ! -f "$dir/package.json" ]; then
		add_row web FAIL 0 "missing: dashboard/package.json"
		return 0
	fi

	local tracked_before tracked_changed
	tracked_before="$(modified_tracked)"
	run_suite web:install "$dir" pnpm install --frozen-lockfile
	for script in type-check type-check:server lint test:unit test:components build test:e2e; do
		if has_script "$dir/package.json" "$script"; then
			run_suite "web:$script" "$dir" pnpm run "$script"
		else
			missing_suite "web:$script" "no \"$script\" script in dashboard/package.json"
		fi
	done
	if has_script "$dir/package.json" test:e2e; then
		run_suite web:playwright-version "$dir" playwright_at_floor
	fi
	# A tracked build output that differs from a fresh build is out of date.
	tracked_changed="$(comm -13 <(printf '%s\n' "$tracked_before") <(modified_tracked) | cut -d ' ' -f 2- | paste -sd ' ' -)"
	if [ -n "$tracked_changed" ]; then
		warnings+=("the web checks changed tracked files, so the committed build output is out of date: $tracked_changed")
	fi
}

modified_tracked() { # prints "<content hash> <path>" for each modified tracked file
	local path
	git -C "$root" ls-files --modified | sort -u | while IFS= read -r path; do
		printf '%s %s\n' "$(git -C "$root" hash-object -- "$path" 2>/dev/null || echo deleted)" "$path"
	done | sort
}

playwright_at_floor() {
	local v
	v="$(pnpm exec playwright --version | sed -nE 's/.* ([0-9][0-9.]*).*/\1/p')"
	echo "playwright ${v:-of unknown version}, floor 1.64.1"
	version_ge "${v:-0}" 1.64.1
}

# --- contract ----------------------------------------------------------------
scope_contract() {
	if [ -x "$root/api/tools/lint.sh" ]; then
		run_suite contract:lint "$root" api/tools/lint.sh
	else
		missing_suite contract:lint "api/tools/lint.sh"
	fi
	if [ -f "$root/api/tools/validate/go.mod" ]; then
		if command -v go >/dev/null; then
			run_suite contract:events "$root/api/tools/validate" go test -count=1 ./...
		else
			add_row contract:events FAIL 0 "go not found: install Go $go_floor or later"
		fi
	else
		missing_suite contract:events "api/tools/validate"
	fi
	if [ -x "$root/scripts/check-contract.sh" ]; then
		run_suite contract:check "$root" scripts/check-contract.sh
	else
		missing_suite contract:check "scripts/check-contract.sh"
	fi
	if [ -x "$root/api/tools/compat.sh" ]; then
		run_suite contract:compat "$root" env COMPAT_BASE="$base" api/tools/compat.sh
	else
		missing_suite contract:compat "api/tools/compat.sh"
	fi
	if [ -x "$root/api/tools/check-route-map.sh" ]; then
		run_suite contract:routes "$root" api/tools/check-route-map.sh
	else
		missing_suite contract:routes "api/tools/check-route-map.sh"
	fi
	if [ -x "$root/api/tools/check-legacy-routes.sh" ]; then
		run_suite contract:legacy-routes "$root" api/tools/check-legacy-routes.sh
	else
		missing_suite contract:legacy-routes "api/tools/check-legacy-routes.sh"
	fi
	if [ -x "$root/scripts/build-contract.sh" ]; then
		rm -rf "$state/contract"
		run_suite contract:artifact "$root" scripts/build-contract.sh "$state/contract"
	else
		missing_suite contract:artifact "scripts/build-contract.sh"
	fi
}

# --- docker ------------------------------------------------------------------
scope_docker() {
	local problems=()
	if ! command -v docker >/dev/null; then
		problems+=("docker not found: install Docker 25 or later with Compose and BuildKit")
	else
		docker compose version >/dev/null 2>&1 || problems+=("docker compose not available")
		docker buildx version >/dev/null 2>&1 || problems+=("docker buildx (BuildKit) not available")
	fi
	tools_ok docker ${problems[@]+"${problems[@]}"} || return 0
	# The Compose file needs a release tag and a token; placeholders are
	# enough to render it. compose-test.sh checks what the file says.
	run_suite docker:compose-config "$root" env TLD_IMAGE_TAG=check TLD_AGENT_TOKEN=check \
		docker compose -f docker-compose.yml config --quiet
	if [ -f "$root/tests/deploy/compose-test.sh" ]; then
		run_suite docker:compose-static "$root" bash tests/deploy/compose-test.sh static
	fi
	# The images need a running engine; without one, say so once.
	if ! docker info >/dev/null 2>&1; then
		add_row docker:engine FAIL 0 "no running Docker engine; the image builds did not run"
		echo "== docker:engine: no running Docker engine; the image builds did not run" >&2
		return 0
	fi
	run_suite docker:agent-image "$root" docker build --quiet --tag tld-check/agent:local agent
	run_suite docker:dashboard-image "$root" docker build --quiet --tag tld-check/dashboard:local dashboard
}

for scope in ${scopes[@]+"${scopes[@]}"}; do
	"scope_$scope"
done

# --- summary -----------------------------------------------------------------
failed=0
{
	echo "Checks on $(git rev-parse --abbrev-ref HEAD) at $(git rev-parse --short HEAD), $(date -u +%Y-%m-%dT%H:%M:%SZ)"
	printf '%-32s %-8s %6s  %s\n' SUITE STATUS TIME NOTE
	for ((i = 0; i < ${#names[@]}; i++)); do
		printf '%-32s %-8s %5ss  %s\n' "${names[$i]}" "${statuses[$i]}" "${times[$i]}" "${notes[$i]}"
		[ "${statuses[$i]}" != FAIL ] || failed=$((failed + 1))
	done
	printf 'passed %d, failed %d, blocked %d\n' \
		"$(printf '%s\n' ${statuses[@]+"${statuses[@]}"} | grep -c '^PASS$' || true)" "$failed" \
		"$(printf '%s\n' ${statuses[@]+"${statuses[@]}"} | grep -c '^BLOCKED$' || true)"
	for warning in ${warnings[@]+"${warnings[@]}"}; do
		echo "warning: $warning"
	done
} | tee "$summary_file"
grep -q '^passed [0-9]*, failed 0,' "$summary_file"
