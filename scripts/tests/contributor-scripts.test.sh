#!/usr/bin/env bash
# Exercises scripts/new-change.sh, scripts/check.sh and scripts/handoff.sh in a
# throwaway clone with stand-in tools on PATH, so it never touches the checkout
# it runs from and needs no network.
#
# Usage: bash scripts/tests/contributor-scripts.test.sh
#
# The checks are single-quoted strings that check() evaluates later, so their
# variables expand when they run.
# shellcheck disable=SC2016,SC2034
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"

# Keep the caller's own git settings and repository out of the test
# repositories, also when this runs from inside a hook.
while IFS= read -r var; do
	unset "$var"
done < <(git rev-parse --local-env-vars)
export GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_NOSYSTEM=1
export GIT_AUTHOR_NAME=tester GIT_AUTHOR_EMAIL=tester@example.invalid
export GIT_COMMITTER_NAME=tester GIT_COMMITTER_EMAIL=tester@example.invalid
unset CHANGE_EVIDENCE_DIR CHANGE_POST_CREATE CHANGE_GIT_NAME CHANGE_GIT_EMAIL || true

tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT
passed=0
failed=0

record() { # record <ok|fail> <description> [output]
	if [ "$1" = ok ]; then
		passed=$((passed + 1))
		printf 'ok   %s\n' "$2"
	else
		failed=$((failed + 1))
		printf 'FAIL %s\n' "$2"
		[ -z "${3:-}" ] || printf '%s\n' "$3" | tail -n 15 | sed 's/^/       | /'
	fi
}

out=''
rc=0
run() { # run <command...>: sets $out and $rc
	set +e
	out="$("$@" 2>&1)"
	rc=$?
	set -e
}

check() { # check <description> <test command...>
	local desc="$1"
	shift
	if "$@"; then record ok "$desc"; else record fail "$desc" "$out"; fi
}

has() { grep -Eq -- "$1" <<<"$out"; }

