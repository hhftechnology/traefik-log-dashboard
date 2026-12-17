# Dashboard server (v4)

The Go API server that replaces the Node dashboard server in v4. This
skeleton has configuration, JSON logging, request IDs, health routes and a
graceful shutdown. Every other v1 operation answers `501 not_implemented`
with the standard error body until its packet lands.

## Run

```sh
cd server
go run ./cmd/dashboard
curl -s localhost:3000/api/v1/health/live
```

The process stops on SIGINT or SIGTERM. It stops taking connections, lets
in-flight requests finish within `DASHBOARD_SHUTDOWN_TIMEOUT`, then closes
what is left and exits 1. A bad setting exits 2 with one line naming it.

## Routes so far

| Route | Answer |
| --- | --- |
| `GET /api/v1/health/live` | `200 {"status":"ok"}` while the process runs |
| `GET /api/v1/health/ready` | `200` when every required check passes, else `503`, with each check's result |
| Other v1 operations | `501 not_implemented`, `details.operation` names the route |
| Other paths under `/api/` | `404 not_found`, or `405 method_not_allowed` with `Allow` |

Every response carries `X-Request-Id`. A valid incoming ID
(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$`) is echoed back, and anything else
is replaced with a new 26-character ID. Every error body is
`{error, message, requestId, details?}`.

## Settings

`DASHBOARD_*` names come first. The older names still work as fallbacks so
v3 compose files keep running. An empty value counts as unset. A value that
is out of range or can't be read stops the start with an error, so nothing
is silently clamped. Booleans take `1/true/yes/on` and `0/false/no/off`.

| v4 name | Older names | Default | Allowed |
| --- | --- | --- | --- |
| `DASHBOARD_LISTEN_ADDR` | `PORT` (port only) | `:3000` | `host:port` |
| `DASHBOARD_DATA_DIR` | `DATA_DIR` | `/data` | any path, not opened yet |
| `DASHBOARD_LOG_LEVEL` | none | `info` | `debug`, `info`, `warn`, `error` |
| `DASHBOARD_SHUTDOWN_TIMEOUT` | none | `15s` | 100ms to 10m |
| `DASHBOARD_MAX_REQUEST_BODY_BYTES` | none | `1048576` | 1024 to 64 MiB; larger bodies get `413` |
| `DASHBOARD_BASE_PATH` | `BASE_PATH`, `VITE_BASE_PATH` | none | starts with `/` |
| `DASHBOARD_BASE_DOMAIN` | `BASE_DOMAIN`, `VITE_BASE_DOMAIN` | none | text |
| `DASHBOARD_SHOW_DEMO_PAGE` | `SHOW_DEMO_PAGE` | `true` | boolean |
| `DASHBOARD_SKIP_INTRO` | none | `false` | boolean |
| `DASHBOARD_REFRESH_INTERVAL_MS` | `REFRESH_INTERVAL_MS` | `5000` | 250 to 3,600,000 |
| `DASHBOARD_MAX_LOGS_DISPLAY` | `MAX_LOGS_DISPLAY` | `1000` | 1 to 100,000 |
| `DASHBOARD_MAX_HISTORY_LOAD` | `MAX_HISTORY_LOAD` | `5000` | 1 to 1,000,000 |
| `DASHBOARD_TRAFFIC_TOP_ITEMS_LIMIT` | none | `10` | 3 to 200 |
| `DASHBOARD_PARSER_TREND_WINDOW_MINUTES` | none | `30` | 15 to 30 |
| `DASHBOARD_AGENTS_ENV_ONLY` | none | `false` | boolean |
| `DASHBOARD_HIDE_INTERNAL_TRAFFIC_DEFAULT` | none | `true` | boolean |
| `DASHBOARD_INTERNAL_NOISE_PATH_PREFIXES` | none | `/api/v1/` plus the v3 list | comma list |
| `DASHBOARD_INTERNAL_NOISE_SERVICE_PATTERNS` | none | v3 list | comma list |

Logs are JSON lines on stdout. Keys that look like credentials
(authorization, cookie, token, password, secret, api key) are written as
`[redacted]`. Access logs leave out the query string.

## What happened to each v3 server setting

| v3 setting or behaviour | v4 |
| --- | --- |
| `PORT` | fallback for `DASHBOARD_LISTEN_ADDR` |
| `DATA_DIR` and creating it | parsed here; creating it and opening the store move to the store packet |
| Base path, base domain, demo page, intro, refresh, display limits, top items, trend window, agents-env-only, internal traffic filters | ported, table above |
| `DASHBOARD_DENSITY`, `UI_DENSITY` | retired; a set value logs a warning |
| `chartPalette`, `themeTokens` | retired; the web app owns its theme |
| `AGENT_API_URL`, `AGENT_URL`, `AGENT_API_TOKEN`, `AGENT_TOKEN`, `DASHBOARD_DEFAULT_AGENT_URL`, `defaultAgentConfigured` | move to the agent registry packet |
| Database setup and syncing agents from the environment | move to the store and agent registry packets |
| Alerting schema and scheduler | move to the alerting packet |
| `runtime-config.js` and static files | move to the web serving packet |
| API routes | added operation by operation against `api/openapi.yaml` |
