# Dashboard server (v4)

The Go API server that replaces the Node dashboard server in v4. It has
configuration, JSON logging, request IDs, health routes, a graceful shutdown
and the agent log stream, and it serves every operation of the v1 contract
(`api/openapi.yaml`).

To install the dashboard, use [Easy setup](../README.md#easy-setup) in the main
README. This page is the reference for every setting and API operation.

<table>
<tr>
<td width="50%"><picture>
  <source media="(prefers-color-scheme: dark)" srcset="../assets/screenshots/dark/setup.webp">
  <img src="../assets/screenshots/light/setup.webp" width="100%" alt="The setup page for the first administrator">
</picture></td>
<td width="50%"><picture>
  <source media="(prefers-color-scheme: dark)" srcset="../assets/screenshots/dark/alerts.webp">
  <img src="../assets/screenshots/light/alerts.webp" width="100%" alt="Alert rules in the dashboard">
</picture></td>
</tr>
<tr><td align="center"><sub><a href="#first-administrator">First administrator</a></sub></td><td align="center"><sub>Alerts, checked by the server</sub></td></tr>
</table>

## Run

```sh
cd server
go run ./cmd/dashboard
curl -s localhost:3000/api/v1/health/live
```

The process stops on SIGINT or SIGTERM. It stops taking connections, lets
in-flight requests finish within `DASHBOARD_SHUTDOWN_TIMEOUT`, then closes
what is left and exits 1. A bad setting exits 2 with one line naming it.

## Agent health

The dashboard checks every registered agent in the background: at most 8
checks at once, each bounded by 5 s, every 30 s (jittered by a fifth either
way) for an agent that answers, and with the wait doubling up to 5 minutes
for one that does not. A registry change is checked at once. Each check
calls the agent's `GET /api/v1/health/live`, which needs no token and is
outside the agent's rate limiter, then confirms the token on the agent's
authenticated status route once the agent has one. The result is stored as
the agent's status (`online`, `offline`, `unauthorized`) and last-seen time.

A failed check names its reason as an error code: `agent_unresolvable` (the
host name does not resolve, such as a renamed Compose service; the message
names the host), `agent_unreachable`, `agent_timeout`, `agent_unauthorized`
and `agent_incompatible` (an agent without the v4 health route).

Agents never make the dashboard unready. The readiness report's `agents`
block counts configured, reachable and unreachable agents; `configured: 0`
means none are configured, and the other two are `null` until every agent
has been checked once.

Each service has its own listen setting, so one environment file can hold
both: `DASHBOARD_LISTEN_ADDR` (default `:3000`) and the agent's
`TRAEFIK_LOG_DASHBOARD_LISTEN_ADDR` (default `:5000`). The generic `PORT`
still works for either when its own setting is unset, with a deprecation
warning.

## Routes so far

| Route | Answer |
| --- | --- |
| `GET /api/v1/health/live` | `200 {"status":"ok"}` while the process runs |
| `GET /api/v1/health/ready` | `200` when every required check passes, else `503`, with each check's result and the agents block; see "Agent health" |
| `GET /api/v1/settings/client` | `200` with the web client settings, `no-store` |
| `GET /api/v1/setup` | `200 {"required":true}` until the first administrator exists |
| `POST /api/v1/setup` | creates the first administrator with the setup token; see "First administrator" |
| `POST /api/v1/sessions` | signs in; see "Accounts and sign-in" |
| `GET /api/v1/sessions`, `GET` and `DELETE /api/v1/sessions/current`, `DELETE /api/v1/sessions/{sessionId}` | the caller's sessions, sign-out and revocation |
| `POST /api/v1/me/password` | changes the caller's password |
| `POST /api/v1/sessions/second-factor`, `GET` and `POST /api/v1/me/totp`, `POST /api/v1/me/totp/confirm`, `POST /api/v1/me/totp/disable`, `POST /api/v1/me/recovery-codes`, `DELETE /api/v1/users/{userId}/totp` | authenticator codes and recovery codes; see "Authenticator codes" |
| `GET` and `POST /api/v1/users`, `GET`, `PATCH` and `DELETE /api/v1/users/{userId}` | user administration, administrators only |
| `GET /api/v1/auth/methods`, `GET /api/v1/auth/oidc/start`, `GET /api/v1/auth/oidc/callback`, `POST /api/v1/auth/oidc/sign-out`, `POST /api/v1/auth/mobile/exchange` | OpenID Connect sign-in; see "OpenID Connect sign-in" |
| `GET /api/v1/agents/{agentId}/logs/stream` | the agent's access log as server-sent events; see below |
| `GET /api/v1/agents/{agentId}/health`, `POST /api/v1/agents/{agentId}/health/check` | the agent's last health check, and a check run at once (once per agent every 10 s, else `429` with `Retry-After`); see "Agent health" |
| `GET /api/v1/overview`, `GET /api/v1/metrics/traffic`, `GET /api/v1/metrics/clients` | totals, series and top lists from stored summaries; see "Summaries" |
| `GET` and `PATCH /api/v1/settings/retention` | how long summaries are kept, administrators only; see "Summaries" |
| `GET` and `POST /api/v1/agents`, `GET`, `PATCH` and `DELETE /api/v1/agents/{agentId}`, `POST /api/v1/agents/bulk`, `POST /api/v1/agents/import`, `GET /api/v1/agents/export`, `GET` and `PUT /api/v1/me/agent-selection` | agent management and each user's selection; see "Managing agents" |
| `GET /api/v1/agents/{agentId}/archive/records`, `GET /api/v1/agents/{agentId}/archive/records/export` | search and export of the opt-in raw archive, by grant only; see "Raw archive" |
| `GET` and `PATCH /api/v1/settings/archive`, `DELETE /api/v1/settings/archive/records?confirm=purge` | the raw archive's settings, state and purge, administrators only; see "Raw archive" |
| `GET` and `POST /api/v1/alerts/rules`, `GET`, `PATCH` and `DELETE /api/v1/alerts/rules/{ruleId}`, `POST /api/v1/alerts/rules/{ruleId}/test`, `POST /api/v1/alerts/runs`, `GET /api/v1/alerts/runs/{runId}` | alert rules, a rule's test and manual runs; see "Alerts" |
| `GET` and `POST /api/v1/notifications/destinations`, `GET`, `PATCH` and `DELETE /api/v1/notifications/destinations/{destinationId}`, `POST /api/v1/notifications/destinations/test`, `POST /api/v1/notifications/destinations/{destinationId}/test` | Discord, Telegram, Slack, Apprise and webhook destinations with write-only secrets, and test messages; see "Destinations" |
| `GET /api/v1/alerts/history`, `GET /api/v1/alerts/history/stats` | triggered alerts with their deliveries, and their counts, for the agents the caller may see; see "Alert history" |
| `GET /api/v1/geography/status`, `POST /api/v1/geography/lookup` | the GeoIP database's state, and locations for up to 100 addresses; see "GeoIP" |
| `GET /api/v1/audit-events` | the audit log, administrators only; see "Audit log" |
| `GET /api/v1/version`, `GET /api/v1/versions` | the release and API version (public), and the build and each visible agent's reported versions (signed in); see "Update checks" |
| `GET /api/v1/releases/status`, `POST /api/v1/releases/refresh` | the update check status, and a check run at once, administrators only; see "Update checks" |
| Other v1 operations | `403 setup_required` until setup completes, then `401 unauthorized` without a session |
| Other paths under `/api/` | `404 not_found`, or `405 method_not_allowed` with `Allow` |
| Everything else | the web app, see "Web app" below |

Every response carries `X-Request-Id`. A valid incoming ID
(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$`) is echoed back, and anything else
is replaced with a new 26-character ID. Every error body is
`{error, message, requestId, details?}`.

## Settings

`DASHBOARD_*` names come first. The older names still work as fallbacks so
v3 compose files keep running. An empty value counts as unset. A value that
is out of range or can't be read stops the start with an error, so nothing
is silently clamped. Where the table allows more than the API contract's
`ClientSettings` does, the web client gets the nearest value the contract
allows and the server logs a warning at start. Booleans take `1/true/yes/on` and `0/false/no/off`.

| v4 name | Older names | Default | Allowed |
| --- | --- | --- | --- |
| `DASHBOARD_LISTEN_ADDR` | `PORT` (port only, deprecated: logs a warning) | `:3000` | `host:port` |
| `DASHBOARD_DATA_DIR` | `DATA_DIR` | `/data` | the data volume; v4 only looks here for v3 files |
| `DASHBOARD_STATE_DIR` | none | `<data dir>/v4/dashboard` | absolute path; see "v4 state and v3 data" |
| `DASHBOARD_LOG_LEVEL` | none | `info` | `debug`, `info`, `warn`, `error` |
| `DASHBOARD_SHUTDOWN_TIMEOUT` | none | `15s` | 100ms to 10m |
| `DASHBOARD_MAX_REQUEST_BODY_BYTES` | none | `1048576` | 1024 to 64 MiB; larger bodies get `413` |
| `DASHBOARD_BASE_PATH` | `BASE_PATH`, `VITE_BASE_PATH` | none (root) | `/` then segments of letters, digits and `. _ ~ -`; not `/api` or under it |
| `DASHBOARD_WEB_DIR` | none | `/app/web` | directory of the web build; `off` serves the API alone |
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
| `DASHBOARD_MAP_ENABLED` | none | `true` | boolean; `false` draws the geography map with no basemap, so browsers contact no tile provider; see "Map basemap" |
| `DASHBOARD_MAP_STYLE_LIGHT` | none | `https://tiles.openfreemap.org/styles/positron` | absolute `http` or `https` URL of a MapLibre style document, no user name or password |
| `DASHBOARD_MAP_STYLE_DARK` | none | `https://tiles.openfreemap.org/styles/dark` | as `DASHBOARD_MAP_STYLE_LIGHT`, for the dark theme |
| `DASHBOARD_MAP_ATTRIBUTION` | none | `OpenFreeMap` while both styles are the defaults, otherwise none | plain text up to 512 bytes, shown beside the credits the style's sources carry |
| `DASHBOARD_COUNTRY_OUTLINES` | none | `false` | boolean; `true` draws a small country outline before country names and client addresses (prototype, see the changelog) |
| `DASHBOARD_AGENT_URL` | none (see below) | none | `http` or `https` URL with no user, query or fragment |
| `DASHBOARD_AGENT_TOKEN` | none | none | a credential the agent accepts (its `TRAEFIK_LOG_DASHBOARD_AUTH_TOKEN`, or a secret in its credential file with the `stream` scope); sent in `X-Agent-Token`; needs `DASHBOARD_AGENT_URL` |
| `DASHBOARD_AGENT_ID` | none | `agent-1` | 1 to 64 letters, digits, `_` or `-` |
| `DASHBOARD_AGENT_CONNECT_TIMEOUT` | none | `5s` | 100ms to 1m |
| `DASHBOARD_STREAM_IDLE_TIMEOUT` | none | `30s` | 1s to 10m |
| `DASHBOARD_STREAM_MAX_DURATION` | none | `30m` | 1s to 24h |
| `DASHBOARD_STORE` | none | `sqlite` | `sqlite` or `postgres`; see "State store" |
| `DASHBOARD_DATABASE_URL` | none | none | PostgreSQL URL or keyword string; only with `DASHBOARD_STORE=postgres` |
| `DASHBOARD_DATABASE_URL_FILE` | none | none | absolute path to a file holding the URL; wins over `DASHBOARD_DATABASE_URL` |
| `DASHBOARD_DATABASE_SCHEMA` | none | `public` | 1 to 63 lower-case letters, digits or `_`; not starting with a digit or `pg_` |
| `DASHBOARD_DATABASE_MAX_CONNS` | none | `10` | 1 to 1000 |
| `DASHBOARD_DATABASE_CONNECT_TIMEOUT` | none | `10s` | 1s to 5m, per connection attempt |
| `DASHBOARD_DATABASE_STATEMENT_TIMEOUT` | none | `30s` | 1s to 1h |
| `DASHBOARD_DATABASE_STARTUP_TIMEOUT` | none | `60s` | 1s to 1h; how long the start retries an unreachable database |
| `DASHBOARD_RETENTION_MINUTE` | none | unset (`7d`) | `1h` to `90d`, as whole days (`7d`) or a Go duration (`36h`); fixes how long minute summaries are kept |
| `DASHBOARD_RETENTION_HOUR` | none | unset (`90d`) | `1d` to `730d`; hour summaries |
| `DASHBOARD_RETENTION_DAY` | none | unset (`365d`) | `1d` to `3650d`; day summaries |
| `DASHBOARD_RETENTION_ALERT_HISTORY` | none | unset (`90d`) | `1d` to `3650d`; fixes how long triggered alerts and their deliveries are kept; see "Alert history" |
| `DASHBOARD_ARCHIVE_ENABLED` | none | unset (off) | `true` or `false`; fixes whether the raw archive records requests |
| `DASHBOARD_ARCHIVE_MAX_AGE` | none | unset (`3d`) | `1h` to `7d`; fixes how long archived requests are kept |
| `DASHBOARD_ARCHIVE_MAX_BYTES` | none | unset (`1GiB`) | `16MiB` to `1TiB` (bytes, or with `KiB`, `MiB`, `GiB` or `TiB`); fixes the archive's byte budget |
| `DASHBOARD_GEOIP_ENABLED` | `GEOIP_LOOKUP_ENABLED` | `true` | boolean; turns location lookups on |
| `DASHBOARD_UPDATE_CHECKS` | none | `on` | `on` or `off` (or another boolean); `off` makes no update check request at all; see "Update checks" |
| `DASHBOARD_GEOIP_LOCAL_DB_PATH` | `GEOIP_LOCAL_DB_PATH` | none | path of a local MMDB file, read only; see "GeoIP" |
| `DASHBOARD_GEOIP_RELOAD_INTERVAL` | none | `1m` | `10s` to `24h`; how often the file is checked for a replacement |
| `DASHBOARD_GEO_BREAKDOWN` | none | `true` | boolean; counts each country's requests by service and router for the Geography drill-down; needs a local MMDB file |
| `DASHBOARD_GEO_CITIES` | none | `false` | boolean; also counts regions and cities, kept at hour and day level; needs `DASHBOARD_GEO_BREAKDOWN` and a City database such as GeoLite2-City |
| `DASHBOARD_GEOIP_PROVIDERS` | `GEOIP_PROVIDER_URLS`, `GEOIP_PROVIDER_BASE_URL` | none | remote providers asked in order, such as `ipwhois,internetdata`, each optionally `kind=https://host`, or `none`; see "GeoIP" |
| `DASHBOARD_GEOIP_IP2LOCATION_KEY_FILE` | none | none (keyless) | absolute path of a file holding the IP2Location.io API key |
| `DASHBOARD_GEOIP_LOOKUP_TIMEOUT` | `GEOIP_LOOKUP_TIMEOUT_MS` (milliseconds) | `3.5s` | `250ms` to `15s`; one provider request |
| `DASHBOARD_GEOIP_LOOKUP_CONCURRENCY` | `GEOIP_LOOKUP_CONCURRENCY` | `10` | `1` to `64`; provider requests in flight |
| `DASHBOARD_GEOIP_LOOKUP_MAX_IPS` | `GEOIP_LOOKUP_MAX_IPS` | `256` | `1` to `2000`; addresses one batch may send to providers |
| `DASHBOARD_GEOIP_INTERNAL_CIDRS` | `GEOIP_INTERNAL_CIDRS` | none | comma-separated prefixes or addresses, such as `198.51.100.0/24`; treated as private and never looked up |
| `DASHBOARD_GEOIP_CACHE_TTL` | `GEOIP_LOOKUP_CACHE_TTL_MS` (milliseconds) | `1h` | `1s` to `24h`; how long a found place is kept |
| `DASHBOARD_GEOIP_UNKNOWN_CACHE_TTL` | `GEOIP_UNKNOWN_CACHE_TTL_MS` (milliseconds) | `5m` | `1s` to `24h`; how long an address no source knows is kept before it is asked again |
| `DASHBOARD_GEOIP_CACHE_MAX_ENTRIES` | `GEOIP_LOOKUP_CACHE_MAX_ENTRIES` | `10000` | `100` to `200000`; most addresses cached, the oldest going first |
| `DASHBOARD_AUDIT_RETENTION` | none | `365d` | `1d` to `3650d`; how long audit events are kept; see "Audit log" |
| `DASHBOARD_SETUP_TOKEN_FILE` | none | none | absolute path of a file holding the setup token (32 to 512 characters); see "First administrator" |
| `DASHBOARD_SECRET_KEY_FILE` | none | `secret.key` in the state directory, generated | absolute path of a file holding the key that encrypts authenticator secrets and notification destination secrets: base64 of 32 random bytes; see "Authenticator codes" |
| `ALERT_ALLOW_PRIVATE_WEBHOOKS` | none | `false` | `true` lets notifications reach private and local addresses and plain `http` URLs; see "Destinations" |
| `DASHBOARD_SESSION_IDLE_TIMEOUT` | none | `12h` | 5m to 30 days, at most `DASHBOARD_SESSION_MAX_AGE`; a session not used this long ends |
| `DASHBOARD_SESSION_MAX_AGE` | none | `720h` (30 days) | 1h to 8760h; a session ends this long after sign-in |
| `DASHBOARD_COOKIE_SECURE` | none | `auto` | `auto` (Secure over HTTPS, seen on the connection or in `X-Forwarded-Proto`), `always`, `never` |
| `DASHBOARD_TRUSTED_PROXIES` | none | none (no proxy trusted) | comma list of CIDR ranges or addresses; `X-Forwarded-For` from these peers names the client for sign-in limits and session records; see "Behind a reverse proxy" |
| `DASHBOARD_FORWARDED_USER_HEADER` | none | unset (off) | a header such as `Remote-User` that a trusted proxy sets to the signed-in user's name; needs `DASHBOARD_TRUSTED_PROXIES`; see "Behind a reverse proxy" |
| `DASHBOARD_OIDC_ISSUER` | none | unset (off) | the OpenID Connect provider's issuer URL; every other `DASHBOARD_OIDC_` setting needs it |
| `DASHBOARD_OIDC_CLIENT_ID` | none | none | required with an issuer |
| `DASHBOARD_OIDC_CLIENT_SECRET_FILE` | none | unset (public client, PKCE only) | absolute path to a file holding the client secret; never read from the environment |
| `DASHBOARD_OIDC_SCOPES` | none | `openid,profile,email` | comma-separated; `openid` is always sent |
| `DASHBOARD_OIDC_GROUPS_CLAIM` | none | `groups` | the ID token claim that lists the user's groups |
| `DASHBOARD_OIDC_ROLE_MAP` | none | unset | `group=role` pairs separated by commas, roles `viewer`, `operator`, `admin`; when set, a user's role follows the groups at every sign-in |
| `DASHBOARD_OIDC_AUTO_CREATE` | none | `false` | create a viewer at the first sign-in of a provider account no user is linked to |
| `DASHBOARD_PUBLIC_URL` | none | none | required with an issuer: the dashboard's address with its base path, such as `https://dashboard.example.com/logs` |
| `DASHBOARD_OIDC_MOBILE_REDIRECTS` | none | unset | comma-separated app redirects a mobile sign-in may return to: `https` URLs or private-use schemes in reverse-DNS form |

Logs are JSON lines on stdout. Keys that look like credentials
(authorization, cookie, token, password, secret, api key) are written as
`[redacted]`. Access logs leave out the query string.


## Behind a reverse proxy

The dashboard works behind Traefik's `basicAuth`, Pangolin, Authelia,
Authentik and other proxies. What a proxy sends is believed only as far as
these rules go:

- **Proxy credentials are never an identity.** `Authorization: Basic ...`
  belongs to the proxy. Pangolin's `P-Access-Token-Id` and `P-Access-Token`
  headers and its `p_token` query parameter are not read. Behind a Basic Auth
  proxy, API tokens go in `X-TLD-Token`; the browser keeps its session
  cookie. None of these values is logged: the access log records the path
  without its query, and no header.
- **Forwarded headers count only from trusted proxies.** Set
  `DASHBOARD_TRUSTED_PROXIES` to the proxy's address or network (in Docker,
  the network Traefik shares with the dashboard, such as `172.18.0.0/16`).
  The client is then read from `X-Forwarded-For`, from the right, past every
  trusted hop; entries a client wrote itself are ignored. Without the
  setting every caller counts as its connection's address, so all callers
  behind one proxy share one sign-in limit.
- **A forwarded user is optional.** With `DASHBOARD_FORWARDED_USER_HEADER`
  (for example `Remote-User`, which Pangolin, Authelia and Authentik send),
  a request from a trusted proxy that carries no API token and no session
  is signed in as the enabled local user of that name. No account is
  created; the user's own role and agent access apply. Such a request has
  no session, so it can't manage API tokens, its password or its
  authenticator. Make sure the proxy replaces any copy of the header a
  client sends.
- **The base path and scheme come from configuration.** `DASHBOARD_BASE_PATH`
  sets the subpath; `X-Forwarded-Prefix` and `X-Forwarded-Host` are not
  read. `X-Forwarded-Proto: https` can only add `Secure` to the session
  cookie (see `DASHBOARD_COOKIE_SECURE`), never remove it.
- **Nothing from the client reaches an agent.** Requests to agents are
  built from an allowlist: `Accept`, `Last-Event-ID`, `User-Agent`,
  `X-Request-Id` and the agent's own credential in `X-Agent-Token`. Cookies,
  `Authorization`, Pangolin headers and `X-Forwarded-*` are never copied, so
  a proxy in front of an agent can own `Authorization`.

## v4 state and v3 data

v4 keeps its own state in `DASHBOARD_STATE_DIR` and never shares files with
v3. At start, before anything else is opened, the server:

1. Resolves the state directory (absolute path, symbolic links, device and
   inode) and refuses to start, with exit status 2 and a message naming
   `DASHBOARD_STATE_DIR`, when it is the data directory itself, holds it,
   reaches a v3 file (`dashboard.db` and its `-wal`, `-shm` and `-journal`
   files), or overlaps the agent's `<data dir>/v4/agent`.
2. Looks for those v3 files by name only. It never opens, reads, renames or
   changes them.
3. Creates the state directory with mode `0700` if needed and, the first
   time only, writes `state.json` (format version, service, install ID,
   creation time and whether v3 data was found). Starts that run at the
   same time take turns through `state.lock`, so only one writes it. Later
   starts reuse the file as it is.
4. When v3 data is present, logs one warning with the migration notice on
   the first start, and an info line on later starts.

If the directory can't be created or written (read-only mount, full disk,
wrong owner) or `state.json` is unreadable, the server keeps running but
`GET /api/v1/health/ready` answers `503` with a `state` check that names
the problem. A damaged `state.json` is never replaced automatically: move
it aside by hand once you have looked at it.

