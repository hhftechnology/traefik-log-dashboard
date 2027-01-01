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

The dashboard uses pnpm only. `npm` and `yarn` stop with an error in `dashboard/`, and the checks reject a `package-lock.json` or `yarn.lock`. Install packages with `pnpm install --frozen-lockfile`, and commit `pnpm-lock.yaml` whenever a dependency changes.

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

Maintainers promote `dev-dashboard` to `main` with a pull request from `dev-dashboard`, merged with a merge commit (not squash or rebase), so `main` holds exactly the files the dev build tested. Contributors never merge into `main`.

- **Version**: the latest `vX.Y.Z` tag raised by the Conventional Commits since it: a `!` after the type or a `BREAKING CHANGE:` footer raises the major, any `feat` the minor, anything else the patch (`scripts/version.mjs`). The dev build of each `dev-dashboard` commit is built as that version, and the release recomputes it and stops if the two differ. A new major also needs the repository variable `RELEASE_ALLOW_MAJOR` set to it. `node scripts/print-version.mjs origin/dev-dashboard` prints the version the next release will get. Labels no longer choose the version.
- **Release check**: the pull request into `main` must have that version as the first section of `CHANGELOG.md`, and the README, the Kubernetes manifests and the Helm chart must name its images (`.github/scripts/check-release-prep.sh`). Images are published as `vX.Y.Z` only, with the `v`; `node scripts/install-tags.mjs --set vX.Y.Z` writes the tag everywhere it is needed.
- **What the merge does**: the `release` job (`.github/workflows/release.yml`, `scripts/release.mjs`) waits for the `release` environment's approval, checks that the push merges a tested `dev-dashboard` commit, and promotes that commit's dev build by digest: nothing is rebuilt. It writes a draft release with the notes, `release.json`, `CHANGELOG.md`, the 11 CLI files and `SHA256SUMS`, records the digest every image tag held in `release-journal.txt`, moves `vX.Y.Z`, `stable` and `latest` on Docker Hub and GHCR for the agent and then the dashboard, checks all 12 tags, and publishes the release last.
- **Release notes**: the `CHANGELOG.md` section for that version, the commit list (git-cliff with `cliff.toml`), the image digests and how to check the CLI files. A new major release opens with the previous release's images pinned by digest. This is why every change needs a clear changelog entry.
- **Release data**: `release/minimum-safe.json` (the oldest safe release of each component) and `release/compatibility.txt` go into `release.json`; change them in a pull request into `dev-dashboard` before the release.

### Resume an interrupted release

A run that stops leaves a draft release carrying `<!-- hhf-dev-merge <merge commit> -->` and, once it got that far, `release-journal.txt` (also kept as the run's `release-journal-<attempt>` artifact). Never create a tag, edit the draft or move an image tag by hand.

1. Read the failed run's summary and the draft's `release-journal.txt`: each tag with the digest it held before the release.
2. If a tag now points to a digest that is neither its journaled one nor this release's, or `vX.Y.Z` exists on another digest or commit, stop and find out why first.
3. Otherwise run the same `main` run again: `gh run rerun <run-id> --failed`. It finds the draft by its marker, uploads the files again, re-tags (the same digest again is harmless), checks every tag and publishes. "Already published" means an earlier attempt finished; the rerun only checks it.
4. If the dev run's artifacts have expired (90 days), run the `dev-dashboard` build of the same commit again first, then step 3.
5. "Behind the latest release" means a newer release already exists: stop; an older merge is never released.
6. "main has moved on" on the rerun means the next `dev-dashboard` merge reached `main` before the interrupted release finished. Neither run can finish it: the old run stops there, and the new merge's run stops at the draft that already holds the version. Put every alias back from the old draft's `release-journal.txt` (as below), delete the `vX.Y.Z` image tags the interrupted run wrote (journaled as `none`) on Docker Hub and GHCR, delete the old draft, then run the new merge's `main` run again. The release rehearsal (case `X11`) walks through this.

Rolling tags back is a maintainer step, not automated: point each tag back to its digest in `release-journal.txt` with `docker buildx imagetools create`, then mark the release as not latest. A tag journaled as `none` did not exist before the release (for v4.0.0, `stable`, since v3 had none): delete it on Docker Hub and as a GHCR package version, because `imagetools create` cannot remove a tag. A published `vX.Y.Z` tag stays.

`tests/release/rehearse.sh` rehearses every stop, resume and rollback above against two disposable local registries and a stand-in for GitHub, and never reaches Docker Hub, GHCR or GitHub. Run it after a change to `scripts/release.mjs` or `release.yml`: `tests/release/rehearse.sh up`, then `seed` (copies the v3.1.1 pair by digest, read-only), `all`, and `down` to remove the registries and their volumes. It needs Docker with Compose and Buildx, Git, `flock` and git-cliff 2.14.2.

## Test data

Use synthetic data only. Write test logs, IP addresses, host names, tokens and databases by hand or generate them; never commit real access logs, real addresses, real credentials or a database copied from a running install. Use the documentation address ranges (`192.0.2.0/24`, `198.51.100.0/24`, `203.0.113.0/24` and `2001:db8::/32`) and `example.com` or `.test` for host names.

## Reporting a security issue

Please do not report security problems in a public issue, discussion or pull request. Use **Report a vulnerability** on the repository's Security tab to send a private report to the maintainers. Include the affected version, what an attacker could do, and the steps to reproduce it.

## License

By contributing you agree that your contribution is licensed under the project's [AGPL-3.0 license](LICENSE).
