#!/usr/bin/env bash
# Exercises scripts/guard-paths.sh and the hooks in .githooks inside throwaway
# repositories, so it never touches the checkout it runs from.
#
# Usage: bash scripts/tests/guard-hooks.test.sh
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
hooks="$root/.githooks"
guard="$root/scripts/guard-paths.sh"

# Keep the caller's own git settings and repository out of the test
# repositories, also when this runs from inside a hook.
while IFS= read -r var; do
	unset "$var"
done < <(git rev-parse --local-env-vars)
export GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_NOSYSTEM=1
export GIT_AUTHOR_DATE='2026-01-01T00:00:00Z' GIT_COMMITTER_DATE='2026-01-01T00:00:00Z'
unset GIT_AUTHOR_NAME GIT_AUTHOR_EMAIL GIT_COMMITTER_NAME GIT_COMMITTER_EMAIL || true

tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT

passed=0
failed=0

# The attribution phrases are assembled at run time so that this file does
# not itself contain them.
trailer="Co-$(printf 'authored')-by"
generated="Gene$(printf 'rated')"

record() { # record <ok|fail> <description> [output]
	if [ "$1" = ok ]; then
		passed=$((passed + 1))
		printf 'ok   %s\n' "$2"
	else
		failed=$((failed + 1))
		printf 'FAIL %s\n' "$2"
		[ -z "${3:-}" ] || printf '%s\n' "$3" | sed 's/^/       | /'
	fi
}

expect() { # expect <pass|reject> <description> <command...>
	local want="$1" desc="$2" out rc
	shift 2
	set +e
	out="$("$@" 2>&1)"
	rc=$?
	set -e
	if { [ "$want" = pass ] && [ "$rc" -eq 0 ]; } || { [ "$want" = reject ] && [ "$rc" -ne 0 ]; }; then
		record ok "$desc"
	else
		record fail "$desc (wanted $want, exit $rc)" "$out"
	fi
}

new_repo() { # new_repo -> prints the path of a repository with one commit
	local r
	r="$(mktemp -d "$tmp/repo.XXXXXX")"
	git init -q -b main "$r"
	git -C "$r" config user.name tester
	git -C "$r" config user.email tester@example.invalid
	git -C "$r" config commit.gpgsign false
	git -C "$r" config core.hooksPath "$hooks"
	git -C "$r" -c core.hooksPath=/dev/null commit -q --allow-empty -m 'chore(repo): start'
	printf '%s' "$r"
}

add_file() { # add_file <repo> <path>
	mkdir -p "$(dirname "$1/$2")"
	printf 'x\n' >"$1/$2"
	git -C "$1" add -f -- "$2"
}

commit_path() { # commit_path <repo> <path>: stage one file and commit it with hooks on
	add_file "$1" "$2"
	git -C "$1" commit -q -m 'test(repo): add a file'
}

commit_msg() { # commit_msg <repo> <message>: commit an empty change with hooks on
	git -C "$1" commit -q --allow-empty -m "$2"
}

unhooked_commit() { # unhooked_commit <repo> <message> [path]: commit with no hooks
	[ -z "${3:-}" ] || add_file "$1" "$3"
	git -C "$1" -c core.hooksPath=/dev/null commit -q --allow-empty -m "$2"
}

echo '# staged paths (pre-commit)'
for p in 'x/.hidden-tool/a.md' 'sub/TOOLNOTES.md' 'skills/a/SKILL.md' 'team-session/x' \
	'a.db-wal' 'k.keystore' '.env' '.env.local' 'agent/data/new.db' 'cache/app.sqlite3' \
	'certs/site.key' 'certs/site.pem' 'store.p12' 'plan/agent-tasks/T1.md' 'superpowers/x' \
	'my dir/.env' 'APP.DB' 'docs/NOTES.MD' 'SESSION-NOTES.md' 'PLAN.v2.md' \
	'certs/server.crt' 'server.pfx' 'home/id_ed25519'; do
	expect reject "rejects $p" commit_path "$(new_repo)" "$p"
done
for p in '.env.example' '.github/workflows/x.yml' 'README.md' 'CHANGELOG.md' \
	'QUICK_START_GUIDE.md' 'agent/.env.example' 'dashboard/.dockerignore' \
	'charts/x/.helmignore' 'docs/guide.md' 'agent/cmd/main.go' 'dir with space/file name.txt' \
	'docs/release-notes-v2.md' 'docs/v1.2.md'; do
	expect pass "accepts $p" commit_path "$(new_repo)" "$p"