## State store

Once the state directory is ready, the server opens its store: by default
the SQLite database `dashboard.db` in that directory, or PostgreSQL when
`DASHBOARD_STORE=postgres` (see "PostgreSQL" below). It holds agents, each user's selected
agent, alert destinations, rules with their parameters, delivery history,
threshold state, metric snapshots and server settings. The v3 database is
never opened and nothing is imported from it.

- The database runs in WAL mode with foreign keys on, a 5 second busy
  timeout and full sync. One connection writes; up to four read.
- Schema changes are embedded in the binary and applied forward only, one
  transaction each, at start. Two starts on the same directory take turns.
- The first start records the install ID from `state.json` in the database
  and writes `store.json` beside it. A later start refuses the database,
  and leaves it as it is, when its install ID differs, when a newer release
  has changed its schema, or when `store.json` says a database existed and
  `dashboard.db` is gone. It never creates an empty database in its place.
- When the store can't be opened, the server keeps running and
  `GET /api/v1/health/ready` answers `503` with a `store` check that names
  the problem without a path.

Keep the state directory on local storage. SQLite in WAL mode does not
work safely on a network file system.

### PostgreSQL

Set `DASHBOARD_STORE=postgres` and give the database in
`DASHBOARD_DATABASE_URL`, or in a file named by
`DASHBOARD_DATABASE_URL_FILE` (a secrets mount; the file wins). Nothing
else changes how the dashboard behaves: both engines pass the same store
contract and are at the same schema version.

