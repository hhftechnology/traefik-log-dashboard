# v3 baseline metrics

`collect.sh` records the numbers that later changes are compared against:
dependency counts, test counts, binary, bundle and image sizes, cold build
times, Go benchmarks, and CPU, memory and latency in a short resource-limited
run. Compare a later run against the baseline with the same inputs on the same
host.

## Run

```sh
tests/baseline/metrics/collect.sh --out /tmp/tld-metrics
tests/baseline/metrics/collect.sh --check /tmp/tld-metrics
```

A full run takes about 40 minutes: about 5 for the build and test sections,
three cold builds of each image, and 20 minutes for the runtime run (10 warm-up,
10 measuring). `--only runtime` or any comma-separated list of sections runs part
of it. To run published images instead of building them, set `AGENT_IMAGE`
and `DASHBOARD_IMAGE`.

`--check` fails unless every metric file is present and non-empty. When a
section cannot run on a host (no Docker, or an image build that cannot reach
its package mirror), it writes `FILE.deferred` with the reason instead, and
`--check --allow-deferred` lists those notes and passes.

Needs Linux with GNU coreutils, bash 4.3 or later, git, Go, Node and pnpm at
the versions the repository pins, Python 3, curl, jq and awk. The image builds
and the runtime run need Docker on a host that can reach container addresses
directly (Linux Docker, not Docker Desktop). Everything Docker creates carries
the label `tld-v4-test`. The run's containers and network are removed at the
end; the built images `tld-v4-test/agent:baseline` and
`tld-v4-test/dashboard:baseline` are kept so `--only runtime` can reuse them
(remove them with `docker image rm`). The script deletes and reinstalls
`dashboard/node_modules`, and restores the tracked `dashboard/dist-server`
after building, so it refuses to run while that folder has local changes.

In `--check`, a `.tsv` file must hold at least one row below its header. In
the runtime run only answered (2xx) requests count as latency samples; any
other answer fails the run. `modules_all` leaves out the main module.

## What it records

| Section | Files | What |
| --- | --- | --- |
| env | `env.txt` | Commit, Go, Node and pnpm versions, CPU model and count, RAM, filesystem, Docker engine, CPUs, memory and cgroup driver. |
| deps | `deps.tsv`, `deps-pnpm-*.json` | Go modules per module (all and direct), unique dashboard packages (production and development) from `pnpm list --depth Infinity`. |
| tests | `tests.tsv`, `tests-*.json` | Passed, failed and skipped per suite. Go counts include subtests. |
| sizes | `size-binaries.tsv`, `size-dist.tsv`, `size-images.tsv` | The agent (linux/amd64) and the five CLI targets of `cli/Makefile` built with `-trimpath -ldflags="-s -w"`; every file of the dashboard build raw, gzip -9 and brotli 11, with totals; image sizes. |
| build | `build-pnpm-install.tsv`, `build-docker.tsv` | Seconds for `pnpm install --frozen-lockfile` with an empty store and cache, and `docker build --no-cache` of both images, three runs each and the median. Both depend on network speed. |
| bench | `bench-agent.txt`, `bench-cli.txt` | `go test -bench=. -benchmem -count=5`, readable by `benchstat`. |
| runtime | `runtime-*.tsv`, `runtime-env.txt` | Two agents and one dashboard, each limited to 0.5 CPU and 512 MiB as in the Helm chart, on an internal network with no internet. `append-logs.py` appends 50 synthetic, numbered lines a second to each agent's access log. After the warm-up, `docker stats` is sampled every 5 seconds for 10 minutes, and 200 sequential requests each measure `GET /api/logs/access` through the dashboard proxy and `GET /api/logs/status` on an agent (p50, p95, p99 and the maximum, in milliseconds). |

The synthetic lines use the format and the made-up values of
`../fixtures/gen.py`; only the sequence number and the time change.
