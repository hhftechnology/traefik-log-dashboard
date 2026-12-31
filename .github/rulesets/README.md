# Repository rulesets

These files describe how `dev-dashboard`, `main` and the release tags are protected. They are not applied by CI or by any workflow: the repository owner applies them with their own `gh` login, using the commands below. `node --test scripts/ci/rulesets.test.mjs` (run in CI by the `scripts` job) checks the files.

| File | Protects | Rules |
|---|---|---|
| `dev-dashboard.json` | `refs/heads/dev-dashboard` | No deletion, no force-push. Changes only by pull request, squash merge only. Required checks must pass on a branch that is up to date with `dev-dashboard` (strict). |
| `main.json` | `refs/heads/main` | No deletion, no force-push. Changes only by pull request, merge commit only. Required checks include `promotion-source`, which fails unless the pull request comes from `dev-dashboard` in this repository. Checks are not strict. |
| `release-tags.json` | `refs/tags/v*` | A release tag cannot be deleted or moved. Creating one stays open, so the release job can tag and publish. |

Nobody is on any bypass list, and no approving review is required, because the project has a single maintainer. Every required check is tied to the GitHub Actions app (`integration_id` 15368), so a commit status posted by anything else cannot satisfy it.

## Required checks

| Check | `dev-dashboard` | `main` |
|---|---|---|
| `checks / guard` | yes | yes |
| `checks / go (agent)`, `checks / go (cli)`, `checks / go (api/tools/validate)` | yes | yes |
| `checks / web` | yes | yes |
| `checks / images (agent amd64)`, `(agent arm64)`, `(agent armv7)`, `(dashboard-v4 amd64)`, `(dashboard-v4 arm64)`, `(dashboard-v4 armv7)` | yes | yes |
| `checks / contract` | yes | yes |
| `checks / gate` | yes | yes |
| `pr-title` | yes | no |
| `attribution` | yes | yes |
| `promotion-source` | no | yes |

`checks / gate` already fails unless every job of the Checks workflow succeeded, so it covers `scripts`, `deploy`, `hygiene`, `deps`, `secrets` and `scanner` too; the other jobs are listed so that the pull request page shows exactly which one blocks a merge. The names are the ones GitHub showed on a real pull request (`scripts/ci/testdata/check-names.json`). The test fails when a workflow job is renamed, removed or gains a matrix entry, until the recorded names and these files are updated. A required check that never runs leaves every pull request waiting, so update both together.

Why `main` is not strict: strict mode needs the pull request to contain `main`'s newest commit. After the first release, `main`'s newest commit is a merge commit that `dev-dashboard` does not contain, and bringing it back would mean pushing a merge commit to `dev-dashboard`, which its own ruleset (pull requests only, squash only) blocks. Strict mode on `main` would therefore block every release after the first. The release script checks instead that `main`'s merge tree equals the `dev-dashboard` tree it came from.

## Applying them (owner only)

Check first that the required names still match a recent pull request into `dev-dashboard` (reads only):

```bash
scripts/ci/apply-rulesets.sh --check-names <pull request number>
```

See what would be created or updated (reads only), then apply:

```bash
scripts/ci/apply-rulesets.sh
scripts/ci/apply-rulesets.sh --apply
```

`--apply` creates each ruleset, or updates the live one with the same name. One file at a time: `--only dev-dashboard`, `--only main` or `--only release-tags`. The same thing by hand:

```bash
gh api -X POST repos/hhftechnology/traefik-log-dashboard/rulesets --input .github/rulesets/dev-dashboard.json
gh api -X POST repos/hhftechnology/traefik-log-dashboard/rulesets --input .github/rulesets/main.json
gh api -X POST repos/hhftechnology/traefik-log-dashboard/rulesets --input .github/rulesets/release-tags.json
gh api repos/hhftechnology/traefik-log-dashboard/rulesets --jq '.[] | [.id, .name, .enforcement] | @tsv'
# update one in place
gh api -X PUT repos/hhftechnology/traefik-log-dashboard/rulesets/<id> --input .github/rulesets/main.json
```

Afterwards, compare what GitHub holds with the files (reads only):

```bash
scripts/ci/apply-rulesets.sh --readback
gh api repos/hhftechnology/traefik-log-dashboard/rules/branches/dev-dashboard
gh api repos/hhftechnology/traefik-log-dashboard/rules/branches/main
```

To confirm that `main` refuses other sources, open a test pull request from any branch other than `dev-dashboard` into `main`: `promotion-source` fails and the merge button stays blocked. Close it without merging.

## Repository settings (owner only)

Under Settings:

- **General, Pull Requests:** allow merge commits and squash merging; turn off rebase merging.
- **General:** the default branch stays `main`.
- **Actions, General, Workflow permissions:** read repository contents only; untick "Allow GitHub Actions to create and approve pull requests".

## Environments, secrets and variables (owner only)

Under Settings, Environments:

- **`dev-candidates`:** deployment branches limited to `dev-dashboard`. Used by the dev candidate build.
- **`release`:** deployment branches limited to `main`. Add yourself as a required reviewer if you want to approve each release by hand.
- Add `DOCKERHUB_USERNAME` and `DOCKERHUB_TOKEN` to both environments. Delete the repository-level copies only after the candidate build and the release script read them from the environments. A job that names an environment reads that environment's secrets directly. A job in a reusable workflow (`release.yml`) must name the environment too, and its caller (`main.yml`) must pass each secret on by name; GitHub leaves a secret that is not passed on empty, without an error.

Under Settings, Secrets and variables, Actions, Variables:

- **`RELEASE_ALLOW_MAJOR`** set to `4`, for the release major-version guard.

## Rolling back

```bash
gh api repos/hhftechnology/traefik-log-dashboard/rulesets --jq '.[] | [.id, .name] | @tsv'
gh api -X DELETE repos/hhftechnology/traefik-log-dashboard/rulesets/<id>
```

Or set `"enforcement": "disabled"` in the file and run `scripts/ci/apply-rulesets.sh --apply --only <name>`. Put the repository settings back by hand.