- PostgreSQL is used only when chosen. A URL given while the store is
  SQLite, or PostgreSQL chosen without a URL, stops the start with exit
  status 2, and so does a URL file that can't be read or a URL that can't
  be parsed. The dashboard never falls back to SQLite.
- Transport security is `sslmode=verify-full` unless the URL or
  `PGSSLMODE` names another mode. The start log names the mode, schema and
  pool size, never the URL or password.
- Every table lives in `DASHBOARD_DATABASE_SCHEMA` (default `public`), which
  is created when missing. The database user needs to create tables there,
  and the schema too if it does not exist yet. Schema changes are applied
  forward only, one transaction each, under a PostgreSQL advisory lock for
  that schema, so dashboards that start together take turns.
- An unreachable database is retried with a growing pause for up to
  `DASHBOARD_DATABASE_STARTUP_TIMEOUT`, then readiness fails with the
  `store` check; a wrong password or a refused login is not retried. If the
  database goes away later, calls fail as unavailable and readiness turns
  false; the pool reconnects once it is back, without a restart.
- The first start records the install ID in the schema and writes
  `store.json` in the state directory. A later start refuses a schema that
  belongs to another install or was changed by a newer release, and refuses
  an empty schema once `store.json` records a database, so pointing the URL
  at the wrong database never starts an empty dashboard.
- A state directory belongs to one engine. Switching between SQLite and
  PostgreSQL is refused, since v4 does not move data between engines. The
  dashboard keeps running but unready, as for every state it can't use:
  liveness answers `200`, readiness answers `503` and its `store` check says
  that the directory belongs to the other engine. Nothing in the directory
  is changed. Set `DASHBOARD_STORE` back, or use a new state directory, and
  restart.

Tests: the PostgreSQL suite needs two disposable servers and is never
skipped. `scripts/postgres-test.sh run` starts them in Docker, runs the
server tests and removes them; `scripts/check.sh go` starts them on its own
when `TLD_TEST_POSTGRES_DSN` is not set.

## First administrator

A new installation has no accounts, and no visitor ever becomes an
administrator by arriving first. Until the first administrator exists, every
v1 operation except `GET /api/v1/health/live`, `GET /api/v1/health/ready`,
`GET /api/v1/version`, `GET /api/v1/settings/client` and `/api/v1/setup`
answers `403 setup_required`, sign-in and the log stream included. If the
store is not open, those operations answer `503 unavailable` instead.

Whoever controls the installation reads the single-use setup token and
sends it once:

1. On a start with setup not done, the server writes 32 random bytes,
   base64url-encoded, to `setup-token` in the state directory with mode
   `0600`, and logs only the file's path. A restart reuses the file, and
   writes a new token only when the file is gone.
2. For orchestrated installs, `DASHBOARD_SETUP_TOKEN_FILE` names a file
   holding a token of your own (for example a mounted secret). No token is
   generated then, and the server never changes or removes that file. A
   missing or too short file stops the start with exit status 2.
3. `POST /api/v1/setup` with `{"setupToken", "username", "password"}`
   (password at least 15 characters and at most 1024 bytes) creates the
   administrator. The token is
   compared in constant time and is never read from the query string or
   written to the log. Attempts are limited to 5 a minute per client address
   and 20 a minute in all. The password is stored as an argon2id hash
   (19 MiB, 2 iterations, 1 thread).
4. The administrator and the completion are written in one store
   transaction, so of many requests at once exactly one succeeds and the
   others get `409 setup_completed`. The generated `setup-token` file is
   then deleted; if deleting fails, the stored completion still refuses the
   token. After setup no token is generated, and a leftover `setup-token`
   is removed at start.

The administrator then signs in as "Accounts and sign-in" describes.

## Accounts and sign-in

Once setup is done, every operation except the probes, the version, client
settings, setup, the sign-in methods and sign-in needs a signed-in session
and answers `401 unauthorized` without one. Authenticated answers carry
`Cache-Control: no-store`.

- **Sign-in**: `POST /api/v1/sessions` with `{"username", "password"}`. An
  unknown user, a wrong password and a disabled account all get the same
  `401`, and an unknown user costs the same password check. Attempts are
  limited to 10 a minute per client network (the /24 of an IPv4 address,
  the /48 of an IPv6 one) and 5 a minute per username; from the third
  failure in a row for one username each failed answer waits 250 ms,
  doubling up to 4 s. Behind a reverse proxy every caller shares the
  proxy's network until trusted proxies are configurable. The log names
  the client network of a refused sign-in, never the username.
- **Sessions**: sign-in sets a cookie holding a 256-bit random secret. The
  store keeps only its SHA-256, with the user, the client network and the
  user agent. A session ends after `DASHBOARD_SESSION_IDLE_TIMEOUT` unused
  (use is recorded at most once a minute) or `DASHBOARD_SESSION_MAX_AGE`
  after sign-in. A new sign-in ends the session the browser came with.
  Ended sessions are deleted a day later.
- **Cookie**: `tld_session`, `HttpOnly`, `SameSite=Lax`, `Path` set to the
  base path, kept by the browser until the session's maximum age. Over
  HTTPS it is `Secure`, and at the root it is named `__Host-tld_session`,
  which browsers only accept from the site itself over HTTPS.
- **Cross-site requests**: a request that changes state and comes from a
  browser on another origin (by `Sec-Fetch-Site` or `Origin`) answers
  `403 forbidden`. Tools that send neither header are not affected.
