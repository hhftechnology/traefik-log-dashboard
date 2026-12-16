# Contributing to Traefik Log Dashboard

Thank you for helping. This guide covers the whole path of a change: setting up, starting a branch, committing, running the checks, opening a pull request, and how a release is made from it.

All work lands in the `dev-dashboard` branch first. Maintainers promote `dev-dashboard` to `main` when a release is ready, so never open a pull request into `main`.

## Prerequisites

| Tool | Version | Used for |
| --- | --- | --- |
| Git | 2.31 or later | worktrees, hooks and the scripts |
| Bash | 4.3 or later | the scripts and hooks (macOS ships 3.2, so install a newer one) |
| Go | 1.27.5 or later | the agent and the CLI |
| golangci-lint | 2.16.0 or later | Go lint checks |
| govulncheck | 1.11.0 or later | known Go vulnerabilities |
| Node.js | 24 (LTS) | the dashboard |
| pnpm | 12 | the dashboard's packages |
| Docker | 25 or later, with Compose and Buildx | image builds |

The dashboard uses pnpm only. `npm` and `yarn` stop with an error in `dashboard/` and `dashboard/runtime/`, and the checks reject a `package-lock.json` or `yarn.lock`. Install packages with `pnpm install --frozen-lockfile`, and commit `pnpm-lock.yaml` whenever a dependency changes.

## Start a change

Clone the repository once, then start each change in a fresh worktree:

```bash
git clone https://github.com/hhftechnology/traefik-log-dashboard.git
cd traefik-log-dashboard
scripts/new-change.sh fix-log-table-sort
```

`scripts/new-change.sh <name>` fetches `origin`, creates the branch `change/<name>` from `origin/dev-dashboard` in a new worktree next to your clone (`../traefik-log-dashboard-<name>`), and turns on the repository's hooks for the clone and all its worktrees. The name may use letters, digits, dots and dashes.

| Option | Effect |
| --- | --- |
| `--branch-prefix <prefix>` | use another prefix than `change/`, for example `--branch-prefix feat/` |
| `--base <ref>` | start from another ref than `origin/dev-dashboard` |
| `CHANGE_GIT_NAME`, `CHANGE_GIT_EMAIL` | set the commit name and email for the new worktree only; this turns on Git's `extensions.worktreeConfig` setting in the clone |
| `CHANGE_POST_CREATE` | an executable that runs with the new worktree's path once it exists, for your own set-up steps |

Work, commit and push from the new worktree. When the change is merged, remove it with `git worktree remove ../traefik-log-dashboard-<name>`.

If you prefer a plain branch, create it from `dev-dashboard` and turn on the hooks yourself with `git config core.hooksPath .githooks`.

## Commit messages

