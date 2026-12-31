# v3 baseline captures

A record of how v3 behaves today, so v4 can be compared against it: API
responses, terminal UI output and alert payloads, plus a harness for screen
captures. Everything runs against synthetic data on loopback only.

The committed captures were made from dev-dashboard at `00ac440`, which is v3
with the build and CI changes of the v4 preparation and no product changes.

The Node server these scripts start was removed from the tree in v4 (T24.4).
To capture again, run them from a worktree of a v3 revision, such as `00ac440`
or the `v3.1.1` tag; on the current tree `run-stack.sh` has no server to
start, and `check-captures.sh` skips its route comparison.

## Run

```sh
cd dashboard && pnpm install --frozen-lockfile && pnpm run build && cd ..
tests/baseline/capture/run-stack.sh          # api, alerts, cli
tests/baseline/capture/check-captures.sh     # 0 problems when complete
```

Needs Go, Node 24 with pnpm, Python 3, curl, tmux and `unshare` (util-linux)
with unprivileged user namespaces. The script builds the agent and CLI into
`bin/`, writes the fixture logs (they are not committed; a fresh clone gets
them on the first run), then re-runs itself in a private network namespace
with loopback only, so nothing can reach the internet. GeoIP lookups and alert
webhooks go to a local stub (`capture/stub-server.mjs`).

Each capture step clears its own earlier output first, so a re-run leaves no
stale files. `check-captures.sh` also fails on any file it does not expect.

Screens: install the capture tools and the browser once
(`cd capture && pnpm install --frozen-lockfile && pnpm exec playwright install
chromium`), then `BASELINE_SCREENS=1 run-stack.sh` and
`check-captures.sh --screens`. Each row of `capture/manifest.tsv` is captured
in light and dark at 390, 1280 and 1920 px as a PNG plus its accessibility
tree in `out/screens/`. Screens are not committed and have not been made yet.

## Layout

| Path | What |
| --- | --- |
| `fixtures/gen.py` | Writes the synthetic logs (seeded, fixed clock, documentation IP ranges). `SHA256SUMS` pins the output. |
| `api/*.json` | One file per request (97): status, selected headers, normalized body. Includes unauthenticated, wrong token, wrong agent, agent-down and create, update and delete cases. |
| `alerts/*.json` | What the Discord, Telegram and generic webhook receivers got for webhook tests, rule tests and a scheduler run. |
| `cli/*.txt` | Terminal UI views 1 to 3 at 80, 120 and 200 columns (100 rows), started with `--demo`, live, and live with demo data switched on by the `d` key; `version.txt`, `help.txt`. Tab cycles the same three views. |
| `capture/routes.tsv` | Every v3 route and the captures that record it. `capture/routes.py` checks it against the routes the source declares; `check-captures.sh` runs both. |
| `capture/` | The scripts. `run-stack.sh` starts three agents (JSON log, CLF log with system monitoring off, empty log), the stub, a slow proxy and two dashboards (six agents, and none). |

## Normalization

Times become `<time>`, UUIDs `<uuid>`, secrets `<redacted>`, durations and
machine figures (CPU, memory, disk) `<number>`, host details `<host>` and the
checkout path `<baseline>/`. Keys are sorted. The dashboard runs with its clock
set to 2026-01-15T12:55:00Z, five minutes after the last fixture line. In the
terminal UI the clock and the machine panel keep their layout, with digits
shown as `#`.

Two runs give byte-identical `api/` and `alerts/` files. In `cli/`, the
`--demo` views, views 2 and 3 of the live run, `version.txt` and `help.txt`
are identical too. Two sets differ between runs, both as v3 behaves:

- live view 1 orders rows that tie (same request count) differently each run;
- the demo-toggle views show random sample data, so they record layout only.

## Behaviour recorded as found

These are v3 as it is, not what it should be:

- `--demo` does not use demo data: the CLI still calls the agent and shows
  "Disconnected" with empty views. Pressing `d` does switch demo data on.
- The CLI cuts multi-byte bar characters, leaving replacement characters, and
  shows service error rates above 100%.
- The live dashboard view is taller than 45 rows, so on a normal terminal its
  header scrolls off.
- Dashboard agent IDs from the environment always gain an `agent-env-` prefix.
