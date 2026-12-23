#!/usr/bin/env bash
# Checks that local-only files cannot leave a checkout through a commit, a push,
# a Docker build context or a package tarball.
#
# The test adds nested dummy files to a disposable worktree of HEAD and checks:
#   (a) git add -A plus git commit is rejected by the pre-commit hook;
#   (b) a commit made with plumbing (git commit-tree) is rejected by pre-push;
#   (c) scripts/guard-paths.sh --tree <that commit> rejects it;
#   (d) the Docker build contexts of agent/, dashboard/ and server/ hold none
#       of them;
#   (e) pnpm pack --dry-run in dashboard/ lists none of them.
# Checks (a) to (c) must also name each dummy, so that a rejection for some
# other reason does not count as a pass.
#
# Usage: bash scripts/tests/context-leak.test.sh [PATH...]
#   PATH  dummy files to use instead of the built-in list, relative to the
#         repository root
#
# Needs bash 4, git, a running Docker daemon with BuildKit (buildx), and pnpm.
# It leaves nothing behind in the checkout: the worktree and every new object
# live in a temporary folder, the worktree is removed on exit, and the build
# contexts are exported there without creating an image.
# Exit status: 0 every check passed, 1 a check failed, 2 a check could not run.
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"

if [ "$#" -gt 0 ]; then
	dummies=("$@")
else
	dummies=(
		'agent/internal/.localtool/x.md'
		'dashboard/src/TOOLNOTES.md'
		'cli/.state/s.json'
		'dashboard/src/skills/a/SKILL.md'
		'agent/internal/NOTES.md'
		'agent/internal/store/x.db-wal'
		'server/internal/.localtool/x.md'
		'server/internal/NOTES.md'
	)
fi
contexts=(agent dashboard server)

tmp="$(mktemp -d)"
wt="$tmp/worktree"
cleanup() {
	unset GIT_OBJECT_DIRECTORY GIT_ALTERNATE_OBJECT_DIRECTORIES GIT_INDEX_FILE
	git -C "$root" worktree remove --force "$wt" >/dev/null 2>&1 || true
	git -C "$root" worktree prune >/dev/null 2>&1 || true
	rm -rf "$tmp"
}
trap cleanup EXIT

passed=0
failed=0
blocked=0

record() { # record <ok|fail|blocked> <description> [output]
	case "$1" in
	ok)
		passed=$((passed + 1))
		printf 'ok      %s\n' "$2"
		;;
	fail)
		failed=$((failed + 1))
		printf 'FAIL    %s\n' "$2"
		;;
	blocked)
		blocked=$((blocked + 1))
		printf 'BLOCKED %s\n' "$2"
		;;
	esac
	if [ "$1" != ok ] && [ -n "${3:-}" ]; then
		printf '%s\n' "$3" | tail -n 20 | sed 's/^/        | /'
	fi
}

# expect_rejected <description> <output> <exit status>: the command must fail
# and its output must name every dummy.
expect_rejected() {
	local desc="$1" out="$2" rc="$3" d missing=()
	if [ "$rc" -eq 0 ]; then
		record fail "$desc (the command succeeded)" "$out"
		return
	fi
	for d in "${dummies[@]}"; do
		grep -Fq -- "$d" <<<"$out" || missing+=("$d")
	done
	if [ "${#missing[@]}" -gt 0 ]; then
		record fail "$desc (rejected, but not for: ${missing[*]})" "$out"
	else
		record ok "$desc"
	fi
}

# The disposable worktree shares the clone's config and info/ files, so the
# local pattern files of an installed overlay apply to it. New objects go to a
# temporary store that borrows the clone's objects, so the clone gains none.
# A failure while setting up means the checks could not run: exit 2.
setup_failed() {
	echo 'context-leak: setup failed, the checks could not run' >&2
	exit 2
}
trap setup_failed ERR
common="$(git -C "$root" rev-parse --path-format=absolute --git-common-dir)"
git -C "$root" worktree add -q --detach "$wt" HEAD
export GIT_OBJECT_DIRECTORY="$tmp/objects"
export GIT_ALTERNATE_OBJECT_DIRECTORIES="$common/objects"
mkdir -p "$GIT_OBJECT_DIRECTORY"

for d in "${dummies[@]}"; do
	mkdir -p "$(dirname "$wt/$d")"
	printf 'dummy\n' >"$wt/$d"
done

# A committer identity for the commit attempts when the clone has none.
ident=()
git -C "$wt" config user.name >/dev/null || ident+=(-c user.name=context-leak-test)
git -C "$wt" config user.email >/dev/null || ident+=(-c user.email=test@example.invalid)
hooks=(-c "core.hooksPath=$wt/.githooks")
trap - ERR

echo '# (a) git add -A and git commit'
set +e
out="$(cd "$wt" && git add -A && git add -f -- "${dummies[@]}" &&
	git "${hooks[@]}" ${ident[@]+"${ident[@]}"} commit -q -m 'test(repo): add dummy files' 2>&1)"
rc=$?
set -e
expect_rejected 'pre-commit rejects the staged dummies' "$out" "$rc"