Commit subjects follow [Conventional Commits](https://www.conventionalcommits.org/en/v1.0.0/):

```text
type(scope): description
```

- **Types**: `feat`, `fix`, `perf`, `refactor`, `test`, `docs`, `build`, `ci`, `chore` and `revert`.
- **Scopes**: `agent`, `dashboard`, `server`, `cli`, `api`, `store`, `auth`, `ui`, `mobile`, `deploy`, `release`, `deps` and `repo`. The scope is optional and always lower case.
- **Breaking changes**: add `!` after the scope, as in `feat(api)!: drop the v1 log endpoint`, or a `BREAKING CHANGE:` footer that says what users must change.
- Write the description in the imperative ("add", "fix"), in lower case, with no full stop.
- Keep one logical change per commit, and never rewrite history that is already on `dev-dashboard`.

Every commit is credited to its own author only. Co-author trailers and lines that credit a code generator are rejected.

## What the hooks block

The hooks live in `.githooks/`. `scripts/new-change.sh` turns them on; in any other clone run `git config core.hooksPath .githooks` once.

- **pre-commit** runs `scripts/guard-paths.sh --staged`. It refuses files that must stay out of the repository: hidden files and folders that are not on its allowed list, upper-case Markdown note files other than the project documents, local tool and planning folders, runtime databases (`*.db`, `*.sqlite*`), `.env` files other than `.env.example`, and keys, certificates and keystores. Each refused path is listed with the reason and the command that fixes it.
- **commit-msg** checks the subject against the format above and refuses co-author trailers and lines that credit a code generator.
- **pre-push** runs the same path and message checks on every commit you are about to push that the remote does not have yet, so a file added in one commit and removed in a later one is still caught.

Do not bypass the hooks with `--no-verify`. The same checks run again in continuous integration, so a bypassed commit fails there instead.

## Run the checks

`scripts/check.sh` runs the project's gates and prints one summary table:

```bash
scripts/check.sh            # guard, go and web
scripts/check.sh all        # everything, including contract and docker
scripts/check.sh go web     # only the scopes you name
```

| Scope | What it runs |
| --- | --- |
| `guard` | the path guard on staged files and on every commit since `origin/dev-dashboard` |
| `go` | for every Go module: `go mod verify`, `gofmt -l`, `go vet`, `golangci-lint run`, `go test -race`, `govulncheck` and `go build -trimpath` |
| `web` | in `dashboard/`: `pnpm install --frozen-lockfile`, type checks for the client and the server, lint, unit tests, component tests, the build and end-to-end tests |
| `contract` | the API contract drift check |
| `docker` | `docker compose config` and both image builds |

Each row reads `PASS`, `FAIL` or `BLOCKED`. `BLOCKED` means the suite does not exist yet and a planned change owns it; `scripts/check-pending.txt` names that change. A suite that is missing without such an entry is a `FAIL`, never a pass. A tool below the minimum version in the table above is also a `FAIL`. The script exits non-zero when any row fails. It keeps full logs, build outputs and coverage files inside the Git directory (`git rev-parse --git-path check`), so they never show up as changes, and writes the last summary to `git rev-parse --git-path check-summary.txt`. If a build changes a tracked file, the summary ends with a warning that names it, because the committed copy is then out of date. Set `CHECK_BASE` to compare against another base than `origin/dev-dashboard`.

Run `scripts/check.sh` before you push and fix every `FAIL`.

## Open a pull request

1. Push your branch and open a pull request into **`dev-dashboard`**.
2. Give it a Conventional title, in the same format as a commit subject.
3. Add an entry to `CHANGELOG.md` under **Unreleased**, in the section that fits (`Added`, `Changed`, `Fixed`, `Removed` or `Security`). Say what changed for someone running the dashboard, not how the code changed.
4. In the description, say what a user would see before and after the change and how you tested it.
5. `scripts/handoff.sh` starts that summary for you with the branch, the commits it compares, the changed paths, the tool versions and the last check summary. It writes to a folder outside the repository, so none of it is committed by accident:

   ```bash
   CHANGE_EVIDENCE_DIR=~/change-notes scripts/handoff.sh
   ```

   It refuses a folder inside any worktree of the repository and never overwrites an existing file.

## Review

A maintainer reviews every pull request, and continuous integration must pass before it is merged. Reviewers check that the change does what it says, that it has tests, that the changelog entry is clear, and that no local or private files are in the diff. Answer review comments with new commits on the same branch rather than force-pushing over commits a reviewer has already seen.

## Releases

Maintainers promote `dev-dashboard` to `main` with a pull request from a `dev-*` branch. Contributors never merge into `main`.

- **Version**: merging that pull request tags the next release. The minor number goes up by one (3.1.1 to 3.2.0) unless the pull request has the `release:major` or `release:patch` label. The version in `dashboard/package.json` is a floor that the tag never undercuts, so a new major release starts by raising it there.
- **Release check**: before the merge, the pull request must carry the new version in `dashboard/package.json` and as the first section of `CHANGELOG.md`. Nothing is tagged when the two differ.
- **Release notes**: the GitHub release body is the `CHANGELOG.md` section for that version, followed by the image names, the CLI binaries and the merged pull requests. This is why every change needs a clear changelog entry.
- **Publishing**: the tag builds and publishes the agent and dashboard images and the CLI binaries with their checksums.

## Test data

Use synthetic data only. Write test logs, IP addresses, host names, tokens and databases by hand or generate them; never commit real access logs, real addresses, real credentials or a database copied from a running install. Use the documentation address ranges (`192.0.2.0/24`, `198.51.100.0/24`, `203.0.113.0/24` and `2001:db8::/32`) and `example.com` or `.test` for host names.

## Reporting a security issue

Please do not report security problems in a public issue, discussion or pull request. Use **Report a vulnerability** on the repository's Security tab to send a private report to the maintainers. Include the affected version, what an attacker could do, and the steps to reproduce it.

## License

By contributing you agree that your contribution is licensed under the project's [AGPL-3.0 license](LICENSE).