- **Passwords**: at least 15 characters (8 once the account has an
  authenticator) and at most 1024 bytes, with no rules on character
  kinds. They are stored as argon2id hashes (19 MiB, 2 iterations, 1
  thread), at most 2 to 4 computed at once; a hash stored with other
  settings is redone at the next sign-in. `POST /api/v1/me/password` with
  `{"currentPassword", "newPassword"}` changes the caller's password and
  ends the caller's other sessions.
- **Users**: administrators list, create, change, disable and delete users
  under `/api/v1/users`. A new user is a `viewer` unless a role is given,
  with no agents and no grants. Changing a user's password or role, or
  disabling it, ends all of its sessions. The last enabled administrator
  can't be demoted, disabled or deleted (`409 conflict`).
- **Roles, permissions and agents**: every operation needs the permission
  its `x-permission` names in `api/openapi.yaml`, and the roles hold the
  permissions `x-permissions` lists for them (`GET /api/v1/roles` shows
  them): a `viewer` reads its agents' logs without sensitive details,
  summaries, locations and alerts; an `operator` also manages alert rules
  and reads notification destinations; an `admin` also manages users,
  agents, log files, notifications and settings. `logs:read-sensitive`
  and `logs:export` belong to no role: an administrator grants them, to
  any user including itself, with `grants`. Administrators see every
  agent; other users see the agents in their `agentAccess`, either a list
  or `all`. An agent the caller may not see answers `403 forbidden`
  whether or not it exists, and a missing permission answers `403` with
  the permission's name. A change of agents or grants applies from the
  user's next request. The server generates its route table from the
  contract (`go generate ./internal/policy`) and refuses to start when an
  operation it serves has no permission.
- **Device sessions**: `GET /api/v1/sessions` lists the caller's sessions
  with their kind (`web` or `device`), device label, client network and
  user agent, the current one marked. `DELETE /api/v1/sessions/{id}` ends
  one, `DELETE /api/v1/sessions` ends every one but the current.
  Administrators list a user's sessions with
  `GET /api/v1/users/{userId}/sessions` and end one with
  `DELETE /api/v1/users/{userId}/sessions/{sessionId}`.
- **API tokens**: for scripts and the CLI. `POST /api/v1/me/tokens` with
  `{"name", "scopes", "agentIds"?, "expiresInDays"?}` answers the token
  once, in `token`; it reads `tld_<id>_<secret>` and the store keeps only
  the SHA-256 of the 256-bit secret. Scopes are permission names the
  caller holds now; on every request the token may use only the scopes
  its owner still holds, so demoting the owner takes rights away from
  its tokens at once. `agentIds` limits a token to those agents. A token
  lasts 90 days unless `expiresInDays` (1 to 365) says otherwise. Send it
  as `Authorization: Bearer <token>`, or in `X-TLD-Token` when a Basic
  Auth proxy owns the `Authorization` header: Basic credentials are never
  an identity here, and two different tokens in the two headers answer
  `401 token_conflict`. A request with a token is decided by the token
  alone. Token requests without a session cookie are not checked as
  cross-site, since no browser sends one by itself. `GET /api/v1/me/tokens`
  lists the caller's live tokens without secrets and
  `DELETE /api/v1/me/tokens/{id}` revokes one. Listing, creating and
  revoking tokens, and the session operations, need a session: a token
  can't make another token or hide itself. Disabling or deleting a user
  revokes its tokens for good.
- **Recovery**: with access to the installation, run
  `dashboard admin reset-password --user NAME` with the server's
  environment (for example `docker exec` into the container). It prints a
  new random password once and ends all of that user's sessions. It is
  never served over HTTP.

## Authenticator codes

Any user can protect sign-in with an authenticator app (RFC 6238 codes: 30
seconds, 6 digits, SHA-1, which every common app reads) and ten recovery
codes. SMS and email codes are not offered.

- **Enroll**: `POST /api/v1/me/totp` with `{"password"}` returns the secret
  once, as base32 text and as an `otpauth://` URI for a QR code. Within 30
  minutes, `POST /api/v1/me/totp/confirm` with `{"totpCode"}` from the app
  turns it on and returns ten recovery codes, once; the caller's other
  sessions end. An authenticator already in use stays in use until a new
  one is confirmed.
- **Sign in**: for an account with an authenticator, a right password
  answers `202` with a short-lived challenge cookie, and
  `POST /api/v1/sessions/second-factor` with `{"totpCode"}` or
  `{"recoveryCode"}` finishes within five minutes, from the same client
  network. Sending the code with the password finishes in one request. A
  code is accepted once: a later code for the same or an earlier 30-second
  step is refused. Five wrong codes end the challenge; codes are also rate
  limited per client network (10 a minute) and per account (5, then one
  every 30 seconds).
- **Recovery codes**: 16 letters and digits each (80 bits), stored only as
  SHA-256 hashes, each usable once. `GET /api/v1/me/totp` shows how many
  are left and when one was last used. `POST /api/v1/me/recovery-codes`
  with a current `{"totpCode"}` replaces them all.
- **Remove**: `POST /api/v1/me/totp/disable` with the password and a
  current code. The password must then be at least 15 characters. An
  administrator can remove another user's authenticator with
  `DELETE /api/v1/users/{userId}/totp`, which also ends that user's
  sessions.
- **Secret key**: secrets are stored encrypted with AES-256-GCM. The key is
  never in the database: it is `secret.key` (mode 0600) in the state
  directory, generated at the first start, or the file
  `DASHBOARD_SECRET_KEY_FILE` names (create one with
  `openssl rand -base64 32`). Keep the key with your backups: a database
  restored without it can't check authenticator codes, and
  `/api/v1/health/ready` fails its `secret_key` check while any stored
  secret can't be read. Codes are never skipped for a missing key; recovery
  codes still work, and an administrator can reset the authenticator.

## Audit log

The server keeps an append-only record of sensitive account, credential and
permission changes: setup, sign-in and sign-out, refused sign-ins, password
changes and resets, authenticator enrollment, removal and reset, recovery
code use and regeneration, OpenID Connect sign-in and linking, session and
API token revocation, token creation, users created, disabled, enabled,
deleted or given a new role, agents and permissions granted or removed, and
retention settings, the raw archive's exports, settings changes and purges,
and agents registered, changed, deleted, imported or exported. Each event says who acted (a user, a user through an
API token, the setup token, or an unknown caller), what it did, to which
user, session, token or setting, when, with what outcome, the request ID and
the caller's network (a /24 or /48, never the full address). Details are a
fixed set of typed fields per action, such as the new and old role; no
password, token, code, cookie, header or request body is ever stored.

A change is written in the same database transaction as its audit event:
when the event can't be stored, the change fails too. The raw archive's and
agent management's events are written just after their change; one that
can't be stored goes to the server log as an `audit` line. Refused sign-ins
change nothing and are written on their own, at most 20 at once and then
one every 6 seconds, so a flood can't fill the disk; the next one written
counts those left out in `suppressed`.

Administrators (permission `audit:read`) read the log at
`GET /api/v1/audit-events`, newest first, with `cursor` and `limit` (at
most 1000) and the filters `actorId`, `action`, `targetKind`, `targetId`,
`from` and `to`. Nothing changes or deletes one event: SQLite and
PostgreSQL refuse every `UPDATE` of the table, and on PostgreSQL an
operator can also take `UPDATE` away from the server's role
(`REVOKE UPDATE ON audit_events FROM <role>`). Events older than
`DASHBOARD_AUDIT_RETENTION` (365 days by default) are deleted every hour,
1,000 at a time.

## OpenID Connect sign-in

Optional, and off unless `DASHBOARD_OIDC_ISSUER` is set. The dashboard is
an OpenID Connect relying party with the authorization code flow and PKCE
(S256). Register `DASHBOARD_PUBLIC_URL` followed by
`/api/v1/auth/oidc/callback` as the client's redirect URI, and
`DASHBOARD_PUBLIC_URL` followed by `/` as its post-logout redirect.

- **Provider down**: discovery runs in the background and retries with a
  doubling wait up to 5 minutes. Until it succeeds `GET
  /api/v1/auth/methods` answers `oidc.available: false`, the start answers
  `503`, and local sign-in works as before: keep a local administrator as
  the way in when the provider is away.
- **Web**: `GET /api/v1/auth/oidc/start?returnTo=/path` sends the browser
  to the provider with a fresh state, nonce and PKCE challenge, kept
  server-side for 10 minutes by their SHA-256, and a short-lived
  `tld_oidc` cookie that ties the sign-in to this browser. The callback
  takes the state once, checks the cookie, exchanges the code with the
  PKCE verifier and checks the ID token's signature, issuer, audience,
  expiry and nonce. It then sets the session cookie and returns to
  `returnTo`, which must be a path under the base path. A refusal returns
  there with `oidc_error` set to `access_denied`, `not_linked`,
  `link_conflict` or `sign_in_failed`.
- **Accounts**: a provider account is bound to a user by issuer and
  subject, never by email. With `DASHBOARD_OIDC_AUTO_CREATE=true` an
  unknown account becomes a new `viewer` with no agent access, named after
  its preferred username or email (a taken name gets a random suffix, so
  no existing user is taken over); otherwise it is refused. A signed-in
  user links a provider account with `intent=link` on the start URL. Users
  created this way have no local password until an administrator sets one.
- **Roles**: with `DASHBOARD_OIDC_ROLE_MAP` the role follows the groups at
  every sign-in: the highest mapped role, or `viewer` when no group maps.
  A change that would demote the last enabled administrator refuses the
  sign-in instead.
- **Mobile app**: the app opens
  `/api/v1/auth/oidc/start?client=mobile&appChallenge=<S256>&redirect=<allowed redirect>&appState=<value>`
  in the system browser. After the provider, the dashboard redirects to the
  app with a single-use `app_code` valid for 60 seconds, never a session
  token. The app posts `{appCode, appVerifier, deviceName}` to
  `/api/v1/auth/mobile/exchange` and gets a device session token once.