done

r="$(new_repo)"
printf '%s\n' '# private notes' '^private/' >"$r/.git/info/local-guard-paths"
expect reject 'rejects a path listed in the local guard pattern file' commit_path "$r" 'private/notes.txt'
git -C "$r" reset -q
expect pass 'accepts a path the local guard pattern file does not list' commit_path "$r" 'public/notes.txt'

echo '# commit messages (commit-msg)'
r="$(new_repo)"
expect reject "rejects subject 'update stuff'" commit_msg "$r" 'update stuff'
expect pass "accepts 'fix(agent): handle ipv6 hosts'" commit_msg "$r" 'fix(agent): handle ipv6 hosts'
expect pass "accepts 'feat(api)!: drop the v3 routes'" commit_msg "$r" 'feat(api)!: drop the v3 routes'
expect pass "accepts 'build: pin the toolchain'" commit_msg "$r" 'build: pin the toolchain'
expect pass 'accepts a Merge subject' commit_msg "$r" "Merge branch 'topic' into dev-dashboard"
expect pass 'accepts a Revert subject' commit_msg "$r" 'Revert "fix(agent): handle ipv6 hosts"'
expect pass 'accepts a Reapply subject' commit_msg "$r" 'Reapply "fix(agent): handle ipv6 hosts"'
expect reject 'rejects an upper-case scope' commit_msg "$r" 'fix(Agent): handle ipv6 hosts'
expect reject 'rejects an unknown type' commit_msg "$r" 'feature: add a page'
expect reject 'rejects a missing description' commit_msg "$r" 'fix(agent):'
expect reject 'rejects a co-author trailer' commit_msg "$r" "$(printf 'fix(agent): handle ipv6 hosts\n\n%s: Someone <someone@example.invalid>' "$trailer")"
expect reject 'rejects a lower-case co-author trailer' commit_msg "$r" "$(printf 'fix(agent): handle ipv6 hosts\n\n%s: Someone <someone@example.invalid>' "${trailer,,}")"
expect reject 'rejects a line crediting a generator (with)' commit_msg "$r" "$(printf 'fix(agent): handle ipv6 hosts\n\n%s with a helper' "$generated")"
expect reject 'rejects a line crediting a generator (by)' commit_msg "$r" "$(printf 'fix(agent): handle ipv6 hosts\n\n- %s by a helper' "$generated")"
expect pass 'accepts a body that mentions generated files mid-sentence' commit_msg "$r" "$(printf 'fix(agent): handle ipv6 hosts\n\nThe parser now skips files that were %s by the build.' "${generated,,}")"

expect pass "accepts a short description 'fix: ok'" commit_msg "$r" 'fix: ok'
expect reject 'rejects a co-author trailer on a comment line that -m keeps' git -C "$r" commit -q --allow-empty -m 'fix(agent): handle ipv6 hosts' -m "# $trailer: Someone <someone@example.invalid>"
msg="$tmp/scissors-msg"
printf 'fix(agent): handle ipv6 hosts\n# ------------------------ >8 ------------------------\n+%s: shown in the diff only\n' "$trailer" >"$msg"
expect pass 'ignores the diff below the scissors line at commit time' bash -c 'cd "$1" && "$2/commit-msg" "$3"' _ "$r" "$hooks" "$msg"
expect pass 'accepts a local fixup! commit' git -C "$r" commit -q --allow-empty --fixup HEAD

printf '%s\n' '# local words' 'forbiddenword' >"$r/.git/info/local-message-patterns"
expect reject 'rejects a word from the local message pattern file' commit_msg "$r" 'fix(agent): mention ForbiddenWord here'
expect pass 'accepts a message without local words' commit_msg "$r" 'fix(agent): mention nothing odd'
git -C "$r" checkout -q -b forbiddenword-fix
expect pass 'ignores local words that only appear in the template comments' env GIT_EDITOR=true git -C "$r" commit -q --allow-empty -e -m 'fix(agent): mention nothing odd'
printf '%s\n' 'broken(' >"$r/.git/info/local-message-patterns"
expect reject 'rejects a commit when the local message pattern file is invalid' commit_msg "$r" 'fix(agent): mention nothing odd'

