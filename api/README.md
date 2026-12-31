# API contract

`api/openapi.yaml` is the HTTP contract of the dashboard server (API v1). The
server and the clients are written to match it, so an API change starts here.

| File | What it is |
| --- | --- |
| `openapi.yaml` | The v1 contract (OpenAPI 3.1). |
| `redocly.yaml` | Lint rules for the contract. |
| `tools/lint.sh` | Lints the contract, checks the conventions below and runs the fixture check. |
| `tools/check-fixtures.sh` | Checks the fixtures and the legacy route map against the contract. |
| `fixtures/` | Example requests and answers for every operation (`fixtures/README.md`). |
| `events/` | JSON Schemas of the log stream events. |
| `fixtures/stream/` | Example stream responses, valid and invalid. |
| `tools/validate/` | Go module that checks the stream fixtures against the event schemas. |
| `legacy-routes.yaml` | Map of the v3 routes and the v1 operation that replaces each one. |
| `codegen.yaml` | oapi-codegen settings for the generated Go server code. |
| `legacy-types-map.md` | Map of the old web client's types and calls and what replaces each one. |
| `tools/compat.sh` | Fails a breaking contract change unless the rules in [Compatibility](#compatibility) allow it. |
| `tools/check-route-map.sh` | Checks that every v3 route the map replaces ends in a v4 operation the contract has. |
| `../scripts/build-contract.sh` | Builds the versioned contract artifact (see [Contract artifact](#contract-artifact)). |

## Checking the contract

```bash
bash api/tools/lint.sh            # or: scripts/check.sh contract
```

It needs Node 24, pnpm 12 and Python 3 with PyYAML. It runs Redocly CLI
2.92.0 through `pnpm dlx` with telemetry off, then a convention check in plain
Python, then `tools/check-fixtures.sh`. It exits 1 when the contract breaks a
rule and 2 when a tool is missing.

`tools/check-fixtures.sh` fails when a replaced v3 route has no
`replacement.operationId` or names one the contract lacks, when an operation
has no `valid` fixture or a protected one no `unauthorized` fixture, when a
fixture's request or answer does not fit its operation's schemas, and when a
response schema could show a secret (a property named like a password, token,
secret or webhook URL that is not `writeOnly`, unless it is a credential the
response issues, marked `readOnly` and `x-show-once: true`). A legacy entry whose
operation another change specifies carries `pending: <change>`; it is listed,
and fails once the operation exists so the marker is removed.

The stream events are checked with Go 1.27.5 or later:

```bash
cd api/tools/validate && go test ./...   # also run by scripts/check.sh contract
```

The test validates every fixture in `fixtures/stream/` against the event
schemas with santhosh-tekuri/jsonschema (patterns are matched with
ECMAScript rules, as JSON Schema requires), checks the stream rules below,
and checks that the shared definitions in `events/common.schema.json` and
`events/error.schema.json` still equal their copies in `openapi.yaml`.

## Generated code

The Go server code and the web client's types are generated from
`openapi.yaml` and committed:

| Output | Generator | Regenerate with |
| --- | --- | --- |
| `server/internal/httpapi/gen/api.gen.go` | oapi-codegen 2.9.0 (Go tool in `server/go.mod`, settings in `codegen.yaml`) | `cd server && go generate ./internal/httpapi/...` |
| `dashboard/src/api/schema.d.ts` | openapi-typescript 7.13.0 (dashboard dev dependency) | `cd dashboard && pnpm run generate:api` |

Nullable values become `nullable.Nullable[T]` in Go and `T | null` in
TypeScript, so `null` and `0` stay apart. Timestamps in Go use
`server/internal/apitime`, which writes the contract's form
(`2006-01-02T15:04:05.000Z`) so a value is written back exactly as it came.
Each side has a test that reads every fixture through the generated types
(`server/internal/httpapi/gen/fixtures_test.go`,
`dashboard/src/api/fixtures.test.ts`).

`scripts/check-contract.sh` (also run by `scripts/check.sh contract` and in
CI) regenerates both and fails when the result differs from what is
committed, so change the contract, regenerate and commit both together.

## Compatibility

`tools/compat.sh` compares `openapi.yaml` with an earlier contract using
oasdiff 1.45.0 or later (CI builds 1.46.0 from source) and fails on every
change oasdiff counts as breaking at error level, such as a removed operation,
a removed or newly required field, or a narrower type. It never uses oasdiff's
`--open` option, which uploads the result.

- **Base.** The newest stable `v4.*` release tag (`vX.Y.Z`, no `-rc` or other
  suffix) once one exists. Before that, the merge base of `HEAD` and
  `COMPAT_BASE` (default `origin/dev-dashboard`). When the merge base is
  `HEAD` and `api/` has no change, there is nothing to compare and it passes.
- **Before v4.0.0.** A breaking change passes only with a line
  `api-breaking: <reason>` in the pull request description (CI hands the
  description over as `PR_BODY`; set `API_BREAKING_NOTE` instead when running
  it by hand). Edit the description, then run the checks again.
- **After v4.0.0.** A breaking change always fails; add a new field or
  operation instead.

It exits 0 when compatible or allowed, 1 on a breaking change and 2 when a
tool is missing or the base cannot be read.

`tools/check-route-map.sh` reads `legacy-routes.yaml` with the contract and
fails when a replaced or documented-only route names no operation, names one
the contract lacks or is still `pending`, when its `replacement.operation`
(method and path) differs from that operation, when a retired route has no
`retire_reason` and `decision`, when a kept route has no `keep_reason`, or
when an id appears twice. `tools/check-legacy-routes.sh` checks the map
against the v3 source that is still in the tree: the agent, the CLI and the
web client. The Express server's sources were removed (T24.4), so the map
names them under `retired_sources` and their entries are checked as written.
Both run in `scripts/check.sh contract` and in CI.

## Contract artifact

```bash
scripts/build-contract.sh OUT_DIR   # also run by scripts/check.sh contract
```

It writes `tld-api-<version>.tar.gz` and `tld-api-<version>.tar.gz.sha256`,
where `<version>` is `info.version` from `openapi.yaml`. The archive holds
`openapi.yaml`, `types/schema.d.ts` (the generated TypeScript types), the
tracked files under `events/` and `fixtures/`, `CONTRACT-VERSION` (API
version, source commit, and whether the tree was clean) and `SHA256SUMS` for
every other file in it. Building twice from the same commit gives the same
bytes: entries are sorted, owned by 0:0 and dated at the commit time, and
gzip stores no name or time. It needs GNU tar and `sha256sum`. CI builds it
on every run and keeps it as the `api-contract` artifact for 30 days;
`scripts/tests/contract-artifact.test.sh` checks both and the two gates above.

A client that builds against the contract (such as the private mobile app)
pins one version and its checksum, and checks both before it uses the files:

```bash
sha256sum -c tld-api-1.0.0-draft.tar.gz.sha256 # the archive is the one pinned
mkdir contract && tar -xzf tld-api-1.0.0-draft.tar.gz -C contract
(cd contract && sha256sum -c SHA256SUMS)      # every file inside is intact
```

Store the expected checksum in the client's own repository rather than
fetching it beside the archive, so a changed archive cannot bring its own
matching checksum. Update both together when moving to a new contract
version.

## Conventions

**Version and paths.** OpenAPI 3.1, so schemas are JSON Schema 2020-12 and
can be shared with the event schemas. The server URL is `/api/v1` and path
keys are relative to it (`/health/live` is served at `/api/v1/health/live`).
`legacy-routes.yaml` uses full paths because it also lists v3 routes. Within
v1, changes are additive only. Path segments are kebab-case and operation IDs
are lowerCamelCase.

**Errors.** Every non-2xx answer is the `Error` object
`{error, message, requestId, details?}`. `error` is a stable snake_case code
and the only field clients branch on; `message` is for people and can change.
A client that meets a code it does not know treats it like the HTTP status it
came with. Operations list their error answers as references to
`components/responses`.

| Code | Status |
| --- | --- |
| `bad_request`, `cursor_invalid` | 400 |
| `validation_failed` | 400 or 422 |
| `unauthorized`, `second_factor_invalid`, `sign_in_expired` | 401 |
| `forbidden`, `setup_required` | 403 |
| `not_found` | 404 |
| `conflict`, `cursor_expired`, `setup_completed` | 409 |
| `rate_limited` | 429, with `Retry-After` |
| `internal` | 500 |
| `agent_unreachable`, `agent_incompatible` | 502 |
| `unavailable` | 503 |
| `gateway_timeout` | 504 |

**Request ID.** A client may send `X-Request-Id` (1 to 128 letters, digits,
dots, underscores, colons or dashes). If it is missing or does not match, the
server makes one. Every response sends it back in `X-Request-Id`, and
`Error.requestId` repeats it.

**Lists.** `cursor` is an opaque token from the previous page that clients
send back unchanged. `limit` defaults to 100; above 1000 is rejected with
`validation_failed`. List responses carry `nextCursor` (the `Page` block),
which is null on the last page.

**Time and units.** Timestamps are RFC 3339 in UTC with milliseconds.
Durations are integer milliseconds in fields ending in `Ms`, and sizes are
integer bytes in fields ending in `Bytes`.

**Missing is not zero.** A value that can be unknown is nullable, for example
`oneOf: [DurationMs, null]`. `null` means not known, and `0` always means a
measured zero.

**Security.** Each operation sets `security` itself.

- `session`: the browser session cookie. Its name is a placeholder until
  sessions are specified.
- `apiToken`: app API tokens in the `X-API-Key` header. The name is
  provisional; it is kept apart from `Authorization` because a Basic Auth
  proxy in front of the dashboard uses that header.
- `agentToken`: a bearer token, used only when a client talks to an agent
  directly.

A public operation sets `security: []` and `x-permission: public`.

**Setup.** A new installation has no accounts. Until the first administrator
is created with `POST /setup` and the single-use setup token, every operation
except `GET /health/live`, `GET /health/ready`, `GET /version`,
`GET /settings/client` and `/setup` answers 403 `setup_required`, sign-in
included. When the server cannot read its setup state those operations
answer 503 `unavailable` instead. `GET /setup` tells a client whether setup
is still required.

**Permissions.** `x-permission` names what an operation needs, as
`resource:action` (for example `system:read`). Every permission is declared in
`x-permissions` at the top of the contract with the roles that hold it. The
server generates its route table from these values (`go generate
./internal/policy` in `server/`, checked by its tests). A permission no role
holds, such as `logs:export` or `logs:read-sensitive`, is granted to a user by
an administrator, administrators included. A user's grants and agents apply
from its next request; a new role ends its sessions, and open streams end with
`end` reason `revoked` once the caller loses access. Every new user starts as
a `viewer` with no agents and no grants.

| Role | Holds |
| --- | --- |
| `viewer` | Own account, assigned agents and their health, records without sensitive details, metrics, geography, alert rules and history, versions. |
| `operator` | What a viewer holds, plus alert rule changes and runs, and reading notification destinations and deliveries. |
| `admin` | Everything except the explicit grants: users, agents, log files, notification destinations and settings. |

**Agent access.** `x-agent-authorization` says how an operation checks the
agents it touches: `path` (the agent in the path), `each` (every agent named,
before anything is read or aggregated), `filter` (the answer holds only agents
the caller may see) or `none`. An agent the caller may not see answers 403,
whether or not it exists. A request that names an agent the caller may not see
is refused whole; one that names none covers only the agents the caller may
see, and answers 403 when there are none.
Several agents are named by repeating the `agentId` query.

**Secrets.** Agent tokens, passwords, authenticator codes, webhook URLs and
bot tokens are `writeOnly`: they are accepted in requests and never returned.
A credential the server issues, such as the mobile app's device session
token, is returned once, in the answer that creates it (`x-show-once`), and
only its SHA-256 is stored.
Answers say whether one is stored (`tokenSet`, `secretSet`) and may show a
redacted target. An access record's request headers keep their names but
show `[redacted]` for `Authorization`, `Cookie`, `Set-Cookie` and `X-API-Key`.

**Version.** `GET /version` is public and returns only the release and the
API version, so a client can check compatibility before it signs in. Build
details, the tested Traefik versions and agent versions are in
`GET /versions`, which needs `system:read`.

**Totals and top lists.** A top list holds the largest entries up to `top`,
and `otherRequests` counts the rest, so totals never depend on how many
entries are shown.

**Timeouts.** `x-timeout-class` is `read`, `stream` or `export`, and the
limits are in `x-timeout-classes` at the top of the contract. A request past
its limit ends with 504 before any body is sent.

**Log stream.** `GET /agents/{agentId}/logs/stream` is a server-sent event
stream. Its events are `log`, `checkpoint`, `gap`, `end` and `error`, each a
JSON object on one `data:` line, with schemas in `events/` (also exposed as
`LogEvent`, `CheckpointEvent`, `GapEvent`, `EndEvent`, `StreamErrorEvent` and
`LogRecord` in the contract). The rules the schemas cannot express:

- `log` and `checkpoint` frames carry an `id:`, which is a cursor; other
  frames carry none. A reconnecting client sends the last id as
  `Last-Event-ID` (or `?cursor=`; the header wins).
- `seq` counts `log` events from 1 with no holes on each connection. A
  `checkpoint` repeats the last `seq`, a `gap` gives it as `afterSeq`, and a
  resumed stream opens with a `checkpoint` whose `seq` is 0.
- Offsets only grow within one source generation. A rotated file starts a new
  generation, not always at offset 0. After a `cursor_expired` gap of an
  agent, its generations count from 1 again.
- Nothing follows `end`. An `error` event repeats the request ID of the
  response; `cursor_expired` is followed by a `gap` and the stream goes on.
- A missing credential or permission, a cursor from another agent and an
  agent too old to stream are refused before the stream opens, with a JSON
  error. A client never reads them as events.
- The server sends `: ping` comment lines to keep idle connections open.

The schemas are strict about what the server sends: no extra fields, every
record field present, `null` for unknown. Clients still follow the rule
below and ignore events, fields and values they do not know.

`fixtures/stream/README.md` lists the fixtures and what each one proves.

**Unknown values.** Clients ignore fields they do not know and treat enum
values they do not know as unknown, so fields and values can be added within
v1.