- **Sign-out**: `POST /api/v1/auth/oidc/sign-out` ends the session and
  returns the provider's end-session URL, with `client_id` and the
  post-logout redirect, for the browser to open; `null` when the provider
  has none or the user has no provider account.
- **Logs**: no client secret, code, state, token or app code is logged or
  stored in the clear.

A disposable Dex provider for the integration test is in `test/oidc/`:

```sh
docker compose -f test/oidc/compose.yml up -d --wait
OIDC_TEST_ISSUER=http://127.0.0.1:5556/dex go test -race -count=1 -tags integration -run TestOIDCRealRedirects ./internal/identity/
docker compose -f test/oidc/compose.yml down -v
```

## Summaries

Every ingested record is added to its agent's summary of the minute it
happened in (by its timestamp; a record without one counts in the minute it
arrived), and in the same transaction to the hour and the UTC day that
minute belongs to. A summary holds the request count, answers per status
group (1xx to 5xx and other), bytes received and sent, latency
distributions of the total time and the backend time, counts per log format
and of records without a timestamp, and top lists of status codes, routers,
services, hosts, entry points, paths, client families and countries. It
holds no client address, query string or header value: paths are cut at
`?` and `#`, and the `User-Agent` header becomes a family such as Firefox,
curl or Googlebot.

- **Exact merges**: counts add up, and latencies are histograms with
  logarithmic bins 2 percent wide, so p50, p95 and p99 of any number of
  merged minutes, hours, days and agents are within 1 percent of the exact
  nearest-rank value. Percentiles are never averaged. A record that arrives
  late still lands in its own minute, hour and day, and a replayed batch is
  refused with its progress, so nothing counts twice.
- **Bounded top lists**: each list keeps at most 1,000 values per row and
  counts the rest as other; a record without the value (a common log line
  has no router) counts as `not_available`. Lists in the API add `top`
  entries and `otherRequests`, which always add up to the total. Countries
  are `unknown` until the location packets fill them in.
- **Missing is not zero**: while an agent's ingestion is connected it
  records coverage every 30 seconds, and each committed batch does too. A
  bucket no selected agent was ingesting during has `null` values; a quiet
  bucket during ingestion has `0`. A bucket that overlaps a recorded ingest
  gap, was only partly covered or ended less than 10 seconds before the
  last coverage is `complete: false`, and so is the interval.
- **Reads**: `agentId` (repeated, up to 100) selects agents; without it
  the read covers every agent the caller may see. A named agent the caller
  may not see refuses the whole request with 403, and so does a caller who
  sees no agent. `from` defaults to an hour before `to`, which defaults to
  now; the interval is widened to whole buckets. `bucketMs` is one of 1, 5
  and 15 minutes, 1 hour and 1 day, by default the narrowest giving at most
  500 buckets; minute rows serve buckets up to 15 minutes, hour rows 1
  hour and day rows 1 day. The client address list is empty, with every
  request counted as other, because summaries keep no addresses.
- **Size**: a minute row of a busy agent is about 28 to 31 KB, most of it
  the paths list (measured at 100, 1,000 and 10,000 requests per second with
  20,000 distinct paths); PostgreSQL compresses it to about 11 to 13 KB.
- **Retention** (#212): minute rows are kept 7 days, hour rows 90 and day
  rows 365 by default. An administrator changes this with
  `PATCH /api/v1/settings/retention`; a `DASHBOARD_RETENTION_` variable
  fixes its value instead (the API then answers 409 for it). Minute rows
  can't be kept longer than hour rows, nor hour rows longer than day rows.
  Every 10 minutes, starting a minute after start, old rows are deleted in
  batches of 500 with a 50 ms pause between them: minute rows before the
  whole hour of the cutoff, hour and day rows before its UTC day, and
  coverage as long as day rows. A minute or hour row goes only while the
  wider row holding its counts exists, so hour and day totals never change.
  A stopped cycle resumes at the agent it was on. A change takes effect at
  the next cycle. `GET /api/v1/settings/retention` reports from when each
  level holds data, and a read whose interval starts before a level's
  cutoff reads the next wider level, with buckets at least that wide; the
  answer's `interval.granularity` names the level read.
- **Disk use**: measured over two agents with the defaults, the minute rows
  dominate: about 84 MB a day on SQLite and 32 to 38 MB on PostgreSQL at
  100 and 1,000 requests per second with 20,000 distinct paths, so about
  750 MB on SQLite and 400 to 450 MB on PostgreSQL in steady state. Fewer
  distinct paths make rows much smaller. Plan the volume for backups too.

## Raw archive

The raw archive keeps individual requests so they can be searched and
exported. It is **off by default**: summaries, alerts and the live log
stream never need it. An administrator turns it on with
`PATCH /api/v1/settings/archive` (`{"enabled": true}`), or the environment
fixes it with `DASHBOARD_ARCHIVE_ENABLED`; every change is audited.

- **What is stored**: time, agent, method, host, path without the query
  string, status, duration, response size, service, router and entry
  point. Headers, the user agent, the referer, TLS details, the backend
  address and basic auth user names are never stored. The client address is
  stored only when `clientAddress` is `truncated` (its /24 for IPv4, /48 for
  IPv6) or `full`; the query string only when `storeQueryString` is on, and
  then with every value replaced by `[redacted]`. A request is redacted
  before anything is written, in the ingest batch's transaction, so it is
  archived exactly once.
- **Budgets**: requests are kept `maxAgeMs` (3 days by default, 7 at most)
  and within `maxBytes` (1 GiB by default), whichever is reached first; the
  oldest go first. A request is about 190 to 200 bytes as the budget counts
  it; on disk that is about the same on SQLite and about 1.6 times as much
  on PostgreSQL. A cleanup runs every minute, and a second after the archive
  fills, in batches of 500 with a 50 ms pause; past the byte budget it
  brings the archive down to 90 percent of it.
- **Full or short of disk**: while the archive is at its byte budget, or
  free space on the SQLite volume is at the reserve kept for the
  dashboard's own state (the larger of a tenth of the volume and 256 MiB),
  new requests are dropped and counted (`droppedRecords`), and summaries
  and the live view go on. A write that fails is rolled back on its own and
  the ingest batch still commits. The optional `archive` readiness check
  reports free space within 25 percent of the reserve, a paused archive and
  failing writes; it never makes the server unready.
- **Search**: `GET /api/v1/agents/{agentId}/archive/records` needs the
  `logs:read-sensitive` grant, which no role holds, and the agent. Filters
  are `from`, `to`, `status` (`404` or `5xx`), `method`, `host`, `service`,
  `router`, `pathPrefix` and `clientIp`; pages are newest first, at most
  1,000 records, with a cursor bound to the agent and the filters (no
  offsets). Each page says the range the agent's archive can search and the
  archive's status. A search times out after 10 seconds. Answers are never
  cached for anyone else (`no-store`, `Vary: Cookie, X-API-Key`).
- **Export**: `GET .../archive/records/export` needs the `logs:export`
  grant, streams NDJSON or CSV of at most 100,000 records
  (`X-Export-Truncated` says when more matched), leaves the query string
  out unless the caller also holds `logs:read-sensitive`, and is audited.
- **Turning it off and purging**: turning it off stops new requests at
  once; stored ones stay until they expire, or until
  `DELETE /api/v1/settings/archive/records?confirm=purge` deletes
  everything archived before it, in the background (resumed after a
  restart).
- **Audit**: settings changes, purges and exports are written to the
  audit log (who, what, which agent, which filters but not their values);
  see "Audit log".

## Alerts

Alert rules are evaluated on the server, from the stored summaries, with
or without a browser open (#122, #155). A rule keeps the v3 fields: a
trigger (`threshold`, `interval` or `daily_summary`), a window of 1 to
1,440 minutes, `any` or `all` thresholds, and up to 16 parameters. The
threshold parameters are `error_rate` (answers of 400 or more, percent),
`response_time` (mean in ms, with p95 and p99), `request_count`,
`request_rate` (per second), `parser_unknown_ratio` and
`parser_error_ratio` (percent of the lines read); the `top_` parameters are
lists a report shows. Summaries keep no client addresses, so `top_ips` and
`top_client_ips` report `client_ips_not_stored`, and `top_request_addresses`
reports `not_summarized`.

Every dashboard process runs the scheduler; a lease in the store lets one
of them evaluate at a time, and another takes over within 30 s of a crash.
Each rule's latest closed window is evaluated once, 10 s after it ends: a
threshold rule every minute, an interval rule at each interval counted
from midnight UTC, a daily summary at its time. The outcome and its alert
commit together, so a breach fires once, when it starts, and again only
after a window that is not breached; reports send each window.

- A window with missing input is `unknown`, never `ok` or `breached`, and
  neither raises nor ends a breach. A report still goes out and says it
  is incomplete.
- Windows that closed more than 5 minutes before any scheduler ran, as
  during an outage, are recorded as skipped and never sent; the rule's
  state counts them.
- `POST /api/v1/alerts/runs` queues a run and answers 202; another run
  while one is queued or running answers `409 alert_run_in_progress`. A run
  evaluates only windows not evaluated yet, so it never sends an alert
  twice.
- A rule on an agent needs access to that agent; creating, changing or
  running a rule over every agent needs access to every agent. Callers see
  only the state and test results of their agents.

### Delivery

Each alert's notifications are written to an outbox in the transaction
that commits the alert, one item per enabled destination of its rule, and
sent from there by a delivery worker that every process runs. A
notification reaches a destination at most once:

- An item is claimed by one worker at a time (on PostgreSQL with
  `FOR UPDATE SKIP LOCKED` and a lock per destination, on SQLite in its
  single write transaction), and one destination never has two sends at
  once. A worker runs up to 4 sends.
- A failed send waits 30 s, doubling to at most 15 minutes, with jitter
  and the receiver's `Retry-After` up to that cap, for at most 8 attempts;
  a refusal that will not change fails at once. An item still waiting after
  24 hours expires.
- A claim holds 2 minutes and a send 30 s. An item whose worker died
  before sending goes back to waiting; one whose worker died while sending
  becomes `uncertain` and is not sent again, unless its channel's receiver
  drops repeated idempotency keys. Every item has an idempotency key made
  from the rule, agent, window and destination.
- On shutdown a worker stops claiming, lets sends finish within 10 s,
  marks a send it cuts short `uncertain` and returns the rest.
- Waiting items of a deleted rule, or of a deleted or disabled
  destination, are cancelled.

Every attempt is kept with its outcome, a status class and an error with
URLs and tokens removed; no destination URL, token or payload is kept with
an attempt or logged.

### Alert history

`GET /api/v1/alerts/history` lists triggered alerts, newest first, read
from the alerts and their outbox items, and `GET
/api/v1/alerts/history/stats` counts them. Both need `alerts:read`
(viewers, operators and administrators, and API tokens holding it, as
mobile clients do) and cover only the agents the caller may see: naming an
agent the caller may not see answers 403, and so does a caller who sees no
agent.

- A page holds 50 alerts by default and at most 500 (v3's cap), with a
  cursor for the next one; a cursor only works with the filters it was
  issued for. Filters: `agentId` (repeatable), `ruleId` (a deleted rule's
  ID still works), `destinationType`, `status` and `from`/`to`. Without
  `from` the list reaches back to the oldest alert kept.
- Each alert has its rule's name at the time (kept after the rule is
  deleted), agent, trigger type, window, a one-line summary of what was
  measured, and its deliveries: destination name, type and redacted
  target, status (`pending`, `retrying`, `delivered`, `failed`,
  `uncertain` or `cancelled`), attempts and the class of the last failure
  (such as `5xx`, `timeout` or `expired`). No destination URL, token,
  notification body or error text is returned.
- An alert's `deliveryStatus` sums up its deliveries: `pending` while any
  waits or retries, then `uncertain`, then `failed` when any failed for
  good, `delivered` when the rest arrived, and `skipped` when it had no
  delivery (no enabled destination, or all cancelled).
- The statistics give v3's `total`, `failed` and `last24h` (alerts in the
  24 hours before `to`), with `delivered` in place of v3's `success`, plus
  `pending`, `uncertain` and `skipped`; they add up to `total`. Without
  `from` they cover the whole history kept. `deliveries` counts one row per
  alert and destination, as v3's history did.

Alert history is kept for 90 days by default
(`alertHistoryRetentionMs` in `GET` and `PATCH /api/v1/settings/retention`,
1 to 3,650 days, or `DASHBOARD_RETENTION_ALERT_HISTORY`, which fixes it).
The summary pruner deletes older alerts every 10 minutes, 500 at a time,
with their deliveries and attempts; an alert with a delivery still
waiting, retrying or being sent is kept until it ends. v3 never pruned its
history.

### Destinations

Notifications go to Discord webhooks, Telegram bots and generic webhooks
with the request bodies v3 sent, byte for byte, and to Slack incoming
webhooks and the Apprise API: Discord gets an embed from
`Traefik Log Dashboard` with mentions turned off, Telegram gets
`*title*` and the message in Markdown with link previews off, and a
generic webhook gets `title`, `message`, `timestamp` and `metadata` (the
rule, agent, window and metrics). Slack gets `text` with the title in
bold and `&`, `<` and `>` escaped, so no name can mention a channel or
make a link, and link previews off. Apprise gets `title`, `body`, type
`warning` and format `text` at its `/notify/<key>` endpoint, the one for a
configuration saved in Apprise, which then reaches the services that
configuration names (ntfy, Matrix, email and the others Apprise supports).
The message is v3's, written by the server; its time is in UTC. A request
gets 10 s.

- A destination's webhook URL or bot token is write-only. It is encrypted
  at rest with AES-256-GCM under the server's secret key (the one
  `DASHBOARD_SECRET_KEY_FILE` names, or `secret.key` in the state
  directory), bound to the destination, and never returned: the API shows
  whether one is set and a redacted target such as
  `https://discord.com/…/****`. A change that leaves it out keeps it.
  Without the key, destinations can't be saved and sends wait; while a
  stored secret is under another key, the optional `destination_secrets`
  readiness check fails.