echo '# (b) a commit made with plumbing, checked by pre-push'
trap setup_failed ERR
export GIT_INDEX_FILE="$tmp/index"
git -C "$wt" read-tree HEAD
for d in "${dummies[@]}"; do
	blob="$(git -C "$wt" hash-object -w -- "$wt/$d")"
	git -C "$wt" update-index --add --cacheinfo "100644,$blob,$d"
done
tree="$(git -C "$wt" write-tree)"
unset GIT_INDEX_FILE
commit="$(git -C "$wt" ${ident[@]+"${ident[@]}"} commit-tree "$tree" -p HEAD -m 'test(repo): add dummy files')"
remote="$(git -C "$wt" remote | head -n 1)"
url=''
[ -z "$remote" ] || url="$(git -C "$wt" config "remote.$remote.url")"
hexlen=40
[ "$(git -C "$wt" rev-parse --show-object-format)" != sha256 ] || hexlen=64
zero="$(printf "%0${hexlen}d" 0)"
trap - ERR
set +e
out="$(cd "$wt" && printf 'refs/heads/context-leak-test %s refs/heads/context-leak-test %s\n' "$commit" "$zero" |
	.githooks/pre-push "${remote:-origin}" "${url:-unused}" 2>&1)"
rc=$?
set -e
expect_rejected 'pre-push rejects the commit' "$out" "$rc"

echo '# (c) guard-paths.sh --tree'
set +e
out="$(cd "$wt" && scripts/guard-paths.sh --tree "$commit" 2>&1)"
rc=$?
set -e
expect_rejected 'guard-paths.sh --tree rejects the commit' "$out" "$rc"

echo '# (d) Docker build contexts'
if ! docker info >/dev/null 2>&1 || ! docker buildx version >/dev/null 2>&1; then
	for ctx in "${contexts[@]}"; do
		record blocked "the $ctx/ build context (no Docker daemon with BuildKit reachable)"
	done
else
	for ctx in "${contexts[@]}"; do
		dest="$tmp/context-$ctx"
		# FROM scratch with one COPY exports the context as BuildKit receives
		# it after .dockerignore; no base image is pulled and no image is kept.
		set +e
		out="$(printf 'FROM scratch\nCOPY . /\n' |
			docker build -q -f - --no-cache \
				--output "type=local,dest=$dest" "$wt/$ctx" 2>&1)"
		rc=$?
		set -e
		if [ "$rc" -ne 0 ]; then
			record fail "the $ctx/ build context could not be exported" "$out"
			continue
		fi
		# The context must still hold what the image build reads, so an
		# allowlist that is too tight fails here too.
		case "$ctx" in
		agent) needed=(go.mod go.sum cmd/agent internal pkg) ;;
		dashboard) needed=(package.json pnpm-lock.yaml pnpm-workspace.yaml runtime/package.json runtime/pnpm-lock.yaml index.html vite.config.ts src public server docker-entrypoint.sh) ;;
		server) needed=(go.mod go.sum cmd/dashboard internal) ;;
		*) needed=() ;;
		esac
		absent=()
		for n in ${needed[@]+"${needed[@]}"}; do
			[ -e "$dest/$n" ] || absent+=("$n")
		done
		if [ "${#absent[@]}" -gt 0 ]; then
			record fail "the $ctx/ build context lacks what the build reads: ${absent[*]}"
		fi
		leaked=()
		for d in "${dummies[@]}"; do
			case "$d" in "$ctx"/*) [ ! -e "$dest/${d#"$ctx"/}" ] || leaked+=("$d") ;; esac
		done
		count="$(find "$dest" -type f | wc -l)"
		if [ "${#leaked[@]}" -gt 0 ]; then
			record fail "the $ctx/ build context ($count files) holds: ${leaked[*]}"
		else
			record ok "the $ctx/ build context ($count files) holds no dummy"
		fi
	done
fi

echo '# (e) pnpm pack --dry-run in dashboard/'
if ! command -v pnpm >/dev/null 2>&1; then
	record blocked 'the dashboard package tarball (pnpm not found)'
else
	set +e
	out="$(cd "$wt/dashboard" && pnpm pack --dry-run --json 2>&1)"
	rc=$?
	set -e
	if [ "$rc" -ne 0 ]; then
		record fail 'pnpm pack --dry-run failed' "$out"
	else
		leaked=()
		for d in "${dummies[@]}"; do
			case "$d" in dashboard/*) ! grep -Fq -- "\"${d#dashboard/}\"" <<<"$out" || leaked+=("$d") ;; esac
		done
		count="$(grep -c '"path"' <<<"$out" || true)"
		if [ "${#leaked[@]}" -gt 0 ]; then
			record fail "the dashboard tarball ($count files) holds: ${leaked[*]}"
		else
			record ok "the dashboard tarball ($count files) holds no dummy"
		fi
	fi
fi

printf '\npassed %d, failed %d, blocked %d\n' "$passed" "$failed" "$blocked"
if [ "$failed" -gt 0 ]; then
	exit 1
elif [ "$blocked" -gt 0 ]; then
	exit 2
fi