echo '# local identity (commit-msg)'
r="$(new_repo)"
printf '%s\n' '# allowed identities' 'Allowed Person <allowed@example.invalid>' >"$r/.git/info/local-identity"
expect reject 'rejects a commit by an identity not in the local identity file' commit_msg "$r" 'fix(agent): handle ipv6 hosts'
git -C "$r" config user.name 'Allowed Person'
git -C "$r" config user.email allowed@example.invalid
expect pass 'accepts a commit by the listed identity' commit_msg "$r" 'fix(agent): handle ipv6 hosts'
expect reject 'rejects an --author override that is not listed' git -C "$r" commit -q --allow-empty --author='Other <other@example.invalid>' -m 'fix(agent): handle ipv6 hosts'

echo '# pushes (pre-push)'
push_repo() { # push_repo -> repository with an origin that already has dev-dashboard
	local r b
	r="$(new_repo)"
	b="$r.remote.git"
	git init -q --bare "$b"
	git -C "$r" remote add origin "$b"
	git -C "$r" push -q origin HEAD:refs/heads/dev-dashboard 2>/dev/null
	git -C "$r" fetch -q origin
	git -C "$r" checkout -q -b topic origin/dev-dashboard
	printf '%s' "$r"
}
r="$(push_repo)"
unhooked_commit "$r" 'feat(agent): add a store' 'agent/store.go'
expect pass 'accepts a push of clean commits' git -C "$r" push -q origin topic
unhooked_commit "$r" 'chore(agent): keep a database' 'agent/data/runtime.db'
expect reject 'rejects a push whose range adds a rejected path' git -C "$r" push -q origin topic

r="$(push_repo)"
unhooked_commit "$r" 'chore(agent): keep a database' 'agent/data/runtime.db'
git -C "$r" rm -q --cached agent/data/runtime.db
unhooked_commit "$r" 'chore(agent): drop the database'
expect reject 'rejects a new branch where one commit added and a later one removed a rejected path' git -C "$r" push -q origin topic

r="$(push_repo)"
unhooked_commit "$r" 'update stuff' 'agent/a.go'
expect reject 'rejects a push containing a non-conventional subject' git -C "$r" push -q origin topic

r="$(push_repo)"
unhooked_commit "$r" "$(printf 'fix(agent): handle ipv6 hosts\n\n%s: Someone <someone@example.invalid>' "$trailer")" 'agent/b.go'
expect reject 'rejects a push containing a co-author trailer' git -C "$r" push -q origin topic

r="$(push_repo)"
printf '%s\n' 'Allowed Person <allowed@example.invalid>' >"$r/.git/info/local-identity"
unhooked_commit "$r" 'fix(agent): handle ipv6 hosts' 'agent/c.go'
expect reject 'rejects a push with a commit by an identity not in the local identity file' git -C "$r" push -q origin topic

r="$(push_repo)"
unhooked_commit "$r" 'fix(agent): handle ipv6 hosts' 'agent/e.go'
unhooked_commit "$r" 'fix(agent): handle ipv6 hosts' 'agent/f.go'
git -C "$r" commit -q --allow-empty --fixup HEAD
expect reject 'rejects a push containing an unsquashed fixup! commit' git -C "$r" push -q origin topic

r="$(push_repo)"
unhooked_commit "$r" 'fix(agent): handle ipv6 hosts' 'agent/g.go'
git -C "$r" commit -q --allow-empty -m 'fix(agent): handle ipv6 hosts' -m '# ------------------------ >8 ------------------------' -m "$trailer: Someone <someone@example.invalid>"
expect reject 'rejects a push whose stored message keeps a trailer below a scissors line' git -C "$r" push -q origin topic

# Someone else, in a clone without these hooks, adds a commit upstream that
# does not follow the rules; merging it in must not block the next push.
r="$(push_repo)"
other="$(mktemp -d "$tmp/other.XXXXXX")"
git clone -q --branch dev-dashboard "$r.remote.git" "$other"
git -C "$other" config user.name someone
git -C "$other" config user.email someone@example.invalid
printf 'x\n' >"$other/README.md"
git -C "$other" add README.md
git -C "$other" commit -q -m 'Update README.md'
git -C "$other" push -q origin dev-dashboard
unhooked_commit "$r" 'fix(agent): handle ipv6 hosts' 'agent/h.go'
git -C "$r" push -q origin topic
git -C "$r" fetch -q origin
git -C "$r" merge -q --no-edit origin/dev-dashboard
expect pass 'accepts a push after merging upstream commits that do not follow the rules' git -C "$r" push -q origin topic

