# Traefik Log Dashboard Agent

A small Go service that reads Traefik's logs and serves them to the dashboard. Its image is a 4.4 MB download, and it peaked at 7.18 MiB of memory in the [load test](../README.md#small-and-fast).

**Most people don't install it by hand**: the Compose file in [Easy setup](../README.md#easy-setup) starts an agent and a dashboard together. Read on to run an agent by itself, for example on a second host, or to change its settings. Add it to the dashboard under **Settings → Agents**, where each agent shows whether it is online:

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="../assets/screenshots/dark/agents.webp">
  <img src="../assets/screenshots/light/agents.webp" width="100%" alt="Agent management in the dashboard: two agents, both online">
</picture>

## Deployment Guide

```bash
git clone https://github.com/hhftechnology/traefik-log-dashboard.git
cd traefik-log-dashboard/agent

make
# or...
go build -o bin/agent ./cmd/agent

scp bin/agent user@yourserver:/usr/local/bin/
ssh user@yourserver
chmod +x /usr/local/bin/agent
```

> If your Traefik log path is different from the default `/var/log/traefik`, set the correct path as an environment variable within a `.env` file.
>
> ```env
> TRAEFIK_LOG_DASHBOARD_ACCESS_PATH=/path/to/access/logs
> TRAEFIK_LOG_DASHBOARD_ERROR_PATH=/path/to/error/logs
> ```

### Access Logs

By default, when `TRAEFIK_LOG_DASHBOARD_ACCESS_PATH` is set to a directory, all compressed (.gz) and uncompressed (.log) log files within the directory will be served. To target a single `access.log` file, use a full filepath instead.

```env
TRAEFIK_LOG_DASHBOARD_ACCESS_PATH=/path/to/traefik/access/logs
# or...
TRAEFIK_LOG_DASHBOARD_ACCESS_PATH=/path/to/traefik/access.log
# or several files and directories, comma-separated
TRAEFIK_LOG_DASHBOARD_ACCESS_PATH=/logs/edge/access.log,/logs/internal
```

The agent follows each access log by its path through rotation: logrotate's rename (with `create`) or `copytruncate`, a file replaced by a new one, and a file that appears only after the agent starts. It only reads log files and never renames, changes or deletes them. A log replaced by an identical copy, for example when it moves to another disk or machine, is read on from the same place, as long as the agent's state directory is kept.

| Setting | Default | Range | Meaning |
| --- | --- | --- | --- |
| `TRAEFIK_LOG_DASHBOARD_POLL_INTERVAL` | `500ms` | `10ms` to `1m` | How often each followed path is checked. |
| `TRAEFIK_LOG_DASHBOARD_DRAIN_TIMEOUT` | `5s` | `100ms` to `5m` | How long a rotated file is still read after its path moved on, unless Traefik writes to the new file sooner. |
| `TRAEFIK_LOG_DASHBOARD_MAX_FOLLOWED_FILES` | `32` | `1` to `1024` | The most files followed; the rest are counted and left unread. |
| `TRAEFIK_LOG_DASHBOARD_READ_COMPRESSED` | `false` | `true` or `false` | Read rotated `.gz` files present at start, once each. |

### Error Logs

By default, any access log path provided will be checked for error logs if it is pointing to a directory. If your error logs are stored in a different path, or targeting a single log file instead, you can specify the location separately using `TRAEFIK_LOG_DASHBOARD_ERROR_PATH`.

```env
TRAEFIK_LOG_DASHBOARD_ERROR_PATH=/path/to/traefik/error/logs
# or...
TRAEFIK_LOG_DASHBOARD_ERROR_PATH=/path/to/traefik/traefik.log
```

### Port

The agent listens on `:5000` by default. Set `TRAEFIK_LOG_DASHBOARD_LISTEN_ADDR` (`host:port` or `:port`) to change it. The generic `PORT` is still read when that is unset, with a deprecation warning: the dashboard reads `PORT` too, so one environment file holding it gives both services the same port.

`GET /api/v1/health/live` answers `{"status":"ok"}` while the agent serves. It needs no token, is outside the rate limiter and shows no paths or settings, so container and Kubernetes probes can use it freely.

### System Monitoring

System monitoring is on by default. Set `TRAEFIK_LOG_DASHBOARD_SYSTEM_MONITORING=false` to turn it off.

Disk usage is measured for the paths in `TRAEFIK_LOG_DASHBOARD_DISK_PATHS`
(comma-separated absolute paths, at most 16). By default these are the access
log directory and the agent's state directory: in a container `/` is the
container's own layer, not the disk the logs are on. Each path is reported
with the mount it is on. With monitoring off the report still answers `200`,
with `monitoring: "disabled"` and no values.

### Authentication

The agent needs a credential: without one it does not start. Since v4 an
empty `TRAEFIK_LOG_DASHBOARD_AUTH_TOKEN` no longer turns authentication off.

- `TRAEFIK_LOG_DASHBOARD_AUTH_TOKEN`: one secret with every scope. Give the
  dashboard the same value in `DASHBOARD_AGENT_TOKEN`.
- `TRAEFIK_LOG_DASHBOARD_AUTH_TOKENS_FILE`: an absolute path to a file of
  scoped credentials, one per line: an ID, a comma-separated scope list and
  the SHA-256 of the secret, in hex. The file is read again when it changes
  (checked every 2 seconds) and on `SIGHUP`; a removed or changed entry is
  refused on its next request and its open streams end. A file that can't
  be parsed leaves the previous entries in force and logs a warning.

  ```text
  # id        scopes              sha256 of the secret
  dashboard   read,stream,system  <output of: printf %s "$SECRET" | sha256sum>
  cli         read                <...>
  ```

  Scopes: `read` (access and error logs, single files), `stream` (the log
  streams, which the dashboard uses) and `system` (the file list, system
  resources, the notification relay, and host paths in the status). Give the CLI its own `read` credential so it can
  be revoked alone.