- A webhook URL must be `https://`, with a host and no user name. A Slack
  destination takes its incoming-webhook URL; an Apprise destination takes
  the Apprise API's URL ending in `/notify/<key>` (behind any path prefix,
  with no query), and the URL is its secret like any other. A
  Telegram destination takes a bot token and a chat ID; messages go to the
  bot API's `sendMessage` with the chat in the query.
- Every connection is checked against the address it really reaches, for
  each address the host resolves to at that moment, so a name that
  resolved to a public address when it was saved and to a private one
  later is still refused. Loopback, private, link-local, unique-local,
  multicast, unspecified and reserved addresses (`0.0.0.0/8`,
  `100.64.0.0/10`, `192.0.0.0/24`, `198.18.0.0/15`, `240.0.0.0/4` and the
  NAT64 prefixes) are refused unless `ALERT_ALLOW_PRIVATE_WEBHOOKS=true`,
  which also allows `http`. The setting shows as the
  `alert_private_webhooks_allowed` readiness check. Redirects are never
  followed, and no proxy from the environment is used.
- 2xx is delivered; 408, 429, 5xx, timeouts and network errors are tried
  again, honoring `Retry-After`; a redirect or another 4xx fails at once.
  A generic webhook gets the outbox item's `Idempotency-Key` header, but a
  send cut off midway is not sent again, since nothing says the receiver
  honors it.
- `POST /api/v1/notifications/destinations/test` (an unsaved destination)
  and `POST /api/v1/notifications/destinations/{destinationId}/test` send
  v3's test message through the same checks, need `notifications:write`,
  are limited to 5 at once and then one every 12 s per user, and store
  nothing. A failed test answers `200` with `ok: false`, the receiver's
  status, and an error of `delivery_refused`, `delivery_unreachable`,
  `delivery_blocked`, `gateway_timeout` or `delivery_unusable`.
- Apprise answers `424` when some of its services failed; that fails at
  once like another 4xx, since sending again would repeat the message to
  the services that took it.

The agent's `/api/notify` relay, which sent to any URL a caller gave it, is
removed.

## Agent registry

The store's agents come from two places only: the environment, and users
who add them through the API. With nothing configured the registry is
empty; the server never makes up a default agent.

At every start, after the store opens and before anything is served, the
server makes the environment agents match the environment in one store
transaction. It adds and updates configured agents, and removes the
environment agents no longer configured, with every user's selection of
them and every grant of them. A removed agent is taken out of every
user's selection; nothing picks another one for them. Agents users added
are never changed or removed, and an environment entry whose ID belongs to
one stops the start. New agents get no grants: administrators see every
agent, and give other users access by hand. Environment agents can't be
edited or deleted through the API; only their status and last-seen time
change at run time. Tokens are stored as the agents' credentials and never
logged.

The v3 variables are read, one family only, in this order:

| Family | Variables | Agent IDs |
| --- | --- | --- |
| Numbered | `AGENT_<n>_URL` with `_NAME`, `_ID`, `_TOKEN`, `_LOCATION`, `_DESCRIPTION`, `_TAGS` (comma list) | `agent-env-<n>` |
| JSON | `DASHBOARD_AGENTS_JSON` (or `DASHBOARD_AGENTS`): an array of objects with `url`, `name`, `id`, `token`, `location`, `description`, `tags` | `agent-env-json-<n>`, counting from 1 |
| Single | `AGENT_API_URL` (or `AGENT_URL`), `AGENT_API_TOKEN` (or `AGENT_TOKEN`), `AGENT_NAME`, `AGENT_LOCATION`, `AGENT_DESCRIPTION`, `AGENT_TAGS` | `agent-env-default` |

An explicit ID is lower-cased, other characters become `-`, and
`agent-env-` is added in front when missing, so `AGENT_1_ID=Edge` is
`agent-env-edge`. Give agents explicit IDs to keep them across renames and
renumbering. The agent set with `DASHBOARD_AGENT_URL` joins the registry
under `DASHBOARD_AGENT_ID` as well.

Unlike v3, a setting that can't be used stops the start with a message that
names the variable: malformed or non-array JSON, an entry without a URL, a
token without a URL, a URL that is not `http` or `https` with a host or
that holds a user, query or fragment, a location other than `on-site` or
`off-site`, an ID longer than 64 characters, or two agents with one ID.
Other numbered variables without their `AGENT_<n>_URL` are ignored with a
warning.

## Managing agents

Administrators (and users granted `agents:write`) manage agents under
`/api/v1/agents`; everyone lists and reads the agents they may see. An
agent's token is write-only: `POST` and `PATCH` accept it, `PATCH` with
`"token": null` removes it, and every answer only says `tokenSet`. Agent
URLs are checked as for the environment (`http` or `https` with a host and
no user, query or fragment; trailing slashes dropped), and two agents may
not share a URL (`409 agent_url_exists`; scheme and host compare without
case). Each agent can be disabled, which stops its background health
checks until it is enabled again, and keeps `createdAt` and `updatedAt`;
health results don't change `updatedAt`. Every change made here reaches
the health checker and ingestion at once.

Every enabled agent is ingested from start to shutdown, each on its own:

- **Added**: ingestion starts at the end of the agent's log, before the
  request that added it is answered. Older records can be read in the log
  table but are not in the figures.
- **Disabled, or the dashboard restarted**: the position is kept.
  Ingestion goes on from there, so what was logged meanwhile is counted
  once, as long as the agent still has it.
- **New URL or token**: the same agent goes on from its position. When the
  URL leads to another agent, that agent is read from the end of its log
  and a `cursor_expired` gap is recorded.
- **Log moved or copied**: ingestion goes on from the same place in the
  copy. When the agent can't find that place, it goes on from the end of
  the log and a `cursor_expired` gap is recorded.
- **Deleted**: ingestion and open streams stop.
- The registry is also read again every 30 seconds, for changes made by
  another dashboard on the same PostgreSQL database.