# Stand-in tools. STUB_FAIL lists the steps that should fail; the version
# variables set what each tool reports.
bin="$tmp/bin"
mkdir -p "$bin"
stub() { # stub <name> <body>
	printf '#!/usr/bin/env bash\nset -euo pipefail\nfails() { [[ " ${STUB_FAIL:-} " == *" $1 "* ]]; }\n%s\n' "$2" >"$bin/$1"
	chmod +x "$bin/$1"
}
stub go '
case "$1" in
env) echo "go${STUB_GO_VERSION:-1.27.5}" ;;
mod) ! fails go-mod ;;
vet) ! fails go-vet ;;
test) ! fails go-test ;;
build) ! fails go-build ;;
*) exit 0 ;;
esac'
stub gofmt 'if fails gofmt; then echo unformatted.go; fi'
stub golangci-lint '
if [ "$1" = version ]; then echo "golangci-lint has version ${STUB_LINT_VERSION:-2.16.0} built with go1.27.5"; exit 0; fi
! fails golangci-lint'
stub govulncheck '
if [ "$1" = -version ]; then printf "Go: go1.27.5\nScanner: govulncheck@v1.11.0\n"; exit 0; fi
! fails govulncheck'
stub pnpm '
case "$1" in
--version) echo "${STUB_PNPM_VERSION:-12.29.0}" ;;
install) ! fails install ;;
run) if [ "$2" = build ] && fails dirty; then echo built >>package.json; fi; ! fails "$2" ;;
exec) [ "${2:-} ${3:-}" = "playwright --version" ] && echo "Version ${STUB_PLAYWRIGHT_VERSION:-1.66.0}" ;;
esac'
stub docker '
case "$1" in
compose) [ "${2:-}" = version ] || ! fails compose ;;
buildx) exit 0 ;;
info) ! fails engine ;;
build) ! fails image ;;
esac'
real_node="$(command -v node || true)"
stub node "
if [ \"\$1\" = --version ]; then echo \"v\${STUB_NODE_VERSION:-24.0.0}\"; exit 0; fi
exec ${real_node:-false} \"\$@\""
export PATH="$bin:$PATH"

# An origin whose dev-dashboard branch holds the scripts under test, a
# dashboard with a few scripts, one Go module and the contract's tools.
seed="$tmp/seed"
git init -q -b dev-dashboard "$seed"
mkdir -p "$seed/scripts" "$seed/dashboard" "$seed/agent"
cp -R "$root/.githooks" "$seed/"
for f in guard-paths.sh new-change.sh check.sh handoff.sh check-pending.txt; do
	[ ! -e "$root/scripts/$f" ] || cp "$root/scripts/$f" "$seed/scripts/"
done
cat >"$seed/dashboard/package.json" <<'EOF'
{
  "name": "demo",
  "private": true,
  "scripts": {
    "type-check": "true",
    "type-check:server": "true",
    "lint": "true",
    "test:unit": "true",
    "test:components": "true",
    "test:e2e": "true",
    "build": "true"
  }
}
EOF
printf 'module example.invalid/agent\n\ngo 1.27.5\n' >"$seed/agent/go.mod"
mkdir -p "$seed/api/tools"
printf '#!/usr/bin/env bash\nexit "${STUB_LINT_RC:-0}"\n' >"$seed/api/tools/lint.sh"
chmod +x "$seed/api/tools/lint.sh"
mkdir -p "$seed/api/tools/validate"
printf 'module example.invalid/validate\n\ngo 1.27.5\n' >"$seed/api/tools/validate/go.mod"
printf '#!/usr/bin/env bash\nexit "${STUB_CONTRACT_RC:-0}"\n' >"$seed/scripts/check-contract.sh"
chmod +x "$seed/scripts/check-contract.sh"
git -C "$seed" add -A
git -C "$seed" commit -qm 'chore(repo): seed'
git clone -q --bare "$seed" "$tmp/origin.git"
clone="$tmp/clone"
git clone -q -b dev-dashboard "$tmp/origin.git" "$clone"
cd "$clone"

# --- new-change.sh -----------------------------------------------------------
run scripts/new-change.sh demo-change
wt="$tmp/clone-demo-change"
check 'new-change.sh demo-change creates ../clone-demo-change' \
	eval '[ "$rc" -eq 0 ] && [ -d "$wt" ]'
check 'the worktree is on change/demo-change at origin/dev-dashboard' \
	eval '[ "$(git -C "$wt" symbolic-ref --short HEAD 2>/dev/null)" = change/demo-change ] &&
		[ "$(git -C "$wt" rev-parse HEAD)" = "$(git rev-parse origin/dev-dashboard)" ]'
check 'the worktree uses the hooks in .githooks' \
	eval '[ "$(git -C "$wt" config core.hooksPath 2>/dev/null)" = .githooks ]'
check 'user.name is left alone without CHANGE_GIT_NAME' \
	eval '[ -z "$(git -C "$wt" config --get user.name || true)" ]'

run scripts/new-change.sh 'Bad Name'
check 'a name with a space is refused' eval '[ "$rc" -ne 0 ] && [ ! -e "$tmp/clone-Bad Name" ]'
run scripts/new-change.sh ../escape
check 'a name with a slash is refused' eval '[ "$rc" -ne 0 ] && [ ! -e "$tmp/escape" ]'
run scripts/new-change.sh demo-change
check 'an existing change is refused' eval '[ "$rc" -ne 0 ]'

printf '#!/usr/bin/env bash\necho "$1" >"%s/post-create"\n' "$tmp" >"$tmp/post.sh"
chmod +x "$tmp/post.sh"
run env CHANGE_POST_CREATE="$tmp/post.sh" CHANGE_GIT_NAME=contributor \
	scripts/new-change.sh T05.6-demo --branch-prefix v4/
wt2="$tmp/clone-T05.6-demo"
check '--branch-prefix v4/ makes branch v4/T05.6-demo' \
	eval '[ "$rc" -eq 0 ] && [ "$(git -C "$wt2" symbolic-ref --short HEAD 2>/dev/null)" = v4/T05.6-demo ]'
check 'CHANGE_POST_CREATE runs with the worktree path' \
	eval '[ "$(cat "$tmp/post-create" 2>/dev/null)" = "$wt2" ]'
check 'CHANGE_GIT_NAME sets user.name in the new worktree' \
	eval '[ "$(git -C "$wt2" config --get user.name 2>/dev/null)" = contributor ]'
check 'CHANGE_GIT_NAME leaves the clone and other worktrees alone' \
	eval '[ -z "$(git config --get user.name || true)" ] && [ -z "$(git -C "$wt" config --get user.name || true)" ]'

# --- check.sh ----------------------------------------------------------------
summary="$(git rev-parse --git-path check-summary.txt)"
run scripts/check.sh guard
check 'check.sh guard passes on a clean tree' eval '[ "$rc" -eq 0 ] && has "guard.*PASS"'
echo 'TOKEN=x' >.env
git add -f .env
run scripts/check.sh guard
check 'check.sh guard fails after staging a .env file' eval '[ "$rc" -ne 0 ] && has "guard.*FAIL"'
git rm -q --cached .env
rm .env

run scripts/check.sh web
check 'check.sh web passes when every present suite passes' eval '[ "$rc" -eq 0 ] && has "web:lint +PASS"'
check 'check.sh web runs the component tests' eval 'has "web:test:components +PASS"'
check 'check.sh web runs the end-to-end tests' eval 'has "web:test:e2e +PASS"'
check 'check.sh web checks the Playwright version floor' eval 'has "web:playwright-version +PASS"'
check 'the summary is written to the git directory' \
	eval '[ -f "$summary" ] && grep -Eq "web:test:unit +PASS" "$summary"'

run env STUB_PLAYWRIGHT_VERSION=1.55.0 scripts/check.sh web
check 'Playwright below 1.64.1 fails the version floor' eval '[ "$rc" -eq 1 ] && has "web:playwright-version +FAIL"'

grep -v '"test:e2e"' dashboard/package.json >dashboard/package.json.new && mv dashboard/package.json.new dashboard/package.json
cp scripts/check-pending.txt "$tmp/check-pending.saved"
echo 'web:test:e2e | T99.9 demo change | not written yet' >>scripts/check-pending.txt
run scripts/check.sh web
check 'a missing suite listed in check-pending.txt shows BLOCKED with its owner, not PASS' \
	eval '[ "$rc" -eq 0 ] && has "web:test:e2e +BLOCKED.*T99\.9"'
cp "$tmp/check-pending.saved" scripts/check-pending.txt
git checkout -q -- dashboard/package.json

run env STUB_FAIL=lint scripts/check.sh web
check 'a failing suite makes check.sh exit non-zero and lists it' eval '[ "$rc" -eq 1 ] && has "web:lint +FAIL"'

grep -v '"test:unit"' dashboard/package.json >dashboard/package.json.new && mv dashboard/package.json.new dashboard/package.json
run scripts/check.sh web
check 'a missing required script is a failure' eval '[ "$rc" -eq 1 ] && has "web:test:unit +FAIL.*missing"'
git checkout -q -- dashboard/package.json

run env STUB_FAIL=dirty scripts/check.sh web
check 'a build that changes tracked files is reported' \
	eval 'has "warning: .*tracked files.*dashboard/package.json" && grep -q "^warning:" "$summary"'
git checkout -q -- dashboard/package.json
run env STUB_PNPM_VERSION=10.28.0 scripts/check.sh web
check 'pnpm below major 12 fails with the floor' eval '[ "$rc" -eq 1 ] && has "pnpm.*12"'
run env STUB_NODE_VERSION=22.1.0 scripts/check.sh web
check 'Node below 24 fails with the floor' eval '[ "$rc" -eq 1 ] && has "[Nn]ode.*24"'

run scripts/check.sh go
check 'check.sh go runs the seven gates for each module' \
	eval '[ "$rc" -eq 0 ] && [ "$(grep -Ec "^go:agent:[a-z-]+ +PASS" <<<"$out")" -eq 7 ]'
run env STUB_FAIL=gofmt scripts/check.sh go
check 'unformatted Go files fail the gofmt gate' eval '[ "$rc" -eq 1 ] && has "go:agent:gofmt +FAIL"'
run env STUB_GO_VERSION=1.26.0 scripts/check.sh go
check 'Go below 1.27.5 fails with the floor' eval '[ "$rc" -eq 1 ] && has "1\.27\.5"'
run env STUB_LINT_VERSION=2.14.0 scripts/check.sh go
check 'golangci-lint below 2.16.0 fails with the floor' eval '[ "$rc" -eq 1 ] && has "2\.16\.0"'

run scripts/check.sh contract
check 'contract runs the generated-code drift check' eval '[ "$rc" -eq 0 ] && has "contract:check +PASS"'
check 'contract runs the contract lint' eval 'has "contract:lint +PASS"'
check 'contract runs the stream fixture tests' eval 'has "contract:events +PASS"'
run env STUB_FAIL=go-test scripts/check.sh contract
check 'a failing fixture test fails the contract scope' eval '[ "$rc" -eq 1 ] && has "contract:events +FAIL"'
run env STUB_CONTRACT_RC=1 scripts/check.sh contract
check 'generated code that drifted fails the contract scope' eval '[ "$rc" -eq 1 ] && has "contract:check +FAIL"'
run env STUB_LINT_RC=1 scripts/check.sh contract
check 'a failing contract lint fails the contract scope' eval '[ "$rc" -eq 1 ] && has "contract:lint +FAIL"'
run scripts/check.sh docker
check 'docker checks the compose file and builds both images' \
	eval '[ "$rc" -eq 0 ] && has "docker:compose-config +PASS" && has "docker:agent-image +PASS" && has "docker:dashboard-image +PASS"'
run env STUB_FAIL=engine scripts/check.sh docker
check 'without a running engine docker fails once and builds nothing' \
	eval '[ "$rc" -eq 1 ] && has "docker:engine +FAIL.*no running Docker engine" && ! has "docker:agent-image"'
run scripts/check.sh nonsense
check 'an unknown scope is a usage error' eval '[ "$rc" -eq 2 ]'

# --- handoff.sh --------------------------------------------------------------
# A change worktree to hand off, made by hand if new-change.sh did not make it.
[ -d "$wt2" ] || git worktree add -q -b v4/T05.6-demo "$wt2" origin/dev-dashboard
git -C "$wt2" config user.name contributor
echo change >"$wt2/notes.txt"
git -C "$wt2" add notes.txt
git -C "$wt2" -c core.hooksPath=/dev/null commit -qm 'docs(repo): add notes'
(cd "$wt2" && scripts/check.sh guard >/dev/null 2>&1) || true
evidence="$tmp/evidence"

run bash -c "cd '$wt2' && scripts/handoff.sh"
check 'handoff.sh refuses to run without CHANGE_EVIDENCE_DIR' eval '[ "$rc" -ne 0 ] && has CHANGE_EVIDENCE_DIR'
run bash -c "cd '$wt2' && CHANGE_EVIDENCE_DIR='$wt2/evidence' scripts/handoff.sh"
check 'handoff.sh refuses a directory inside the repository' eval '[ "$rc" -ne 0 ] && has "is inside" && [ ! -e "$wt2/evidence" ]'
run bash -c "cd '$wt2' && CHANGE_EVIDENCE_DIR='$clone/evidence' scripts/handoff.sh"
check 'handoff.sh refuses a directory inside another worktree' eval '[ "$rc" -ne 0 ] && has "is inside" && [ ! -e "$clone/evidence" ]'
run bash -c "cd '$wt2' && CHANGE_EVIDENCE_DIR='$evidence' scripts/handoff.sh"
file="$evidence/v4-T05.6-demo.md"
check 'handoff.sh writes <dir>/<branch>.md outside the repository' eval '[ "$rc" -eq 0 ] && [ -f "$file" ]'
check 'the skeleton names the branch, both revisions and the changed paths' \
	eval '[ -f "$file" ] && grep -q "v4/T05.6-demo" "$file" && grep -q "$(git -C "$wt2" rev-parse HEAD)" "$file" &&
		grep -q "$(git rev-parse origin/dev-dashboard)" "$file" && grep -q "notes.txt" "$file"'
check 'the skeleton carries the last check summary and empty review sections' \
	eval '[ -f "$file" ] && grep -Eq "guard:staged +PASS" "$file" && grep -q "^## Reproduce-first output" "$file" && grep -q "^## Reviews" "$file"'
[ ! -f "$file" ] || echo keep >>"$file"
run bash -c "cd '$wt2' && CHANGE_EVIDENCE_DIR='$evidence' scripts/handoff.sh"
check 'handoff.sh never overwrites an existing file' eval '[ "$rc" -ne 0 ] && [ "$(tail -n 1 "$file" 2>/dev/null)" = keep ]'
run bash -c "cd '$wt2' && CHANGE_EVIDENCE_DIR='$tmp/new notes/' scripts/handoff.sh"
check 'a new folder given with a trailing slash gets the file inside it' \
	eval '[ "$rc" -eq 0 ] && [ -f "$tmp/new notes/v4-T05.6-demo.md" ]'

printf '\n%d passed, %d failed\n' "$passed" "$failed"
[ "$failed" -eq 0 ]