# Commits fetched from another remote are checked when pushed to origin.
r="$(push_repo)"
fork="$(mktemp -d "$tmp/fork.XXXXXX")"
git clone -q --branch dev-dashboard "$r.remote.git" "$fork"
git -C "$fork" config user.name someone
git -C "$fork" config user.email someone@example.invalid
printf 'x\n' >"$fork/id.pem"
git -C "$fork" add id.pem
git -C "$fork" commit -q -m 'feat(agent): add a certificate'
git -C "$r" remote add contrib "$fork"
git -C "$r" fetch -q contrib
git -C "$r" merge -q --no-edit contrib/dev-dashboard
expect reject 'rejects a push of commits merged from another remote that add a rejected path' git -C "$r" push -q origin topic

r="$(push_repo)"
git -C "$r" checkout -q -b bad origin/dev-dashboard
unhooked_commit "$r" 'update stuff' 'agent/i.go'
git -C "$r" checkout -q -b good origin/dev-dashboard
unhooked_commit "$r" 'fix(agent): handle ipv6 hosts' 'agent/j.go'
expect pass 'names only the failing ref when several refs are pushed' bash -c '
	out="$(git -C "$1" push origin bad good 2>&1)" && exit 1
	grep -q "on refs/heads/bad" <<<"$out" && ! grep -q "on refs/heads/good" <<<"$out"' _ "$r"

r="$(push_repo)"
unhooked_commit "$r" 'fix(agent): handle ipv6 hosts' 'agent/d.go'
expect pass 'accepts a branch deletion' bash -c 'git -C "$1" push -q origin topic && git -C "$1" push -q origin --delete topic' _ "$r"

echo '# whole tree (--tree)'
r="$(new_repo)"
unhooked_commit "$r" 'chore(agent): add runtime databases' 'agent/data/agents.db'
add_file "$r" 'agent/data/agents.db-wal'
unhooked_commit "$r" 'chore(agent): add the write-ahead log'
expect reject 'rejects tracked runtime databases in --tree HEAD' bash -c 'cd "$1" && "$2" --tree HEAD' _ "$r" "$guard"
printf '%s\n' '# kept until removed' '^agent/data/agents\.db(-wal|-shm)?$' >"$r/.git/info/local-guard-allow"
expect pass 'accepts paths listed in the local allow file in --tree HEAD' bash -c 'cd "$1" && "$2" --tree HEAD' _ "$r" "$guard"
printf 'y\n' >"$r/agent/data/agents.db"
git -C "$r" add -f agent/data/agents.db
expect reject 'still rejects a staged change to an allowed database' git -C "$r" commit -q -m 'chore(agent): update the database'
git -C "$r" reset -q --hard
git -C "$r" rm -q --cached agent/data/agents.db agent/data/agents.db-wal
git -C "$r" commit -q -m 'chore(repo): remove tracked runtime databases'
rm -f "$r/.git/info/local-guard-allow"
expect pass 'accepts --tree HEAD once the databases are removed' bash -c 'cd "$1" && "$2" --tree HEAD' _ "$r" "$guard"
expect pass "accepts --range over a clean range" bash -c 'cd "$1" && "$2" --range HEAD~1..HEAD' _ "$r" "$guard"
expect reject 'rejects --range when a commit in it added a rejected path' bash -c 'cd "$1" && "$2" --range HEAD~3..HEAD' _ "$r" "$guard"
expect reject 'exits non-zero on an unknown mode' bash -c 'cd "$1" && "$2" --bogus' _ "$r" "$guard"
expect reject 'exits non-zero on an unknown revision' bash -c 'cd "$1" && "$2" --tree no-such-rev' _ "$r" "$guard"
printf '%s\n' 'broken(' >"$r/.git/info/local-guard-paths"
expect reject 'exits non-zero when the local guard pattern file is invalid' bash -c 'cd "$1" && "$2" --tree HEAD' _ "$r" "$guard"
rm -f "$r/.git/info/local-guard-paths"
expect pass 'accepts a file named MD with no extension' commit_path "$r" 'notes/MD'

printf '\npassed %d, failed %d\n' "$passed" "$failed"
[ "$failed" -eq 0 ]