- Two agents from the environment with one URL are both ingested, so their
  requests count twice; the start log warns about it.

- **Environment agents** are listed with `source: environment`; changing
  or deleting one answers `409 agent_env_managed`.
- **`DASHBOARD_AGENTS_ENV_ONLY=true`** refuses every change with
  `409 agents_env_only` (in a bulk call, per agent); reads, the export and
  selections still work.
- **Bulk** (`POST /api/v1/agents/bulk`) enables, disables or deletes up to
  100 agents in one transaction and reports each one; every agent named
  must be one the caller may see, or nothing changes and the answer is 403.
- **Export** (`GET /api/v1/agents/export`) is `{format: "v4", exportedAt,
  agents: [{name, url, enabled, description}]}`, ordered by number, with
  no tokens and no environment agents.
- **Import** (`POST /api/v1/agents/import`) takes up to 500 entries with
  `format` `v4` (an export) or `v3-browser` (the list v3 kept in the
  browser). An entry whose URL repeats a registered agent is a conflict:
  `onConflict: "skip"` (the default) reports it, `"replace"` gives that
  agent the entry's name, enabled and description, and its token when the
  entry has one. An agent from the environment is never replaced, and an
  entry that repeats an earlier entry is always reported. `dryRun: true`
  answers what the import would do and writes nothing. Every entry that is
  not created or replaced is in `skipped` with its index, code and the
  agent it conflicts with; nothing is dropped silently. Imported agents get
  IDs from the server; an entry can't name one.
- **Selection** (`/api/v1/me/agent-selection`) is each user's own, up to
  100 agents in order. Agents the user may no longer see are left out of
  the answer, and a deleted agent is taken out of every selection.

## Log stream

`GET /api/v1/agents/{agentId}/logs/stream` follows the access log of the
registered agent named in the path: one from the environment or one added
in Settings. An agent that is disabled answers `502 agent_disabled`, and an
ID nobody registered `404 not_found`. When an agent's URL or token changes,
its open streams end with an `error` event (`unavailable`) and the client
connects again.

- **Sign-in and access**: the caller must be signed in with a session or send
  an API token that holds `logs:read` (and names this agent, if it is
  limited to agents); without one the stream answers `401 unauthorized`, and without
  `logs:read` on the agent `403 forbidden`. An open stream checks again
  every 30 seconds and at once when the caller's role, agents, grants,
  account or sessions change; a caller that lost access gets `end` with
  reason `revoked` and no retry. The stream tests sign in with a
  disposable identity from `internal/testauth`, which is compiled only
  with `-tags testauth`; `TestReleaseBuildHasNoTestAuth`
  checks that a release binary does not contain it.
- **Events**: `log`, `checkpoint`, `end` and `error` as `api/events/`
  defines them. Each stream opens one request to the agent and translates
  the agent's v3 events; it closes that request within a second of the
  reader leaving.
- **Resume**: log and checkpoint frames carry a cursor as their `id`. Send
  the last one back as `Last-Event-ID` (or `?cursor=`) to resume after it;
  without one the stream starts at the end of the log. A cursor of another
  agent, or one the server did not issue, gets `400 cursor_invalid`.
- **Recent records**: with `?tail=N` (up to 5,000) a stream that has no
  cursor, or whose cursor expired, first sends the newest N records of each
  log file the agent follows. The server reads them over a second, short
  agent stream, so the agent needs one free slot in
  `TRAEFIK_LOG_DASHBOARD_STREAM_MAX_CLIENTS`; when the agent can't send
  them, the stream logs a warning and goes on with new records. A record is
  never sent twice on one connection, and ingestion never reads them.
- **Ends**: `end` with reason `timeout` when the agent's or the dashboard's
  time limit is reached, `server_shutdown` when the server stops, `revoked`
  when the caller lost access (above); `error`
  then a closed connection when the agent cannot be reached, stops sending
  for `DASHBOARD_STREAM_IDLE_TIMEOUT` or sends something unreadable. A `: ping`
  comment goes out every 15 seconds while nothing else does.
- **Before the stream opens**: an agent that refuses the dashboard's token
  or cannot be reached gives `502 agent_unreachable`, one with no stream route
  `502 agent_incompatible`, one with too many streams `503 unavailable`.

The v3 agent stream gives no source path, file generation or per-record
byte offset. Until the agent sends them, every record names the source
`access` (`access.log`, generation 1), its `offset` is an upper bound that
goes up through the stream, and its cursor resumes exactly by skipping
records after the batch it came from. In the first batch of a stream that
started at the end of the log, the cursor resumes after the whole batch.

## What happened to each v3 server setting

| v3 setting or behaviour | v4 |
| --- | --- |
| `PORT` | fallback for `DASHBOARD_LISTEN_ADDR`, deprecated: the agent reads `PORT` too, so one environment file with it gives both services one port |
| `DATA_DIR` and creating it | still read as the data volume; v4 writes only in `DASHBOARD_STATE_DIR` |
| Base path, base domain, demo page, intro, refresh, display limits, top items, trend window, agents-env-only, internal traffic filters | ported, table above |
| `DASHBOARD_DENSITY`, `UI_DENSITY` | retired; a set value logs a warning |
| `chartPalette`, `themeTokens` | retired; the web app owns its theme |
| `AGENT_<n>_*`, `DASHBOARD_AGENTS_JSON`, `DASHBOARD_AGENTS`, `AGENT_API_URL`, `AGENT_URL`, `AGENT_API_TOKEN`, `AGENT_TOKEN` and the other `AGENT_*` fields | read by the agent registry, see "Agent registry"; a setting that can't be used now stops the start instead of being skipped |
| `DASHBOARD_DEFAULT_AGENT_URL`, `defaultAgentConfigured` | not read; the server never makes up a default agent |
| Falling back to the first agent when the selected one is gone | retired; the user has no selected agent |
| Database setup and syncing agents from the environment | store, and "Agent registry" |
| Alerting schema and scheduler | evaluated on the server from summaries, see "Alerts" |
| `ALERTS_API_KEY` | retired; a set value logs a warning. Changing alerts needs a signed-in user or an API token with `alerts:write` |
| `ALERT_ALLOW_PRIVATE_WEBHOOKS` | kept, and now enforced on every connection instead of on the URL's text; see "Destinations" |
| `ALERT_SCHEDULER_INTERVAL_MS`, `ALERT_FETCH_LINES` | retired; a set value logs a warning. Each window is evaluated as it closes, from summaries, never from a log tail |
| `GEOIP_LOCAL_DB_PATH`, `GEOIP_LOOKUP_ENABLED` | ported, see "GeoIP" |
| `GEOIP_PROVIDER_URLS`, `GEOIP_PROVIDER_BASE_URL`, `GEOIP_LOOKUP_TIMEOUT_MS`, `GEOIP_LOOKUP_MAX_IPS`, `GEOIP_LOOKUP_CONCURRENCY` | ported, see "GeoIP". Unlike v3, ipwho.is is not asked unless named |
| `GEOIP_LOOKUP_CACHE_TTL_MS`, `GEOIP_UNKNOWN_CACHE_TTL_MS`, `GEOIP_LOOKUP_CACHE_MAX_ENTRIES` | ported, see "GeoIP" |
| `runtime-config.js` and static files | served by the Go server, see "Web app" below |
| API routes | added operation by operation against `api/openapi.yaml` |

## GeoIP

