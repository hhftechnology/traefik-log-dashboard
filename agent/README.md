# Traefik Log Dashboard Agent

A lightweight Go service for parsing and streaming Traefik logs in real-time.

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

The agent follows each access log by its path through rotation: logrotate's rename (with `create`) or `copytruncate`, a file replaced by a new one, and a file that appears only after the agent starts. It only reads log files and never renames, changes or deletes them.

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

### Locations

IP-location inference can be set up quickly, utilising <a href="https://www.maxmind.com/en/home">MaxMind's free GeoLite2 database</a>. Simply drop the `GeoLite2-Country.mmdb` or `GeoLite2-City.mmdb` file in the root folder of the agent deployment.

### System Monitoring

By default, system monitoring is disabled. To enable it, set the `TRAEFIK_LOG_DASHBOARD_SYSTEM_MONITORING` environment variable to `true`, or with the `--system-monitoring` command line argument.

### Authentication

When using the agent, it's recommended to set an authentication token. Set the private environment variable `TRAEFIK_LOG_DASHBOARD_AUTH_TOKEN` to the same value for both the agent (server) and the dashboard (client) deployment.

The agent will verify that the auth token sent by the client matches the locally stored value before allowing access to the logs.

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