- `TRAEFIK_LOG_DASHBOARD_AUTH_DISABLED=true` runs without authentication on
  purpose, with a warning at every start. It can't be combined with a token.

Callers send the secret in `Authorization: Bearer <secret>` or in
`X-Agent-Token: <secret>`. The second leaves `Authorization` to a Basic Auth
proxy in front of the agent; a Basic header is never taken as an agent
credential. Two different secrets in the two headers are refused. Refusals
are JSON: `{"error": "unauthorized" | "forbidden" | "token_conflict",
"message": "..."}`. `/api/logs/status` needs no credential, but without one
holding the `system` scope it answers only `{"status":"ok"}`.

### Routes the dashboard calls

The v4 dashboard reads an agent only through these routes, each a typed
operation with its own scope; it never passes a path through.

| Route | Scope | What it serves |
| --- | --- | --- |
| `GET /api/v1/status` | any | status, each source's state; paths and parser counters with `system` |
| `GET /api/v1/logs/stream` | stream | the log stream |
| `GET /api/v1/logs/access` | read | access records, newest first, by cursor |
| `GET /api/v1/logs/error` | read | Traefik's own log, newest first, by cursor |
| `GET /api/v1/log-files` | system | log file names, sizes and times |
| `GET /api/v1/log-files/{fileName}` | read | records of one listed file |
| `GET /api/v1/system` | system | CPU, memory and the disk paths |

v3's `/stream` and `/resources` aliases are gone; the v3 routes under
`/api/logs` and `/api/system` stay for v3 dashboards.

### Behind a reverse proxy

- `TRAEFIK_LOG_DASHBOARD_TRUSTED_PROXIES`: comma-separated CIDR ranges or
  addresses. Only from these peers is `X-Forwarded-For` read (from the right,
  past trusted hops) to find the client for `RATE_LIMIT_RPM`. Without it the
  rate limit keys on the connection's address, so a client can't pick its
  own bucket with a forged header.
- `CORS_ALLOW_ORIGIN`: a comma-separated list of origins allowed to call the
  agent from a browser. Unset, no CORS header is sent (v3 sent `*`); the v4
  dashboard calls agents from its server and needs none. `*` must be set on
  purpose.
- The request log holds the method, the path without its query, the status
  and the time: never a header, a cookie or a query, so no credential is
  logged.

### State and upgrading from v3

The agent keeps its read positions in its own v4 state directory, set by `TRAEFIK_LOG_DASHBOARD_STATE_DIR` (an absolute path). By default it is a `v4/agent` folder next to `POSITION_FILE`, so `/data/v4/agent` with the default `/data/.position`. Named readers, such as the dashboard's ingest, keep their progress in `checkpoints.json` inside it.

v3's `POSITION_FILE` and its `.tmp` file are only checked for by name. They are never read, written or changed, so a v3 agent can be put back on the same volume. A v4 agent next to v3 data starts with no saved position, writes a migration notice to its log on its first start and reports `legacy_detected` (and `migration_notice`) in `/api/logs/status`.

The agent refuses to start when the state directory is the position file's directory or one of its parents, reaches the v3 files, overlaps the dashboard's `v4/dashboard` folder or a Traefik log path, or cannot be created or written (for example on a read-only mount). The first start writes `state.json` once; later starts reuse it as it is, and a damaged `state.json` is never replaced automatically.

### Checkpoints and shutdown

Each named reader keeps its own checkpoint for each log file: the byte just past the last record it has handled, how many records that was, and when. One reader moving on never moves another. Reads made directly over HTTP keep the cursor their client sends back and never write a checkpoint.

Checkpoints are written by one writer at most once per `TRAEFIK_LOG_DASHBOARD_CHECKPOINT_FLUSH_INTERVAL` (default `1s`, from `10ms` to `1m`), through a temporary file that is synced and renamed over `checkpoints.json`, with mode `0600` in a `0700` directory. After a crash the agent reads again at most the records of the last interval; it never skips one. Only one agent process can use a state directory at a time.

On SIGINT or SIGTERM the agent stops taking requests, ends open streams, then writes its checkpoints, all within `TRAEFIK_LOG_DASHBOARD_SHUTDOWN_TIMEOUT` (default `10s`, from `1s` to `5m`). A second signal exits at once without waiting for the write.

A `checkpoints.json` that cannot be read or has an unknown version is never overwritten: readers with durable progress do not start and `/api/logs/status` reports `checkpoints.state` as `checkpoint_corrupt`. If a write fails (read-only mount, full disk), readers keep running from memory, the writer retries with growing delays up to 30 seconds, and the status reports `checkpoint_write_failing`. Log files are only ever opened for reading.

### Docker

```bash
docker build -t traefik-log-dashboard-agent .
docker run -d \
  -p 5000:5000 \
  -v /var/log/traefik:/var/log/traefik:ro \
  -e TRAEFIK_LOG_DASHBOARD_ACCESS_PATH=/var/log/traefik \
  -e TRAEFIK_LOG_DASHBOARD_AUTH_TOKEN=your-secret-token \
  traefik-log-dashboard-agent
```

#### HTTPS

Deploying over a secure HTTPS connection is always recommended. Without this, you risk exposing any personal information within your log files such as IP addresses.