The dashboard locates client addresses from a local MMDB file named by
`DASHBOARD_GEOIP_LOCAL_DB_PATH` (or v3's `GEOIP_LOCAL_DB_PATH`). An
address the file knows is answered from it alone, with no network call.
The web app's `features.geography` is on when lookups are on and this
file is set, because the requests-by-country summaries read this file
only; whether the file loaded is shown by `GET /api/v1/geography/status`.

- **Files**: MaxMind GeoIP2 and GeoLite2 City or Country files, and other
  files in that layout such as DB-IP's, give the country, city and
  coordinates. IPinfo Lite files (`database_type` containing `ipinfo`)
  give the country only. Country codes are upper-case ISO 3166-1 alpha-2;
  a city or coordinates the file does not know are `null`, never `0`.
- **Read only**: the file is read into memory, at most 512 MiB, and is never
  written, renamed or removed, so a read-only mount works.
- **Updates**: every `DASHBOARD_GEOIP_RELOAD_INTERVAL` (one minute) the
  dashboard checks whether the file changed and loads the new copy while
  lookups go on. Replace the file by writing a new one beside it and
  renaming it over the old one, as `geoipupdate` does. A replacement that
  can't be read keeps the last good copy in use.
- **Problems never stop the start**: a missing, unreadable, invalid or
  oversized file leaves `GET /api/v1/geography/status` at
  `available: false`, and the optional `geoip` readiness check says why.
  Neither names the file's path; the server log does.
- **Lookups**: `POST /api/v1/geography/lookup` takes 1 to 100 addresses and
  answers each, in order and in its canonical form (RFC 5952 for IPv6, an
  IPv4-mapped address as IPv4), as `public` with what the file knows,
  `private` for loopback, private (RFC 1918), link-local, CGNAT
  (`100.64.0.0/10`), unique local (`fc00::/7`) and
  `DASHBOARD_GEOIP_INTERNAL_CIDRS` addresses, which are never looked up, or
  `unknown`. Both operations need `geography:read`.
- **Addresses**: a client address is read once, the same way on the server
  and in the web app: a bare IPv6 address keeps every group (#232), a port
  is dropped only after an IPv4 address or a bracketed IPv6 address, and an
  IPv6 zone is dropped. Host names, `unknown` and anything else that is not
  an address are never looked up. `api/testdata/geo/addresses.json` lists
  the cases both sides are tested against.
- **Cache**: answers are cached for `DASHBOARD_GEOIP_CACHE_TTL` (one hour),
  and an address no source knows for `DASHBOARD_GEOIP_UNKNOWN_CACHE_TTL`
  (five minutes), so it is not asked again on every refresh (#232). Callers
  that miss the same address at once share one lookup, the cache holds at
  most `DASHBOARD_GEOIP_CACHE_MAX_ENTRIES` addresses, and loading a new file
  empties it. The status gives its size, hits and misses.

### Remote providers

No remote provider is asked unless one is configured, and none is asked at
start. When `DASHBOARD_GEOIP_PROVIDERS` names providers, they are asked in
that order for public addresses the local file does not know:

| Kind | Service | Answers |
| --- | --- | --- |
| `ipwhois` | `https://ipwho.is` (v3's default), or another address with ipwho.is or ip-api.com field names | country, city, coordinates |
| `internetdata` | `https://api.internetdata.io` | mostly country only |
| `ip2location` | `https://api.ip2location.io`, keyless or with `DASHBOARD_GEOIP_IP2LOCATION_KEY_FILE` | country, city, coordinates |

- **Bounded**: one request per provider per address, no retries, a
  `DASHBOARD_GEOIP_LOOKUP_TIMEOUT` per request, a 64 KiB answer limit, no
  redirects, at most `DASHBOARD_GEOIP_LOOKUP_CONCURRENCY` requests in
  flight, at most `DASHBOARD_GEOIP_LOOKUP_MAX_IPS` addresses per batch, and
  15 seconds for a batch's remote work.
- **Cooldown**: two failures in a row, the last a 403, a 429, a 5xx, a
  timeout, a network error or an unreadable answer, pause a provider for
  five minutes; the next provider is asked instead. When every provider is
  paused, lookups answer `unknown` at once.
- **Never sent**: private, loopback, link-local, CGNAT, unique local and
  `DASHBOARD_GEOIP_INTERNAL_CIDRS` addresses. An address a provider did not
  know is not sent again until `DASHBOARD_GEOIP_UNKNOWN_CACHE_TTL` passes,
  and one batch's repeats of an address make one request. The key is
  never written to logs or errors; a key file that can't be read turns its
  provider off with a warning.
- **v3 settings**: without `DASHBOARD_GEOIP_PROVIDERS`, the URLs in
  `GEOIP_PROVIDER_URLS` (or `GEOIP_PROVIDER_BASE_URL`) are used, each read
  by the adapter its host needs. Set `DASHBOARD_GEOIP_PROVIDERS=none` to
  ask nobody.
- Check each service's terms before you turn it on: each one receives the
  client addresses it is asked about.

## Map basemap

The geography tab's map draws countries on a MapLibre basemap. By default
the visitor's browser loads OpenFreeMap's public styles and tiles
(`tiles.openfreemap.org`), which need no key or account. OpenFreeMap gives
no availability guarantee and asks that anyone embedding its public service
accepts its terms (https://openfreemap.org/tos/). Point
`DASHBOARD_MAP_STYLE_LIGHT` and `DASHBOARD_MAP_STYLE_DARK` at another style,
such as a self-hosted OpenFreeMap, and set `DASHBOARD_MAP_ATTRIBUTION` to its
credit. With `DASHBOARD_MAP_ENABLED=false` the map shows a built-in outline
of the land and loads nothing from outside the dashboard. When the browser
has no WebGL2, or the style or tiles cannot be loaded, the tab shows the
same outline with a note; the table above it always has the counts.

## Update checks

The dashboard reports whether a newer release, or a security fix, is out
(#227). At start, after a random wait of up to two minutes, and then every
12 hours it reads three public answers from GitHub, and nothing else:

1. `https://api.github.com/repos/hhftechnology/traefik-log-dashboard/releases/latest`,
   for the latest release's tag (drafts and pre-releases are refused);
2. that release's `release.json`, from
   `https://github.com/hhftechnology/traefik-log-dashboard/releases/download/<tag>/release.json`,
   checked against `api/release/release-manifest.schema.json`; the download
   may redirect only to `https://release-assets.githubusercontent.com`;
3. `https://api.github.com/repos/traefik/traefik/releases/latest`, shown on
   its own as the latest Traefik release, since upgrading Traefik is not
   part of this project's releases.

Each request carries only `User-Agent: traefik-log-dashboard-update-check`:
no query, cookie, token, instance ID, installed version, agent address or
log data. An answer is read up to 2 MiB. Nothing a release describes is
ever run, downloaded or applied; the web app shows actions as text to copy.
The requests use the proxy set by `HTTPS_PROXY`, if any.

A failed check (`unavailable`, `rate_limited`, `invalid_metadata`,
`redirect_refused` or `too_large`) keeps the last good result, which is
marked `stale` 13 hours after it was read. On GitHub's rate limit (429, or
403 with no requests left) the next check waits for `Retry-After` or
`X-RateLimit-Reset`, at least 15 minutes and at most a week.

`GET /api/v1/releases/status` (administrators, `settings:read`) gives the
installed dashboard release and each visible agent's last reported version,
the latest release with its minimum safe releases, tested Traefik, image
digests and compatibility notes, whether each is older than the minimum
safe release, and how the last check went. `POST /api/v1/releases/refresh`
(administrators, `settings:write`) checks at once and returns the same; it
is accepted 15 minutes after any check at the earliest, and answers `429`
with `Retry-After` and `details.retryAt` until then, and `409
update_checks_off` when checks are off. `GET /api/v1/versions` (any signed-in
user, `system:read`) gives the dashboard's version, API version and commit,
and the version and API version each agent the caller may see last
reported.

`DASHBOARD_UPDATE_CHECKS=off` turns the checks off: no request is ever made,
and the status says `disabled`.

## Web app

The server serves the production build of `dashboard/` (`pnpm run
build:client`, output in `dashboard/dist`) from `DASHBOARD_WEB_DIR`, at the
root or under `DASHBOARD_BASE_PATH`. One build serves any base path without
rebuilding: Vite builds with a relative base, and the server adds
`<base href="/your/path/">` to `index.html` once, at start.

| Path under the base | Answer | `Cache-Control` |
| --- | --- | --- |
| `/`, `/index.html` and any route of the app, such as `/settings/alerts` | `index.html` | `no-cache`, with an `ETag` |
| `/assets/...` | the hashed build file | `public, max-age=31536000, immutable` |
| other files, such as `/favicon.ico` | the file | `public, max-age=300` |
| `/runtime-config.js` | `window.__DASHBOARD_CONFIG__`, made from the settings above | `no-store` |
| a missing file (`/assets/...` or a name with an extension) | plain `404`, never the app | `no-cache` |
| `/api/...` | the API; an unknown path gets the typed JSON `404` | `no-store` on errors |

`index.html` carries a `Content-Security-Policy` that takes scripts from
this server only, and it lets no other site show the dashboard in a frame
(`frame-ancestors 'self'`, with `X-Frame-Options: SAMEORIGIN` for older
browsers). The policy lets the page reach one outside place, the map: the
host of the default styles, any `https` (or `http`) host when
`DASHBOARD_MAP_STYLE_LIGHT` or `DASHBOARD_MAP_STYLE_DARK` names a style of
your own, and none with `DASHBOARD_MAP_ENABLED=false`.

With a base path such as `/logs`, the base itself redirects to `/logs/`,
paths outside it answer `404`, and the API answers under both `/api/` and
`/logs/api/`, so a reverse proxy can pass the prefix through or strip it for
API calls. Pages must reach the server with the prefix. `GET
/api/v1/settings/client` returns the same settings as `runtime-config.js`
in the contract's form; the script also carries the v3 names the current web
app reads. A missing build only logs a warning and leaves the API running;
an `index.html` with no `<head>`, or one that already has a `<base>`, stops
the start.

Run it from a checkout:

```bash
(cd dashboard && pnpm install --frozen-lockfile && pnpm run build:client)
cd server && DASHBOARD_WEB_DIR=../dashboard/dist DASHBOARD_BASE_PATH=/logs go run ./cmd/dashboard
```

## Container image

`dashboard/Dockerfile` has a `v4` target that holds this server and the
web build and nothing else: no Node runtime, npm, pnpm or `node_modules`.
The Go sources come in as a named build context, so build from the
repository root:

```bash
docker build -f dashboard/Dockerfile --build-context server=server \
  --build-arg VERSION=4.0.0-dev --build-arg REVISION="$(git rev-parse --short HEAD)" \
  -t traefik-log-dashboard:v4 dashboard
bash scripts/tests/image-node-free.test.sh traefik-log-dashboard:v4
```

This is the only dashboard image: the Node server and its image were
retired, so the final stage is the default target (`--target v4` still
names it).

The image is distroless static (Debian 13) and runs as user `65532`. The
web build is in `/app/web` (the `DASHBOARD_WEB_DIR` default) and `/data`
is an empty folder owned by that user, so a new volume mounted there is
writable. A volume a v3 image already wrote to belongs to root, and the v4
state folder cannot be created in it: the server starts with the `state`
readiness check failing until the volume is given to user `65532` (for
example `chown -R 65532:65532` on the volume, once).

The image has no shell, curl or wget. The binary checks its own health:

| Command | Does |
| --- | --- |
| `dashboard healthcheck` | `GET /api/v1/health/live` on this host's listen address (a wildcard address is reached on loopback, `DASHBOARD_BASE_PATH` doesn't matter); exit 0 on `200`, else 1 with one line on stderr |
| `dashboard version` | prints one line with the version and full revision the image was built with, the API version and the Go version, such as `dashboard v4.0.0 (revision <commit>, API 1.0.0-draft, go1.27.5)`; `dashboard version --json` prints the same fields as JSON |

The image's `HEALTHCHECK` runs `dashboard healthcheck`. In Compose:

```yaml
healthcheck:
  test: ["CMD", "/usr/local/bin/dashboard", "healthcheck"]
  interval: 30s
  timeout: 5s
  start_period: 10s
  retries: 3
```

In Kubernetes, use HTTP probes directly: liveness `GET /api/v1/health/live`
and readiness `GET /api/v1/health/ready` on port 3000, or an `exec` probe
with `["/usr/local/bin/dashboard", "healthcheck"]` for liveness.
