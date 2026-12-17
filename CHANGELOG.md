# Changelog

All notable changes to Traefik Log Dashboard are recorded in this file.

The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/) and the project uses [Semantic Versioning](https://semver.org/). Work merged into `dev-dashboard` is listed under **Unreleased** until it ships in a tagged release.

## [Unreleased]

### Added

- **Forum sync**: New issues, issue comments and GitHub Discussions are mirrored to the project's category on forum.hhf.technology through the shared `hhftechnology/.github` workflows (`.github/workflows/forum-sync.yml`). It runs only on issue and discussion events, never on a push or pull request, and needs the repository secrets `FORUM_SYNC_TOKEN` and `FORUM_SYNC_URL`. This came from `main` (#233) and is now on `dev-dashboard` too, so the two branches no longer differ.
- **Tests on every change**: Continuous integration runs on every pull request into `main` or `dev-dashboard` and on every push to those two branches. The agent and the CLI are checked for tidy modules, formatting, `go vet`, tests with the race detector in shuffled order, known vulnerabilities, lint findings in changed code and a static build; the log parser is fuzzed and the CLI is cross-built for every release target. The dashboard is type checked (client and server), linted, unit tested and built. The Compose file is validated, the Helm chart is linted strictly and rendered, the Kubernetes manifests are built with kustomize, and both container images are built for every platform they are published for, and the amd64 image of each is started to check that it answers.
- **Automatic release tags**: Merging a pull request from a `dev-*` branch into `main` tags the next release and starts the release build. The minor number goes up by one (3.1.1 to 3.2.0) unless the pull request has a `release:major` or `release:patch` label. The version in `dashboard/package.json` is never undercut, so a new major release starts by setting it there. A release can also be started by hand from the Release workflow on `main`.
- **Release check before merging into `main`**: A pull request into `main` must already carry the version it will be tagged with, both in `dashboard/package.json` and as the first section of this changelog, so the tag, the version the dashboard shows and the changelog agree. Nothing is tagged when they differ.
- **Release build**: A version tag publishes the agent and the dashboard to Docker Hub and the GitHub Container Registry under that version, builds the CLI for Linux, macOS, Windows and FreeBSD, and creates the GitHub release with the binaries and their checksums attached.
- **Agent version**: The agent reports the release it was built from. The start-up log names the version, commit and build time, and the JSON answer at `/` carries the version.
- **CLI version**: `traefik-log-dashboard -version` prints the CLI's version, commit and build time.
- **Log table sorting**: The logs table sorts by a column when its header is clicked, and shows the sort direction beside the header.
- **`DASHBOARD_MAX_HISTORY_LOAD`**: Sets how many log lines the dashboard loads on its first connection to an agent. It defaults to 5000.
- **Go toolchain pin check**: `scripts/tests/toolchain-pins.test.sh` checks that every `go.mod` declares Go 1.27.5 or later and that all modules declare the same version, that every `GO_VERSION` in a workflow that sets up Go equals that version and every `go-version:` setting reads it, and that every `golang` base image in a Dockerfile carries a Go version tag of 1.27.5 or later and is pinned by its image digest. An image without a version tag, such as `golang` or `golang:latest`, fails the check. It lists each file that falls short and exits non-zero. A different minimum can be passed as its first argument.
- **Path guard**: `scripts/guard-paths.sh` rejects paths that must stay out of the repository: hidden files and folders that are not on its allowed list (the allowed list includes `.github`, `.githooks`, `.gitignore`, `.gitattributes`, `.dockerignore`, `.helmignore` and `.env.example`); upper-case Markdown note files (judged by the name before its first dot, so `SESSION-NOTES.md` and `PLAN.v2.md` count, with any case of the `.md` ending) other than the project documents (`README.md`, `CHANGELOG.md`, `QUICK_START_GUIDE.md`, `CONTRIBUTING.md`, `LICENSE.md`, `SECURITY.md` and `CODE_OF_CONDUCT.md`); `skills`, `team-session`, `superpowers` and `agent-tasks` folders; runtime databases (`*.db` and `*.sqlite*` with their `-wal` and `-shm` files); `.env` files other than `.env.example`; and keys, certificates and keystores (`*.pem`, `*.key`, `*.crt`, `*.cer`, `*.der`, `*.p12`, `*.pfx`, `*.p8`, `*.ppk`, `*.jks`, `*.keystore`, `*.mobileprovision` and SSH keys named `id_rsa`, `id_dsa`, `id_ecdsa` or `id_ed25519`). It checks the staged files (`--staged`), every commit of a range (`--range origin/dev-dashboard..HEAD`), or every path tracked at a revision (`--tree HEAD`). Each rejected path is listed with the reason and the command that fixes it. More paths to reject can be listed in a local `.git/info/local-guard-paths` file, and tracked paths that `--tree` should accept for now in `.git/info/local-guard-allow`; neither file is ever committed.
- **Commit hooks**: `.githooks/` holds three hooks, turned on in a clone with `git config core.hooksPath .githooks`. `pre-commit` runs the path guard on the staged files. `commit-msg` requires a Conventional Commits subject (`type(scope): description` with the types feat, fix, perf, refactor, test, docs, build, ci, chore and revert, an optional lower-case scope and an optional `!` for a breaking change; `Merge`, `Revert` and `Reapply` subjects pass; local `fixup!`, `squash!` and `amend!` commits pass until they are pushed) and rejects co-author trailers and lines that credit a generator, also on comment lines that `git commit -m` keeps. `pre-push` runs the path guard and the same message checks on every commit being pushed that the target remote does not have yet, so commits already upstream (for example after merging `dev-dashboard` in) are not checked again, commits merged in from another remote such as a fork are checked, while a commit that adds a rejected file is caught even when a later commit removes it again. A pattern file that is not a valid regular expression stops the check with a message instead of being skipped. Both message checks also reject words listed in a local `.git/info/local-message-patterns` file (at commit time they ignore the template comment lines). Where a local `.git/info/local-identity` file exists, the hooks accept only the authors and committers listed in it; clones without that file, such as outside contributors', are not affected. When the target remote has no remote-tracking branches yet, `pre-push` says so and checks the whole history, and its message names the `git fetch` command for that remote. The hooks and the path guard need bash 4.3 or later and stop with a clear message on older versions, such as the bash 3.2 that macOS ships.
- **Guard tests**: `bash scripts/tests/guard-hooks.test.sh` runs 86 checks of the path guard and the three hooks in throwaway repositories, so it never changes the checkout it runs from.
- **pnpm migration check**: `scripts/tests/pnpm-migration.test.sh <project>` checks that a Node project uses pnpm and nothing else: no `package-lock.json`, `npm-shrinkwrap.json` or `yarn.lock` and a `pnpm-lock.yaml` present, no `package.json` script calling npm, npx or yarn, `packageManager` pinned to pnpm 12.29.0, no npm `overrides`, `pnpm` field or `engines.npm` left in `package.json`, overrides in `pnpm-workspace.yaml` that keep esbuild at 0.28.1 or later and launch-editor at 2.14.2 or later, and no esbuild or launch-editor in the lockfile below those versions. CI runs it for `dashboard/` before installing.

- **Frozen-builds check**: `scripts/tests/frozen-builds.test.sh` checks that every Dockerfile, Makefile and shell script outside `docs/` builds from locked inputs with pnpm only. It fails when one of them calls npm, npx or yarn as a command (also after `sudo`, `env`, `RUN --mount=...` or by path, such as `/usr/bin/npm`), when a `FROM` names an image that is not pinned by digest (only `scratch` and earlier stages are exempt, and a `FROM` that is only a variable must be pinned), when a Dockerfile runs `go mod tidy`, when a `pnpm install` lacks `--frozen-lockfile`, or when a Dockerfile runs pnpm without copying a `pnpm-lock.yaml` in. For every project a Dockerfile installs from, it checks with the pinned pnpm that the unchanged lock is accepted and that a `package.json` whose dependency range changed without a new lock is refused (`ERR_PNPM_OUTDATED_LOCKFILE`). It also checks that every package in `dashboard/runtime/pnpm-lock.yaml` is in `dashboard/pnpm-lock.yaml` at the same version. It needs bash 4, git, jq and pnpm 12.29.0. CI runs it in the `web` job of the Checks workflow.
- **Build context leak check**: `scripts/tests/context-leak.test.sh` checks that local-only files never reach a commit, a push, a Docker build or a package. In a throwaway worktree it plants nested files of the kinds the path guard rejects (by default a hidden tool folder, upper-case Markdown notes, a hidden state folder, a `skills` folder inside `src/` and a runtime database file) and checks that `pre-commit` rejects them, that `pre-push` rejects a commit that holds them, that `scripts/guard-paths.sh --tree` rejects that commit, that neither the `agent/` nor the `dashboard/` Docker build context holds any of them while each still holds the files its image build reads, and that `pnpm pack --dry-run` in `dashboard/` lists none of them. Other paths to plant can be passed as arguments. It prints each check as ok, FAIL or BLOCKED and exits 0 when all pass, 1 when one fails and 2 when Docker or pnpm is missing for a check. It needs bash 4, git, a running Docker engine with BuildKit (buildx) and pnpm 12.29.0; it leaves nothing behind in the checkout it runs from. CI does not run it yet.
- **Workflow policy check**: `scripts/tests/workflow-policy.test.sh` checks every workflow that a pull request can start, directly or through `workflow_run`. It fails a workflow that references a secret in any form (`secrets.<name>`, `secrets['<name>']`, `toJSON(secrets)` or `secrets: inherit`) or the workflow's GitHub token, logs in to a registry with `docker/login-action`, sets `push:` to `true` or to an expression, has no top-level `permissions` block, or grants write access at the top level or in any job, uses an action or reusable workflow that is not pinned to a full 40-character commit SHA, or checks out without `persist-credentials: false`. A reusable workflow that a pull request workflow calls through a local `uses: ./.github/workflows/<file>`, directly or through another called workflow, is checked by the same rules; it may declare secrets under `workflow_call` but not read them. A workflow that uses `pull_request_target` fails whatever else it does. The release workflow's tag job is the one exemption: it may use the GitHub token and write access, only on a closed pull request, and the check says so in its output. With no arguments it checks every file in `.github/workflows/`; `--self-test` runs each rule against a small workflow that breaks only that rule. It needs bash and Python 3 with PyYAML.
- **Commit and path checks on pull requests**: The Checks workflow runs `scripts/guard-paths.sh --range` on the commits of each pull request (or the commits a push adds), checks each commit message with the same rules as the `commit-msg` hook (a Conventional Commits subject, no co-author trailer, no line that credits a generator), and fails when a `package-lock.json`, `yarn.lock` or `npm-shrinkwrap.json` is tracked anywhere.
- **Checks pipeline**: `.github/workflows/main.yml` is the one workflow a pull request or a push starts. It runs on pull requests into `dev-dashboard` or `main` and on pushes to those branches, and calls the reusable `.github/workflows/checks.yml` with the exact commit to check (`revision`) and whether the caller publishes images itself (`publish`, off by default). Every checkout in `checks.yml` checks out that commit and keeps no credentials. Its jobs are `guard` (commit paths and messages), `scripts` (script tests, shellcheck, actionlint, yamllint and the workflow policy check), `go` (one run per Go module), `web` (the dashboard), `deploy` (Compose, Helm and kustomize), `images` (one run per image and platform, each scanned for vulnerabilities), `scanner` (the scan itself must still find a known vulnerability), `deps` (dependency floors, advisories and licenses), `secrets` (gitleaks), `contract` (the API contract checks), `hygiene` (changelog, release numbering and attribution) and `gate`. `gate` waits for every other job and fails unless each one succeeded, so a branch ruleset needs to require `checks / gate` only; a job added later only has to be added to its `needs`. The images job is skipped only when `publish` is on, and `gate` accepts that skip and no other.
- **Image, dependency and secret scanning**: The Checks workflow now scans everything it builds and installs, and nothing is ignored. The `images` job builds each image once per platform (agent for `linux/amd64`, `linux/arm64` and `linux/arm/v7`, dashboard for `linux/amd64` and `linux/arm64`) and scans that build with Trivy 0.77.0, run from its image pinned by digest, through `scripts/ci/scan-image.sh`. Its checks are now named for the platform: `checks / images (agent amd64)`, `(agent arm64)`, `(agent armv7)`, `(dashboard amd64)` and `(dashboard arm64)` replace `checks / images (agent)` and `checks / images (dashboard)`, and the rulesets in `.github/rulesets/` and the recorded names in `scripts/ci/testdata/check-names.json` require all five, as well as `checks / go (api/tools/validate)`, which the rulesets had missed. Any HIGH, CRITICAL or UNKNOWN vulnerability fails the job, fixable or not. The vulnerability database download is retried across its mirrors, but a scan is never retried. Each scan keeps its JSON report as the `scan-<image>-<arch>` artifact for 30 days, and `gate` fails unless all five reports are there and readable. The new `scanner` job builds two tiny images from scratch on every run, one holding lodash 4.17.15 and one holding nothing, and fails unless the scan fails the first with exit status 1 and passes the second, so a scanner that has stopped finding anything cannot pass. The new `deps` job installs every pnpm project (`dashboard`, `dashboard/runtime` and `tests/baseline/capture`) from its lockfile and runs three checks. `scripts/ci/floors.mjs` checks the security floors in `scripts/ci/floors.json`: Go 1.27.5 in every `go.mod` and `golang` image, pnpm 12 stable, vite 8.4.3, vitest and its browser and UI packages 5.1.2, esbuild 0.28.1, launch-editor 2.14.2, Playwright 1.64.1, `@playwright/mcp` exactly 0.0.84 and the patched `react-server-dom-*` releases. It also requires every Dockerfile image to be pinned by digest, and fails on a `pnpm` field in `package.json`, on a dependency build script that was not approved, and on any `.trivyignore`, `.gitleaksignore` or `.gitleaks.toml`. `scripts/ci/audit.mjs` fails on HIGH and CRITICAL advisories from `pnpm audit`, and on an audit that did not reach the registry. `scripts/ci/licenses.mjs` checks every npm and Go dependency's license against `scripts/ci/license-policy.json` (MIT, Apache-2.0, BSD-2-Clause, BSD-3-Clause, ISC, 0BSD, MPL-2.0, CC0-1.0 and BlueOak-1.0.0); Go licenses come from go-licenses 2.0.1. The new `secrets` job runs gitleaks 8.30.1 over the commits a pull request or push adds and over the checked-out files, with no ignore file and no inline `gitleaks:allow`. go-licenses and gitleaks are built from source with Go 1.27.5 by `scripts/ci/install-go-tool.sh`, which raises the modules their releases ship with known vulnerabilities (`golang.org/x/text` 0.45.0 and `golang.org/x/net` 0.64.0 for go-licenses; brotli 1.2.7, `klauspost/compress` 1.20.2, `ulikunitz/xz` 0.5.15, `golang.org/x/crypto` 0.62.0, `golang.org/x/text` 0.45.0 and `nwaples/rardecode` 2.4.6 for gitleaks), refuses any downgrade, and checks the result with `govulncheck -mode=binary` before it runs. go-licenses is run with `GOROOT` set, since a build with `-trimpath` otherwise prints an empty report, and `scripts/ci/licenses.mjs` fails on an empty report or license list. A finding already in the tree passes only while `scripts/ci/security-exceptions.json` lists it with an expiry date, an owner approval field and the change that removes it. A new finding, a lapsed entry, a malformed entry or an entry that no longer matches anything fails the job, and the script tests fail on an expiry that is not a real date or is more than 90 days ahead. An image entry covers every platform of that image, so a finding seen on only one platform cannot be listed. The file lists 94 such findings today, all expiring on 2027-01-31 and awaiting owner approval: vite and vitest below their floors, 60 HIGH and CRITICAL advisories in `dashboard` and `dashboard/runtime`, six licenses outside the policy, and 26 vulnerabilities in the dashboard image (body-parser, http-proxy-middleware and proxy-addr in its runtime, and 22 in the `tar` that ships inside the npm of the Node base image). The agent's `golang.org/x/sys` is raised from 0.21.0 to 0.44.0 so its image scans clean. `node --test scripts/ci/floors.test.mjs` and `bash scripts/tests/scan-image.test.sh` test these checks against fixtures and a stand-in for Trivy.
- **Suite coverage test**: `node --test scripts/ci/suites.test.mjs` checks the two workflows themselves: the go job lists every `go.mod` in the repository, the web job runs `type-check`, `lint`, `test:unit`, `test:components`, `build` and `test:e2e`, the images job builds and scans the agent for `linux/amd64`, `linux/arm64` and `linux/arm/v7` and the dashboard for `linux/amd64` and `linux/arm64` without pushing and `gate` checks every scan report, the `deps` and `secrets` jobs run the floors, audit, license and gitleaks checks with nothing ignored, every action is pinned to a full commit SHA with its release in a `# vX.Y.Z` comment, every checkout keeps no credentials, neither workflow reads a secret, asks for write access, logs in or pushes, `main` runs are never cancelled, and `gate` waits for every job. It uses Node's built-in test runner only.
- **Pending suites**: `scripts/ci/run-suite.sh` runs each required dashboard script (`web:<script>`) and the API contract drift check (`contract:check`, from `scripts/check-contract.sh`). A required suite that does not exist yet passes with a warning only when `scripts/check-pending.txt`, the same list `scripts/check.sh` reads, names the change that delivers it; any other missing suite fails the build. Component tests and end-to-end tests are listed there for now, and the suite coverage test fails as soon as a listed suite exists, so the list cannot go stale. Before end-to-end tests, the Playwright browser is installed and Playwright must be 1.64.1 or later.
- **Helm built from source**: `scripts/ci/install-helm.sh <dir>` builds helm v4.3.3 from its release tag (commit checked) with Go 1.27.5 and `golang.org/x/net` v0.64.0, then checks the binary with `govulncheck -mode=binary`, in place of downloading the release binary, which is built with an older Go.
- **Workflow lint**: The Checks workflow lints every workflow with actionlint 1.7.12 (built from source with Go 1.27.5 and checked with `govulncheck -mode=binary` before it runs) and with yamllint 1.38.0, installed from PyPI wheels pinned by SHA-256 in `.github/workflow-lint-requirements.txt`, then runs the workflow policy check and its self-test.
- **v3 baseline captures**: `tests/baseline/` records how v3 behaves today, so later changes can be compared against it. `capture/run-stack.sh` builds the agent and CLI, generates synthetic Traefik logs (`fixtures/gen.py`: a fixed seed and clock, documentation IP ranges and `example.com` hosts, output pinned by `fixtures/SHA256SUMS`), and starts three agents (JSON log; Common Log Format with system monitoring off; empty log), a local stub for GeoIP lookups and alert webhooks, a deliberately slow proxy and two dashboards (six agents including a stopped one and one with a wrong token, and no agents). Everything runs inside a private network namespace that has loopback only, so no request can leave the machine, and in its own process namespace, so nothing outlives a run. It stores 97 API responses in `api/` covering every agent and dashboard route (agent logs and system, dashboard agents, alerts, location, proxy, mobile and static routes, including unauthenticated, wrong-token, wrong-agent, agent-down and create, update and delete cases), the Discord, Telegram and generic webhook payloads from webhook tests, rule tests and a scheduler run in `alerts/`, and the CLI's three views at 80, 120 and 200 columns started with `--demo`, live, and live with demo data switched on in `cli/`. Responses are normalized (times, IDs, secrets, durations, machine figures and local paths replaced by placeholders, keys sorted), and the CLI's clock and machine panel are masked, so two runs give identical `api/` and `alerts/` files; the CLI files that still differ between runs are listed in the README. `capture/routes.tsv` lists every route with the captures that record it, and `capture/routes.py` checks that list against the routes the source declares. `capture/check-captures.sh` checks that every listed capture is present, answered and well formed, that each alert reached the expected channels, that no unexpected, credential-bearing or path-bearing file is left, and with `--screens` that every screen in `capture/manifest.tsv` was captured in light and dark at 390, 1280 and 1920 pixels with its accessibility tree. `capture/screens.spec.ts` takes those screens with Playwright 1.66.0 against the production build; screens are not committed and have not been made yet. `tests/baseline/README.md` explains how to run it and lists v3 behaviour recorded as found: the CLI's `--demo` still calls the agent and shows "Disconnected" (the `d` key does switch demo data on), its bars lose multi-byte characters, it can show service error rates above 100% and its dashboard view is taller than 45 rows, and dashboard agent IDs from the environment always gain an `agent-env-` prefix.
- **Contributing guide**: `CONTRIBUTING.md` explains the whole path of a change: the tools and versions needed (Go 1.27.5, golangci-lint 2.16.0, govulncheck 1.11.0, Node 24, pnpm 12, Docker with Compose and Buildx, Bash 4.3 and Git 2.31), starting a change with `scripts/new-change.sh`, Conventional Commits with the allowed types and scopes, what each hook blocks, running `scripts/check.sh`, opening a pull request into `dev-dashboard` with a Conventional title and a changelog entry, review, how maintainers promote `dev-dashboard` to `main`, how the version number and the release notes are worked out, pnpm only, synthetic test data only, and reporting security problems privately through the repository's Security tab.
- **Start a change**: `scripts/new-change.sh <name>` fetches `origin` and creates the branch `change/<name>` from `origin/dev-dashboard` in a new worktree beside the clone (`../<clone>-<name>`), and turns on the repository's hooks for the clone and all its worktrees. `--branch-prefix` and `--base` change the prefix and the starting point. `CHANGE_GIT_NAME` and `CHANGE_GIT_EMAIL` set the commit identity for that worktree only (this turns on Git's `extensions.worktreeConfig` setting), and `CHANGE_POST_CREATE` names an executable that runs with the new worktree's path for local set-up. It refuses a name with characters other than letters, digits, dots and dashes, a name Git would not accept as a branch, a branch that already exists and a worktree folder that already exists.
- **One command for every check**: `scripts/check.sh [guard|go|web|contract|docker|all]` runs the project's gates and prints one table with a `PASS`, `FAIL` or `BLOCKED` row per suite, its time and a note, followed by the totals. With no argument it runs `guard`, `go` and `web`. `guard` runs the path guard on the staged files and on every commit since `origin/dev-dashboard` (or `CHECK_BASE`). `go` runs, for every Go module in the repository, `go mod verify`, `gofmt -l`, `go vet`, `golangci-lint run`, `go test -race -count=1` with coverage, `govulncheck` and `go build -trimpath`. `web` runs, in `dashboard/`, `pnpm install --frozen-lockfile` and the scripts `type-check`, `type-check:server`, `lint`, `test:unit`, `test:components`, `build` and `test:e2e`, and checks the Playwright version when end-to-end tests exist. `contract` runs the API contract drift check, and `docker` checks `docker compose config` and builds both images, or shows one `docker:engine` failure when no Docker engine is running. A tool below the project's minimum (Go 1.27.5, golangci-lint 2.16.0, govulncheck 1.11.0, Node 24, pnpm 12, Playwright 1.64.1) fails its scope with a row that names every shortfall. A suite that does not exist yet shows `BLOCKED` with the change that will add it when it is listed in `scripts/check-pending.txt`, and `FAIL` otherwise, so a missing suite never counts as passing. The script exits 1 when any row fails and 2 for an unknown scope. Full logs, build outputs and coverage files go inside the Git directory (`git rev-parse --git-path check`), so they never show up as changes. When the web checks change a tracked file, such as an out-of-date committed build, the summary ends with a warning that names it. The last summary is kept in `git rev-parse --git-path check-summary.txt`.
- **Pending suites list**: `scripts/check-pending.txt` lists the suites that are planned but not written yet, with the change that owns each and why: the dashboard's component tests and end-to-end tests.
- **Change summary**: `scripts/handoff.sh [name]` writes a Markdown summary of the current branch into the folder named by `CHANGE_EVIDENCE_DIR`: the branch, its base and the commits compared, the head commit, the changed paths, the installed tool versions, the last `scripts/check.sh` summary, and empty sections for reproduction output, risks, rollback and reviews. It refuses when `CHANGE_EVIDENCE_DIR` is not set, when the folder is inside any worktree of the repository or inside its Git directory, and when the file already exists, so a summary is never committed or overwritten by accident.
- **Contributor scripts test**: `bash scripts/tests/contributor-scripts.test.sh` runs 38 checks of `new-change.sh`, `check.sh` and `handoff.sh` in throwaway repositories with stand-in tools, covering the worktree and branch they create, the names they refuse, every gate and its row, the version floors, the Docker rows, the warning for changed tracked files, `BLOCKED` rows for pending suites, the summary file and the folders `handoff.sh` refuses, and a new summary folder given with a trailing slash. It never changes the checkout it runs from.
- **Legacy route map**: `api/legacy-routes.yaml` lists every v3 route the dashboard server and the agent declare (55 in all: 44 on the dashboard, 11 on the agent), with its source line, auth, request parameters, responses and errors, timeouts, the clients that call it and its feature IDs, and what replaces it in the planned `/api/v1` contract. 45 routes map to a v1 operation, 7 are retired (the agent's `/stream` and `/resources` aliases, its `/api/notify` relay, and the untyped `/api/logs/*`, `/api/system/*`, `/api/mobile/logs/*` and `/api/mobile/system/*` passthroughs, each to be replaced by typed operations) and 3 are kept (built assets, static files and the page fallback). It also compares the v3 log stream with the planned v1 stream event by event, maps each `mobile.test.ts` case to a planned test, records the routes the documentation names that do not exist, and answers issue #144 (and discussion #153): `/api/logs/metrics` and `/api/system/stats` were never routes, and `/api/location/lookup` is a dashboard route that takes POST only.
- **Legacy route map check**: `api/tools/check-legacy-routes.sh` reads the routes from `dashboard/server/index.ts` and the routers it mounts, every agent Go file, the CLI's request URLs, the web client's `/api/...` calls and the `mobile.test.ts` case names. It fails when a route has no entry, a route call is written in a form it cannot read (such as a computed path, `app.route`, a mounted router it does not know or a call it does not know as middleware), two entries name the same route, an entry lacks a field, a disposition, a timeout in milliseconds or a response that starts with a status code, an entry names a route the source no longer declares, a CLI or web call has no entry for that client, a test case is not mapped, a mapped test case or skipped web call no longer exists, or a skipped web call appears more than once in its file. It ignores calls inside comments, and reads strings and regular expressions so that neither can hide a route. It exits 2 for a setup problem, such as missing PyYAML or a map that is not valid YAML. `--list` prints what it read. It needs bash, Python 3 and PyYAML; CI does not run it yet.
- **API contract skeleton**: `api/openapi.yaml` starts the v1 HTTP contract of the dashboard server (OpenAPI 3.1, served under `/api/v1`) with the shared parts every later operation uses: one `Error` object for every non-2xx answer with a stable snake_case `error` code and the request ID, an `X-Request-Id` header accepted on every request and returned on every response, list paging with an opaque position token and a `limit` of 100 by default and 1000 at most, RFC 3339 UTC timestamps with milliseconds, durations in milliseconds and sizes in bytes, nullable values where a value can be unknown (so 0 always means a measured zero), the `session`, `apiToken` (`X-API-Key` header) and `agentToken` security schemes, a permission (`x-permission`) and a timeout class (`x-timeout-class`) on each operation, and the reusable error responses from 400 to 504. Three operations use them so far: `GET /health/live` and `GET /health/ready`, which are public, and `GET /version`, which needs a session or an API token. The cookie name and the API token header are provisional. `api/README.md` explains the conventions.
- **API contract lint**: `api/tools/lint.sh` lints the contract with Redocly CLI 2.92.0 (run through `pnpm dlx`, telemetry off) using the rules in `api/redocly.yaml`, then checks the conventions: OpenAPI 3.1, the `/api/v1` server, every shared component present, and for each operation a lowerCamelCase operation ID, a valid permission and timeout class, its own `security` setting that matches whether it is public, the `X-Request-Id` header on the request and on every response, a 500 answer, 401 and 403 answers when it needs sign-in, and error answers that reuse the shared responses. It exits 1 when the contract breaks a rule and 2 when Node 24 or pnpm 12 is missing. `scripts/check.sh contract` runs it as the `contract:lint` suite, and CI runs it in the `contract` job.
- **API v1 resources**: `api/openapi.yaml` now specifies all 62 v1 operations, grouped as system (health, the public `GET /version`, and `GET /versions` with the dashboard build, API version, tested Traefik versions and each agent's version), sessions, users and roles, the caller's agent selection, agents (registration, bulk changes, import and export, health and host resources), logs (access and error records, one record with its sensitive details, exports and log files), metrics, geography, alerts and notifications, and settings. Every operation names its permission, how it checks agent access (`x-agent-authorization`) and its error answers, and every permission is declared with the roles that hold it. Agent tokens, passwords, webhook URLs and bot tokens are write-only, so no answer returns them. Readiness tells no configured agents apart from unreachable agents and a failed store (#216); totals and top lists carry an `otherRequests` count, so a total never depends on how many entries are shown (#188); IP lookups keep the whole IPv6 address and return null, not 0, for unknown places (#232); host resources answer with monitoring disabled instead of 403 (#183). The roles, the permission names and the public version operation are provisional.
- **API fixtures and their check**: `api/fixtures/` holds 230 example requests and answers, at least a successful call per operation and an unauthorized call per protected one, with synthetic data only. `api/tools/check-fixtures.sh` validates them against the contract, checks that every replaced v3 route in `api/legacy-routes.yaml` names an existing operation, and fails when a response schema could show a secret. `api/tools/lint.sh` now runs it, and also fails when a permission is not declared or an operation's agent check does not fit its path. The legacy route map names the v1 operation of every replaced route (44 of 45; the log stream's operation follows with the stream event schemas).
- **API stream events**: `api/openapi.yaml` defines `GET /agents/{agentId}/logs/stream`, a server-sent event stream of an agent's access log records. Its five events (`log`, `checkpoint`, `gap`, `end` and `error`) have JSON Schema 2020-12 files in `api/events/`, also exposed in the contract as `LogEvent`, `CheckpointEvent`, `GapEvent`, `EndEvent`, `StreamErrorEvent` and `LogRecord`. `log` and `checkpoint` frames carry a resume token as their event id (sent back as `Last-Event-ID` or as a query parameter), `seq` counts log events from 1 with no holes, a `gap` reports skipped records, `end` closes the stream on purpose, and every record field is present with `null` for unknown values, so 0 always means a measured zero. Refusals before the stream opens are JSON errors, including the new `agent_incompatible` code (502) for an agent too old to stream; a resume token that has expired gives an error event and a gap, then the stream goes on. `api/fixtures/stream/` holds 18 synthetic example responses, valid and invalid, listed in its README. `api/tools/validate` is a Go module whose tests check every fixture against the schemas (santhosh-tekuri/jsonschema 6.0.3, with ECMAScript pattern rules from dlclark/regexp2), the stream rules the schemas cannot express, frame decoding at every split point, and that the shared definitions in the event schemas still equal the contract's. `scripts/check.sh contract` and the CI contract job run it as `contract:events`, and the CI go job now covers the module too (its coverage report name drops the slashes of a nested module path, and the static build step skips a module without commands). The operation uses the shared `Id` schema and `AgentIdPath` parameter for the agent, `api/fixtures/streamAgentLogs/` holds the answers it gives before a stream opens, the fixture check accepts `agent_incompatible` as a 502 code, and the legacy route map now names `streamAgentLogs` for the v3 stream route, so all 45 replaced routes are mapped.
- **v3 baseline metrics**: `tests/baseline/metrics/collect.sh` records the numbers later changes are compared against: the environment (commit, Go, Node and pnpm versions, CPU, RAM, filesystem and Docker engine), Go module and dashboard package counts, passed, failed and skipped tests per suite, the agent and the five CLI binaries built with `-trimpath -ldflags="-s -w"`, every file of the dashboard build raw, gzip and brotli, both image sizes, cold `pnpm install` and `docker build --no-cache` times (three runs, median), Go benchmarks (`-count=5`, readable by `benchstat`), and a 20-minute runtime run with two agents and one dashboard, each limited to 0.5 CPU and 512 MiB, on an internal Docker network with no internet, while `append-logs.py` appends 50 synthetic lines a second to each agent: CPU and memory every 5 seconds and p50, p95 and p99 latency of the dashboard's log proxy and the agent's status route. `collect.sh --check` fails unless every metric file is present; a section that cannot run on a host leaves a note saying why, and `--check --allow-deferred` accepts those notes. Everything it creates in Docker carries the label `tld-v4-test`; the run's containers and network are removed at the end, and the images it builds are kept for later runtime runs.
- **CLI baseline tests**: The CLI now has characterization tests that record how v3 behaves, so later changes show exactly what they alter. Golden files in `cli/internal/model/testdata/golden/` hold the dashboard, access log and error log views at 80x24, 120x40 and 200x50, the start-up screen, the screen after the agent refuses the token, and the cards the views do not use yet; `go test ./internal/model -update` rewrites them. `cli/internal/testagent` is a local test agent built on `httptest` that serves synthetic fixtures (`cli/internal/logs/testdata/`, documentation IP ranges and `example.test` hosts only), records each request and can answer 401. The tests cover quitting with `q` and Ctrl+C, every navigation key including the bounds of empty lists, `r` and `d`, the request paths, line counts and bearer header the CLI sends, and polling after a revoked token. Two tests record v3 defects on purpose and will be flipped when they are fixed: `--demo` still calls the agent, and `--file` is never read. The demo log generator can now be given its own random source and clock (`GenerateDemoLogsWith`) so its output can be repeated; `GenerateDemoLogs` behaves as before.
- **Dependency updates (Renovate)**: `renovate.json` configures Renovate to open dependency update pull requests into `dev-dashboard` only, with `chore(deps):` titles, on Monday mornings (UTC), one open at a time. Updates are grouped per ecosystem: Go modules (with `go mod tidy`), pnpm dependencies (all three pnpm projects and their lockfiles), GitHub Actions pinned to commit SHAs, the workflow lint tools pinned by hash, and container images pinned by digest, including the fixed `busybox` image in the Helm chart templates. Each new stable Traefik release gets a pull request of its own as soon as it is published, without waiting for another open update. Major updates, the Go toolchain, Node and pnpm wait for approval on the dependency dashboard, because each one moves a security floor, and Node stays on 24. Our own images are left alone, and nothing merges automatically. Renovate only acts once the Renovate GitHub app is installed on the repository. `node --test scripts/ci/renovate-scope.test.mjs` lists every dependency source in the tree and fails when one is neither covered by a Renovate group nor listed as ignored with its reason, when a `traefik:` image reference lacks a version tag and digest, or when the update policy changes; CI runs it with the other script tests.
- **Pull request policy**: A new Policy workflow (`.github/workflows/policy.yml`) runs on every pull request into `dev-dashboard` or `main` and on every push to them, and again when a pull request title is edited. `pr-title` checks the title against the commit format in `scripts/commit-format.mjs` (the hook's `type(scope)!: description`; a scope outside the contributor list passes with a warning; `Revert` titles pass). `attribution` checks each new commit with `scripts/ci/attribution.sh`: its author and committer must be `hhftechnology` or `HHF Technology` with `discourse@hhf.technology` (GitHub's own `noreply@github.com` is accepted as committer, for merges made on github.com), and its message may hold no co-author trailer and no line that credits a generator; the pull request title is held to the same text rules, and the description is checked with a warning only. Only commits new to the pull request or push are checked, so earlier history is left as it is. Words to reject can be added through the repository variable `ATTRIBUTION_WORDS` (one regular expression per line). `promotion-source` fails a pull request into `main` that does not come from `dev-dashboard` in this repository (`scripts/ci/promotion-source.sh`). No job reads a secret, keeps the checkout's token or asks for write access, and the title and description reach the scripts only through the environment.
- **Workflow write check**: `node scripts/ci/workflow-policy.mjs` checks every workflow file: each action is pinned to a commit SHA with a version comment (the owner's shared `hhftechnology/.github` workflows excepted), no `pull_request_target` or `workflow_run` trigger, no `git push`, `git tag` or writing `gh api` call outside the release jobs, `contents: write` and `packages: write` only in the publishing jobs it lists, and no secret in a workflow that a pull request starts. Its tests in `scripts/ci/workflow-policy.test.mjs`, with those of the title format and the policy scripts, run in the `scripts` job of the Checks workflow.
- **Branch and tag rulesets**: `.github/rulesets/` holds three rulesets for the repository owner to apply; nothing applies them automatically. `dev-dashboard` and `main` can then change only through pull requests and can be neither deleted nor force-pushed, with nobody on a bypass list and no approving review required. `dev-dashboard` takes squash merges only and needs its checks to pass on an up-to-date branch; `main` takes merge commits only, needs `promotion-source` (so a pull request into `main` must come from `dev-dashboard`) and does not require an up-to-date branch, because that would block every release after the first. Both require `checks / guard`, each `checks / go` and `checks / images` run, `checks / web`, `checks / contract`, `checks / gate` and `attribution`, and `dev-dashboard` also `pr-title`, each tied to the GitHub Actions app so a status posted from anywhere else cannot satisfy it. Release tags `v*` cannot be deleted or moved, while creating them stays open for the release job. `scripts/ci/apply-rulesets.sh` shows what it would change, applies the rulesets with `--apply` (creating each or updating the one with the same name), compares the live rulesets with the files with `--readback`, and checks the required names against the check runs of a pull request with `--check-names <number>`. `node --test scripts/ci/rulesets.test.mjs` checks the rulesets and that every required check name is both one GitHub showed on a real pull request (`scripts/ci/testdata/check-names.json`) and one the workflows still produce, so a renamed or removed job or a new matrix entry fails the build. `.github/rulesets/README.md` lists the owner's steps for the rulesets, the repository settings, the `dev-candidates` and `release` environments and the `RELEASE_ALLOW_MAJOR` variable, and how to roll back.
- **Generated API bindings**: The Go server types and handlers and the web client's TypeScript types are now generated from `api/openapi.yaml`, so they cannot drift from the contract. The new `server/` Go module (Go 1.27.5) generates `server/internal/httpapi/gen/api.gen.go` with oapi-codegen 2.9.0 (models, a strict handler interface and a standard-library `net/http` router), pinned as a Go tool in `server/go.mod` and configured in `api/codegen.yaml`. Values the contract marks nullable become `nullable.Nullable` (from `github.com/oapi-codegen/nullable` 1.2.0), so an unknown value stays `null` and a measured zero stays `0`, and timestamps use `server/internal/apitime`, which writes the contract's UTC form with exactly three fractional digits so a value survives a round trip unchanged. The web types are generated into `dashboard/src/api/schema.d.ts` by openapi-typescript 7.13.0 (`pnpm run generate:api`). Run `cd server && go generate ./internal/httpapi/...` to regenerate the Go side. A test on each side reads every fixture in `api/fixtures/`, checks that its operation and status exist in the generated code, decodes it into the generated type without losing a field (the Go test refuses unknown fields and writes the answer back through the generated response), and checks that `null` and `0` stay apart. `api/legacy-types-map.md` maps each export of the old hand-written client files to the generated type or operation that replaces it, or says why it is retired. The pages still use the old files; they move to the generated types when they are rebuilt.
- **API drift check**: `scripts/check-contract.sh` regenerates the Go and TypeScript bindings and fails when they differ from what is committed, naming the commands that fix it. It runs in `scripts/check.sh contract` and in the `contract` job of the Checks workflow, which now installs the dashboard's packages for it, and it is no longer listed in `scripts/check-pending.txt`. The `go` job also checks the new `server` module, and the rulesets in `.github/rulesets/` and `scripts/ci/testdata/check-names.json` require `checks / go (server)`. The `deps` job checks the `server` module's licenses too; `github.com/oapi-codegen/nullable` is listed in `scripts/ci/security-exceptions.json` until 2027-01-31 because its license file is the short Apache-2.0 notice, which go-licenses reports as unknown.
- **API contract artifact and compatibility gate**: `scripts/build-contract.sh OUT_DIR` packs the contract into `tld-api-<version>.tar.gz` with a `.sha256` file beside it: `openapi.yaml`, the generated TypeScript types, the event schemas and fixtures, a `CONTRACT-VERSION` file (API version and source commit) and `SHA256SUMS` for every file inside. Two builds from the same commit give identical bytes. CI builds it on every run and keeps it as the `api-contract` artifact for 30 days, and `api/README.md` explains how a client pins a version and checks both checksums. `api/tools/compat.sh` compares the contract with the newest stable v4 release tag, or before the first one with the merge base of `dev-dashboard`, using oasdiff 1.46.0 (built from source in CI) and fails on a breaking change. Until v4.0.0 a breaking change passes only when the pull request description has a line `api-breaking: <reason>`; after it, a breaking change always fails. `api/tools/check-route-map.sh` fails when a v3 route that the legacy map replaces does not end in an operation of the contract with the same method and path, when a retired route has no reason or decision, or when a kept route has no reason. `scripts/check.sh contract` and the `contract` CI job now run these, the legacy route checker and `scripts/tests/contract-artifact.test.sh` (23 checks).

- **Traefik log fixtures**: `agent/pkg/logs/testdata/traefik/v3.8.2/` holds access and error log fixtures for Traefik v3.8.2, the latest stable release, and only for that one release. 22 hand-written edge cases cover JSON, common and generic common log lines: status 0, missing origin fields, durations, IPv6 and IPv4-mapped clients, forwarded-for lists, escaped quotes, `-` fields, bad timestamps, out-of-range statuses, redacted headers, CRLF endings, invalid UTF-8, a line cut off without a newline, a gzip-rotated file and lines of 8191, 8192, 8193 and 65536 bytes, plus a 1 MiB line built at test time. Every address in them is from the documentation ranges. `manifest.json` records a hash of the Compose file that pins the images by digest, a hash of the Traefik configs and the checksum and line count of every file, and the tests fail when a file changes without the manifest. `characterization.json` records what today's parser returns for every line, and `known-gaps.json` lists 13 kinds of wrong result that the parser rewrite is expected to fix; each listed case must still show its gap until that fix removes it. A test also checks that every field the log record schema allows to be empty has a fixture without it and one with it at zero. `testdata/traefik/gen.sh` writes the real Traefik lines (JSON with headers kept, redacted and dropped, common, generic common, error logs, a rename-and-reopen rotation and its gzip) from a disposable Traefik in Docker, pinned in `compose.fixtures.yml`; those real lines are not committed yet. Rewrite the recorded results after a reviewed parser change with `go test -run TestFixture ./pkg/logs/ -args -update`.
- **Fuzzing from fixtures**: The log parser fuzz target now starts from every committed fixture line as well as its own examples.
- **Go dashboard server skeleton**: `server/cmd/dashboard` starts the v4 Go server. It reads its settings from the environment, with `DASHBOARD_*` names first and the v3 names (`PORT`, `DATA_DIR`, `BASE_PATH`, `SHOW_DEMO_PAGE` and the rest) as fallbacks, and stops with an error that names the setting when a value is out of range instead of clamping it. New settings are `DASHBOARD_LISTEN_ADDR`, `DASHBOARD_DATA_DIR`, `DASHBOARD_LOG_LEVEL`, `DASHBOARD_SHUTDOWN_TIMEOUT` and `DASHBOARD_MAX_REQUEST_BODY_BYTES`. It writes JSON logs with credentials redacted and no query strings, gives every response an `X-Request-Id` (a valid incoming one is kept), answers `GET /api/v1/health/live` and `GET /api/v1/health/ready` (503 when a required check fails), answers every other v1 operation with a typed `501 not_implemented` and unknown API paths with a typed 404 or 405, turns handler panics into a typed 500, refuses request bodies over the limit with `413`, and on SIGINT or SIGTERM drains in-flight requests within the shutdown timeout. `server/README.md` lists every setting and what happened to each v3 server setting. `DASHBOARD_DENSITY` and `UI_DENSITY` are no longer read and log a warning when set.

### Changed

- **Test scripts and pipefail**: `scripts/tests/frozen-builds.test.sh` and `scripts/tests/pnpm-migration.test.sh` pass text to `grep -q` and `grep -m` directly instead of through a pipe. Under `set -o pipefail` a pipe into a `grep` that stops early could make a match read as a miss. Their results are otherwise unchanged.
- **Dashboard image**: The dashboard image builds with pnpm in place of npm. It no longer copies the removed `package-lock.json`, so the image build works again. pnpm 12.29.0 comes from the release binary on the npm registry, checked against its SHA-256 checksum (one download for amd64, one for arm64), and is not part of the final image. Every install runs with `--frozen-lockfile`. The server's runtime dependencies (`better-sqlite3` 11.10.0, `express` 4.22.1, `http-proxy-middleware` 3.0.5 and `maxmind` 5.0.5) are installed from their own project in `dashboard/runtime/`, with their own `pnpm-lock.yaml` resolved from the main lock, so the image carries only the server's packages and not the client's. `better-sqlite3` publishes no prebuilt module for Node 24 on Alpine, so the stage that installs the runtime packages compiles it from source with the compiler packages from Alpine 3.25, the `node-gyp` and Node headers already in the Node image, and no download from GitHub; the build fails if the compiled module does not load. The client and server build stage installs without running install scripts, since it needs no compiled module. The base image moves from `node:20-alpine` to Node 24.24.0 on Alpine 3.25. The build needs BuildKit (Docker 25 or later). The tracked `dashboard/dist-server` folder is no longer sent to the image build, which builds the server itself.
- **Agent image**: The agent image downloads and verifies its Go modules (`go mod download` and `go mod verify`) in place of running `go mod tidy`, which could rewrite `go.mod` and `go.sum` during the build, and builds with `-trimpath -mod=readonly`. The runtime stage uses `alpine:3.25` pinned by digest in place of `alpine:latest`.
- **Agent build context**: A new `agent/.dockerignore` lists what the agent image build may read (`cmd/`, `internal/`, `pkg/`, `go.mod` and `go.sum`) and leaves everything else out, including `data/` and its runtime databases. Inside those folders it also leaves out hidden files and folders, Markdown files, `skills` folders and runtime databases. Before this the agent had no `.dockerignore`, so every file in `agent/`, untracked local files included, was sent to the image build.
- **Dashboard build context**: `dashboard/.dockerignore` now lists what the dashboard image build may read (the package manifests and locks of `dashboard/` and `dashboard/runtime/`, the Vite and TypeScript configuration, `index.html`, `src/`, `public/`, `server/` and `docker-entrypoint.sh`) in place of listing what to leave out. Inside those folders it leaves out `node_modules`, hidden files and folders, Markdown files, `skills` folders and runtime databases. Before this, untracked notes or tool folders inside `src/` reached the image build.
- **Dashboard package contents**: `dashboard/package.json` lists `dist` and `dist-server` under `files`, so `pnpm pack` takes only the built client and server (plus `package.json` and the README, which pnpm always adds) and no source or local files. The package stays private and is not published.
- **`agent/Makefile`**: The `build-dashboard` target installs and builds the dashboard with pnpm (`pnpm install --frozen-lockfile` and `pnpm run build`) in place of `npm run build`.
- **npm and yarn refused in the dashboard**: `dashboard/package.json` and `dashboard/runtime/package.json` declare pnpm 12.29.0 under `devEngines.packageManager` with `onFail: "error"`, so `npm install` and `yarn install` there stop with an error, and so does a different pnpm version.
- **Dashboard README**: The development steps use Node 24 and pnpm 12.29.0 (`pnpm install --frozen-lockfile`, `pnpm run dev`, `pnpm run build`, `pnpm start`). The server's "Dashboard not built" message names `pnpm run build`.
- **Changelog location**: The release history that lived in `docs/content/docs/changelog.mdx` now lives in this `CHANGELOG.md` at the repository root, converted from MDX to plain Markdown. Entries below this section are carried over unchanged apart from that conversion; releases v2.5.0 to v3.1.1 were not recorded in the old docs changelog.
- **Release notes**: The GitHub release body is this changelog's section for the version, followed by the image names, the CLI binaries and the merged pull requests. It no longer links to the docs site's changelog page.
- **README**: The Documentation section now points to the guides kept in the repository (the main README, `QUICK_START_GUIDE.md`, the agent, dashboard and CLI READMEs and this changelog). The documentation site links and the `cd docs && npm install && npm run dev` instructions were removed.
- **Repository checks**: CI checks this changelog's format, the release numbering, that no assistant files or attribution are in the tree, that the commits of a pull request carry no co-author trailers, and that no compiled binaries are committed.
- **Workflow actions**: The workflows pin every action to the commit of the release named beside it, use the current major version of each, and give the GitHub token only the access each job needs.
- **Checks workflow**: The Tests workflow is now the Checks workflow (`.github/workflows/test.yml` moved to `.github/workflows/checks.yml`), with the Go, dashboard, chart and image jobs it had then (they have since changed; see Checks pipeline). Every checkout sets `persist-credentials: false`, so no job keeps the GitHub token in the checkout, and the image job sets `push: false` explicitly. The Go jobs also run `go mod verify`, run the tests with `-count=1` so results are never taken from the test cache, build every package with `-trimpath`, and check the golangci-lint binary they build with `govulncheck -mode=binary`. The dashboard job caches the pnpm store under a key made of the lockfile hash and the Node and pnpm versions, in place of the cache `actions/setup-node` kept on the lockfile alone, and reports component and end-to-end tests as not set up yet (they now pass with a warning while they are listed as pending; see Pending suites). The Checks workflow is now called by the Check and build workflow (see Checks pipeline), which cancels the checks still running for a pull request or for `dev-dashboard` when a newer commit arrives, and never cancels a run on `main`. Pushes to other `dev-*` branches no longer start the checks, and the checks can no longer be started by hand: open a pull request instead.
- **Checks on the exact commit**: Every job checks out the commit that started the run (`github.sha`), passed down as the `revision` input. On a push that is the pushed commit; on a pull request it is GitHub's merge of the pull request into its target branch, as before.
- **Pipe failures fail the checks**: Every step in the Checks workflow runs under bash with `-e` and `-o pipefail`, so a command that fails inside a pipe fails the step.
- **shellcheck pinned**: The `scripts` job checks `scripts/`, `scripts/ci/`, `scripts/tests/` and `.github/scripts/` with shellcheck 0.12.0 (warnings and errors), installed from PyPI (`shellcheck-py` 0.12.0.1) with SHA-256 hashes in `.github/workflow-lint-requirements.txt`, in place of whatever version the runner image carries.
- **Go checks**: The Go job runs once per module (`go (agent)` and `go (cli)`), sets up Go from the module's own `go.mod` and fails if the module or the running Go is below 1.27.5. It also runs `go mod download` and `go mod tidy -diff`, runs the tests with `-shuffle=on`, builds a static binary of every command under `cmd/`, fuzzes each fuzz target in `agent/pkg/logs` for 30 seconds, and cross-builds the CLI for its eleven release targets without keeping the binaries. Lint findings in a pull request are compared with its target branch, and on a push with the commit before the push (with `main` when there is none), so only findings a change adds fail. Coverage is uploaded as `go-coverage-<module>`.
- **Image checks on every platform**: The image job builds the agent for `linux/amd64`, `linux/arm64` and `linux/arm/v7` and the dashboard for `linux/amd64` and `linux/arm64` (through QEMU), writes each to an OCI archive on the runner and pushes nothing. The amd64 image is then loaded and started as before. Build layers are cached per image in the Actions cache.
- **Chart and Compose checks**: The deploy job validates `docker-compose.yml` with `docker compose config`, lints the chart with `helm lint --strict`, renders it with its defaults and with a test namespace and persistence and ingress turned off, and builds the kustomization. helm is built from source (see Helm built from source) in place of `azure/setup-helm`.
- **Check names**: The checks report as `checks / guard`, `checks / scripts`, `checks / go (agent)`, `checks / go (cli)`, `checks / web`, `checks / deploy`, `checks / images (agent)`, `checks / images (dashboard)`, `checks / contract`, `checks / hygiene` and `checks / gate`, under the Check and build workflow. The old names (`Paths and commit messages`, `Workflow lint and policy`, `Go (agent)`, `Go (cli)`, `Dashboard`, `Helm chart and Kubernetes manifests`, `Image (agent)`, `Image (dashboard)`, `Repository hygiene`) are gone.
- **Dashboard image platforms**: The publishing workflow builds the dashboard image for `linux/amd64` and `linux/arm64` only, because Node 24 publishes no `linux/arm/v7` image. The agent image is still built for `linux/amd64`, `linux/arm64` and `linux/arm/v7`.
- **Image publishing**: Images are published only after the amd64 build of each has started and answered, and on a version tag only when `dashboard/package.json` carries that version.
- **Branch images**: Branch builds publish images tagged with the branch name, the commit and the date; `latest` comes only from `main`. The README's image sizes are updated only from `main`.
- **`DASHBOARD_MAX_LOGS_DISPLAY`**: Now sets how many recent logs the dashboard's cards are computed from, in place of a fixed 1000, and how many lines each later log request asks the agent for, without the former cap of 20000.
- **Geography loading indicator**: Appears only when a lookup takes longer than half a second, so it no longer flickers on quick lookups.
- **`.gitignore`**: Also ignores runtime databases (`*.db`, `*.db-wal`, `*.db-shm`, `*.sqlite*`), every `.env` and `.env.*` file except `.env.example`, and keys, certificates and keystores (the same endings and SSH key names), in line with the path guard.
- **Line endings for scripts**: A new `.gitattributes` keeps the guard and hook scripts on LF line endings in every checkout, so bash can run them from a checkout made on Windows.
- **Dashboard package manager**: The dashboard installs with pnpm 12.29.0, pinned in the `packageManager` field of `dashboard/package.json`, in place of npm. `dashboard/pnpm-lock.yaml` was imported from the npm lockfile and resolves the same 778 packages at the same versions, apart from esbuild (see Security), whose 0.28 release adds 3 platform packages (781 in all). pnpm settings live in the new `dashboard/pnpm-workspace.yaml`: the `glob` override moved there from `package.json`, and install scripts run only for `better-sqlite3` (the native SQLite module) and `esbuild`; `msw`'s script is turned off, since it only copies a service worker this project does not use. The `build` script calls `pnpm run`, `test:unit` runs the unit tests (`test` still works and runs it), and `engines` asks for Node 24 (the npm entry is gone). Node 26 is not supported yet: the pinned `better-sqlite3` 11 does not compile against it. No dependency range in `package.json` changed.
- **Dashboard CI job**: Installs with `pnpm install --frozen-lockfile` on Node 24.24.0 (was `npm ci` on Node 20), takes the pnpm version from `dashboard/package.json`, caches the pnpm store keyed on `dashboard/pnpm-lock.yaml`, runs the unit tests with `pnpm run test:unit`, and fails if an npm or yarn lockfile or an npm call comes back.
- **Dashboard browser targets**: The production build targets Safari 14.1 in place of Safari 14.0; the other targets (`es2020`, Edge 88, Firefox 78, Chrome 87) are Vite 5's defaults, unchanged. esbuild 0.28 treats Safari 14.0's destructuring support as broken and stops the build rather than rewrite it. The built bundle differs from the previous one by about 240 bytes in 1.8 MB.
- **Dashboard toolchain**: React and React DOM are pinned to 19.3.1, `@types/react` to 19.3.4, `@types/react-dom` to 19.3.0, TypeScript to 5.9.3 (TypeScript 6 and 7 are not yet supported by `typescript-eslint` and `openapi-typescript`), `eslint-plugin-react-hooks` to 6.1.1 and `eslint-plugin-react-refresh` to 0.5.8, all as exact versions. The client's TypeScript settings moved to `dashboard/tsconfig.app.json`; `tsconfig.json` now only references it and `tsconfig.node.json` (the Vite config), and `pnpm run type-check` checks both with `tsc -b`. The server keeps its own `type-check:server`. `@api/` resolves to the types generated from the v1 API contract (`src/api/`). The development server now uses Vite's default port 5173, stays bound to localhost, and passes `/api` to `http://127.0.0.1:3000`, the dashboard server's port, in place of the agent's port 5000; `VITE_DEV_API_TARGET` changes the target. Workers are built as ES modules, and a test builds a `?worker&url` import under `/` and `/tld/` and checks that the worker file is emitted and its URL carries the base path. Production builds under `/` and `/tld/` produce the same asset set as before; the total size grows by 0.6% and the build takes about 8 seconds in place of 12.6.

### Removed

- **README image size commits**: The build no longer commits image sizes to the README on `main` (the `readme-image-sizes` job). It pushed to `main` as a bot with a message outside the commit format, which branch rules will refuse; the size markers in the README stay until the README is rewritten.
- **Documentation site (`docs/`)**: Removed the Fumadocs/Next.js documentation site from the repository. The project no longer builds or maintains a separate docs site. This removes the `docs/` app (pages, MDX content, search API, Open Graph images, sitemap and robots routes) and its separate `package.json` and `package-lock.json`, which also drops the Next.js and Fumadocs dependency tree that only the docs site used.
- **v1 to v2 migration guide (`docs/MigrationV1toV2.md`)**: Removed with the docs folder. The guide is still available in the `v3.1.1` tag and earlier release tags.
- **Committed CLI binary**: The compiled CLI is no longer kept in the repository; release binaries come from the release build.
- **Sample Compose file in release notes**: Release notes no longer carry a sample Compose file with a placeholder token.
- **`dashboard/package-lock.json`**: Replaced by `dashboard/pnpm-lock.yaml`. npm is no longer used to install or run the dashboard.
- **`dashboard/package.runtime.json`**: Moved to `dashboard/runtime/package.json`, which has its own lock.

### Fixed

- **README forum badge**: The forum badge sat inside the "Start Services" command block, where it showed as text among the commands. It now sits with the other badges at the top.
- **Agent version**: The agent no longer reports version 2.0.0 whatever release it is.
- **CLI version stamp**: The version now reaches the CLI binary; the release build set it on a variable that did not exist.
- **Lint and formatting**: The dashboard passes its own lint rules, and the Go sources of the agent and the CLI are `gofmt` output.
- **Pipe races in the check scripts**: `scripts/tests/frozen-builds.test.sh`, `scripts/tests/pnpm-migration.test.sh`, `.github/scripts/check-changelog.sh` and `.github/scripts/check-image.sh` no longer pipe into `grep -q` under `pipefail`. When `grep -q` found a match and exited early, the command feeding it could fail on the closed pipe and turn the match into a miss; in the frozen-builds check, a Dockerfile that runs `go mod tidy` could be reported as not running it. They now give `grep` its input as a here-string or a process substitution.
- **helm version check**: `scripts/ci/install-helm.sh` fails if the helm it built does not report the version it was asked to build.

### Security

- **Go 1.27.5 for the agent and the CLI**: Both Go modules now declare `go 1.27.5` (the agent declared 1.23.0 and the CLI 1.23), matching the `GO_VERSION` the workflows already build with. Go 1.27.5 carries the standard library fixes for GO-2026-7037, GO-2026-7038, GO-2026-7039, GO-2026-7049, GO-2026-7051 and GO-2026-7052 in `net/http`, HTTP/2, `httputil`, `mime/multipart` and `encoding/json`, and a module that declares it can no longer be built with an older toolchain. No dependency version changed: the `require` blocks and `go.sum` files are as they were.
- **Agent builder image**: The agent's Dockerfile builds with `golang:1.27.5-alpine` pinned to the image index digest `sha256:5f45016684b61f62471a0fb44e9f5db16a4583df2cd2897c8e601123415c124d` (in place of the moving `golang:1.23-alpine` tag), so every build uses the same Go 1.27.5 compiler for amd64, arm64 and arm. The runtime stage and the rest of the Dockerfile are unchanged.
- **Pinned base images**: Every base image the dashboard and agent images build from is pinned by its image index digest: `node:24.24.0-alpine3.25@sha256:deb5d6677935319519001805859a80efb24b45a7e9e291f574809f3b938eba6f` and `alpine:3.25@sha256:deacde40308b959536d03736c06b3d40e090189155a25fe244ec5c606cf9dc2e`, beside the `golang` builder pinned earlier. The packages the images add with `apk` are not pinned yet.
- **esbuild 0.28.2 for the dashboard build**: The dashboard's lock resolved esbuild 0.21.5 through Vite 5, which is affected by GHSA-67mh-4wv8-2f99 (the dev server answers cross-origin requests). An override in `dashboard/pnpm-workspace.yaml` now requires esbuild 0.28.1 or a later 0.28 release (0.28.2 is locked), which also clears GHSA-g7r4-m6w7-qqqr. A second override keeps `launch-editor` at 2.14.2 or a later 2.x release should it come back into the tree; nothing depends on it today. Vite stays on 5.4.21 and Vitest on 2.1.9, so their own advisories remain until the move to Vite 8 and Vitest 5: until then, do not run the Vite dev server, `vite preview` or the Vitest UI against this lockfile.
- **Vite 8 for the dashboard**: The dashboard builds with Vite 8.4.4 (from 5.4.21), `@vitejs/plugin-react` 6.3.1 (from 4.7.0) and Vitest 5.1.2 (from 2.1.9), so no dashboard tool resolves below the security floors any more. Vite 5 and Vitest 2 were affected by dev server advisories that the 5.x line does not fix. Vite 8 bundles with Rolldown and no longer installs esbuild or launch-editor; the overrides that keep them at 0.28.1 and 2.14.2 stay in `dashboard/pnpm-workspace.yaml` in case a dependency brings them back. The development tools' transitive packages were refreshed within their ranges (brace-expansion, js-yaml, fast-uri, browserslist, cross-spawn, `@modelcontextprotocol/sdk`, hono, ip-address and caniuse-lite). Together this clears 37 audit findings and both floor findings, and `scripts/ci/security-exceptions.json` drops those 39 exceptions and keeps zod 3.25.76, which only the `shadcn` CLI still needs, until the legacy components are replaced. `src/toolchain-floor.test.ts` fails when vite, `@vitejs/plugin-react`, esbuild or launch-editor resolve below their floors, when React and React DOM differ, or when the toolchain is not pinned to exact versions.

### Migration

- **Building the dashboard from source**: Install pnpm 12.29.0 (or let Corepack read `packageManager`) and Node 24, then run `pnpm install --frozen-lockfile` and `pnpm run build` in `dashboard/`. `npm install` there no longer uses a lockfile and is not supported.

### Notes

- No application code, container image, Helm chart, Kubernetes manifest or CI build path depended on `docs/`, so the agent, dashboard and CLI builds are unaffected. The CI workflow never built or deployed the docs site.
- If the site at `traefik-log-dashboard.hhf.technology` is hosted outside this repository (for example a Pages project that builds from `docs/`), that deployment needs to be switched off or redirected separately.
- The six runtime database files under `agent/data/` are still tracked, so `scripts/guard-paths.sh --tree HEAD` lists them until they are removed from the repository. Until then, they can be listed in `.git/info/local-guard-allow` to let `--tree` pass; staged changes to them are rejected either way.
- The dashboard image builds again with pnpm. Node 24 images are published for amd64 and arm64 only, so the dashboard image is no longer published for `linux/arm/v7`; a 32-bit Arm host can keep running the last 3.x dashboard image, or run the agent (still published for `linux/arm/v7`) beside a dashboard on another host. The agent image is not affected.
- The packages the images add with `apk` are not pinned to versions yet: Alpine removes older package versions from its mirrors, so a pinned version stops building once it is replaced. Pinning them, or building them into a digest-pinned base, is left to the release pipeline rework.
- A branch ruleset or branch protection that requires checks by name has to be changed to the new names (see Check names); `checks / gate` alone covers every job. No branch currently requires a check.
- Component tests, end-to-end tests and the API contract checks run as soon as the dashboard's `test:components` and `test:e2e` scripts and `scripts/check-contract.sh` exist; until then the build passes with a warning for each.
- The publishing workflow (`build-and-publish.yml`) is unchanged: it still publishes on pushes to `dev-dashboard`, so merges into `dev-dashboard` still need `[skip ci]` in the merge commit to avoid publishing, and its job that commits README image sizes to `main` still runs. Both are left to the next release pipeline changes, as is the forum sync workflow, which passes repository secrets to shared workflows pinned to a branch on events anyone can start.
- The Node 24 base image is about 37 MB larger than the Node 20 one, so the amd64 dashboard image grows from about 227 MB to about 275 MB. The dashboard's own layers stay about the same size.

[Unreleased]: https://github.com/hhftechnology/traefik-log-dashboard/compare/v3.1.1...HEAD

<!-- carried-over-history: everything below was moved from the old documentation changelog and keeps its original layout; the changelog check does not apply to it. New releases go above this line. -->

---

Releases v2.5.0 to v3.1.1 are listed on the [releases page](https://github.com/hhftechnology/traefik-log-dashboard/releases).

## v2.4.1 (2026-01)

### Bug Fixes

- **Dark Mode**: Fixed various dark mode styling issues across components
- **UI Polish**: Various bug fixes for cards, charts, and dashboard layout
- **Issue**
- Fix #166: SHOW_DEMO_PAGE env var - sidebar now respects NEXT_PUBLIC_SHOW_DEMO_PAGE=false
- Fix #165: Health check rate limiting - only check selected agent status on mount, not all agents
- Fix #163: Rate limit too restrictive - increased limit to 500/min and exclude internal API routes
- Fix #159: MAX_LOGS_DISPLAY not working - use NEXT_PUBLIC_MAX_LOGS_DISPLAY env var for log limits
- Disable auto-refresh in agent health dashboard by default to prevent excessive API requests

### Improvements

- Enhanced map transitions between globe and flat map views
- Improved responsive design for dashboard components

---

## v2.4.0 (2026-01)

### Bug Fixes

- **Dark Mode**: Fixed various dark mode styling issues across components
- **Sidebar**: Improved navigation and renamed menu items for clarity
- **Interactive Map**: Fixed D3.js map rendering and geolocation display issues
- **UI Polish**: Various bug fixes for cards, charts, and dashboard layout

### Improvements

- Enhanced map transitions between globe and flat map views
- Improved responsive design for dashboard components
- Better error handling in geolocation lookups

---

## v2.3.0 (2025-12-30)

### Architecture Changes

- **GeoIP moved to Dashboard**: Geographic IP lookup now handled entirely by the dashboard using `geolite2-redist` npm package. No configuration required - databases are auto-downloaded.
- **Agent simplified**: Removed GeoIP configuration from agent. Agent now focuses solely on log parsing and system monitoring.

### Performance Improvements

- **Dashboard rendering**: Added React.memo to card components (StatCard, TopRoutesCard, BackendsCard, TimelineCard, StatusCodeDistributionCard, TopServicesCard, RoutersCard)
- **Dynamic imports**: Heavy components (TimelineCard, StatusCodeDistributionCard, UserAgentsCard, RecentLogsTable, InteractiveGeoMap) now lazy-loaded with skeleton states
- **Bundle size reduced**: Dashboard First Load JS reduced from 301 kB to 168 kB (44% reduction)
- **Agent log parsing**: Fixed O(n^2) tail operation, replaced with O(n) reverse-then-flip approach
- **Agent sorting**: Replaced bubble sort with sort.Strings (O(n log n))
- **Agent memory**: Added slice pre-allocation throughout log parsing code
- **Metrics deduplication**: Fixed timestamp causing redundant API calls

### Documentation

- Updated all documentation to reflect GeoIP architecture change
- Removed outdated GeoIP configuration from agent docs
- Simplified quickstart guide
- Cleaned up redundant files (REFACTORING_*.md, docs/archive/*)

### Breaking Changes

- Agent no longer supports GeoIP environment variables (`TRAEFIK_LOG_DASHBOARD_GEOIP_*`)
- GeoIP volume mount no longer needed on agent containers

---

## v2.3.0 (2025-12-14)

> **Major Release:** This release includes critical security patches and significant feature improvements.

### Security

- CVE-2025-55182 Fix: Updated to Next.js 15.1.9

### Features

- Interactive Globe: 3D globe visualization with smooth transitions to geographic maps
- Globe-to-Map Transform: Seamless animated transitions between 3D and 2D views
- Enhanced Agent Health: Real-time status tracking with visual health indicators
- Background Schedulers: Server-side alert processing via Next.js instrumentation
- Advanced Filtering: Include/exclude modes for precise log filtering
- Geographic Filtering: Filter by country and city fields
- Custom Filter Editing: Edit existing filters without recreating them
- Exclude Unknown: Option to hide logs with "Unknown" router/service

### Improvements

- Log Parsing: Optimized parser with better error handling
- Memory Management: Reduced memory usage in agent and dashboard
- GeoIP Lookups: Faster geolocation with improved caching
- Agent Context: Better state management and parallel fetching
- Private IP Handling: Special treatment for 11.x.x.x and other private ranges

### Bug Fixes

- Fixed Discord notifications not sending when dashboard is closed
- Fixed IP filter behavior (include mode now works correctly)
- Fixed GeoIP incorrectly identifying 11.0.0.0/8 as US
- Fixed agent health status stuck on "checking"
- Fixed date handling in alert stats
- Fixed location API status endpoint

### Technical Changes

- Updated to Next.js 15.1.9
- Updated React to 19.2.0
- Improved middleware architecture
- Added global error handling
- Enhanced instrumentation

---

## v2.2.3 (2025-12-12)

### Security

- CVE-2025-55182 security patches
- Updated dependencies

---

## v2.2.2 (2025-12-11)

### Features

- Discord alert bug fixes
- UI improvements for agent management

---

## v2.2.1 (2025-12-10)

### Bug Fixes

- Fixed alert processing issues
- UI refinements

---

## v2.2.0 (2025-12)

### Features

- Daily Summary Alerts: Scheduled daily reports
- Alert Statistics: View alert trigger history
- Test Notifications: Verify webhook configuration
- Historical Data: Long-term metrics storage

### Improvements

- Better alert engine performance
- Improved notification delivery

---

## v2.1.0 (2024)

### Features

- Alert System: Threshold-based alerting
- Discord Webhooks: Native Discord integration
- Custom Notifications: Generic webhook support
- Filter Improvements: Better UI for filter management

---

## v2.0.0 (2024)

> **Breaking Changes:** Major architectural changes. See the v1 to v2 migration guide under Upgrade Notes.

### Features

- Multi-Agent Architecture: Manage multiple Traefik instances
- SQLite Database: Persistent agent configuration
- Environment Protection: Prevent deletion of docker-compose agents
- Agent Import/Export: Backup and restore configurations
- Bulk Operations: Manage multiple agents simultaneously
- Enhanced Error Handling: Better error messages
- Performance Improvements: Parallel fetching and optimized state

### Breaking Changes

- Changed from single agent to multi-agent architecture
- Environment variables restructured
- Database schema changes
- API endpoint modifications

---

## v1.x (2023-2024)

### Features

- Initial release with single agent support
- Real-time log monitoring
- Basic filtering and analytics
- GeoIP integration
- CLI dashboard
- Docker support

---

## Upgrade Notes

### Upgrading to v2.4.1

No breaking changes. Simply pull the latest images:

```bash
docker compose pull
docker compose up -d
```

### Upgrading to v2.4.0

1. Remove GeoIP volumes and environment variables from agent containers
2. Pull latest images:

```bash
docker compose pull
docker compose up -d
```

GeoIP will work automatically in the dashboard without any configuration.

### Upgrading to v2.3.0

No breaking changes. Simply pull the latest images:

```bash
docker compose pull
docker compose up -d
```

### Upgrading from v1.x to v2.x

See the [v1 to v2 migration guide](https://github.com/hhftechnology/traefik-log-dashboard/blob/v3.1.1/docs/MigrationV1toV2.md) (kept in the v3.1.1 tag) for detailed instructions.

---

## Versioning

We follow [Semantic Versioning](https://semver.org/):

- **Major**: Breaking changes
- **Minor**: New features (backward compatible)
- **Patch**: Bug fixes and minor improvements

## Support

- [Discord Community](https://discord.gg/HDCt9MjyMJ)
- [GitHub Issues](https://github.com/hhftechnology/traefik-log-dashboard/issues)
