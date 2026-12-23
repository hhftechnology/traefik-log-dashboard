# Load generator and oracle

A separate Go module for the release capacity runs. It writes deterministic,
numbered Traefik access logs, and it checks what the system reported against
the generator's own ledger. Nothing here imports the agent or the server, and
the agent never imports this module.

## Generate

```sh
cd tests/load
go run ./cmd/loadgen -seed 42 -agents 2 -rps 100 -duration 60s -out /tmp/load/smoke
```

Per agent this writes `agent-NNN.log` and `ledger-aNNN.jsonl`, plus `run.json`
with the run's settings and counts. The same flags always give byte-identical
log files. `-no-pace` writes as fast as possible. `-distribution skewed` gives
agent 0 half the traffic. `-format` is `alternate` (even agents JSON, odd
agents CLF), `mixed`, `json` or `clf`.

Every record carries the request ID `<run>-a<agent>-<seq>` in its request
path. Markers, about one a second per agent, use `/load/marker/<id>` and are
what the latency probe watches for. Invalid lines are counted in the ledger as
`invalid` and never as valid records.

Fault flags, for the oracle self-test and fault runs only:

- `-drop AGENT:SEQ`: in the ledger as appended, never written
- `-dup AGENT:SEQ`: written twice
- `-gap AGENT:FROM-TO`: not written; the ledger marks a source gap

## Calibrate

```sh
go run ./cmd/loadgen -calibrate
```

Runs the generator alone at 20,000 records per second over 50 agents for 5
minutes (change with `-rps`, `-agents`, `-duration`) and prints the rate it
held, CPU time and peak memory. The files go to a temporary directory and are
removed unless `-keep` is given.

## Check

```sh
go run ./cmd/oracle -ledger /tmp/load/smoke -observed observed.json -row L01 -seed 42
```

`observed.json` is the system's side of the run, written by the measurement
harness from the system's API:

```json
{
  "bucket_seconds": 10,
  "agents": [
    {
      "agent": 0,
      "buckets": [{ "start": "2026-01-01T00:00:00Z", "count": 499, "state": "complete" }],
      "services": { "svc-00@file": 120 },
      "statuses": { "2xx": 400, "3xx": 35 },
      "bytes": 1234567,
      "invalid": 1,
      "request_ids": ["r42-a000-000000000001"]
    }
  ],
  "paints": [{ "request_id": "r42-a000-000000000050", "paint_mono_ns": 1050000000 }]
}
```

A bucket state is `complete`, `gap` or `incomplete`. Totals left out are not
checked; `request_ids` is given when the raw archive is on; `paints` uses the
same monotonic clock as the ledger's `append_mono_ns`. The report lists
missing, extra and duplicate records, intervals short or over, intervals with
traffic shown as zero, total mismatches and latency percentiles, and the
command exits 1 when the verdict is fail.

## Test

```sh
go test -race -count=1 ./...
go test -run '^$' -bench . ./internal/gen/
```

The oracle tests inject one dropped record, one duplicate, a missing interval
and a delayed render, each beside a clean control.
