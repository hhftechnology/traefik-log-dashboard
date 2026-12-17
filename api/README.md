# API contract

`api/openapi.yaml` is the HTTP contract of the dashboard server (API v1). The
server and the clients are written to match it, so an API change starts here.

| File | What it is |
| --- | --- |
| `openapi.yaml` | The v1 contract (OpenAPI 3.1). |
| `redocly.yaml` | Lint rules for the contract. |
| `tools/lint.sh` | Lints the contract and checks the conventions below. |
| `events/` | JSON Schemas of the log stream events. |
| `fixtures/stream/` | Example stream responses, valid and invalid. |
| `tools/validate/` | Go module that checks the fixtures against the event schemas. |
| `legacy-routes.yaml` | Map of the v3 routes and what replaces each one. |

## Checking the contract

```bash
bash api/tools/lint.sh            # or: scripts/check.sh contract
```

It needs Node 24 and pnpm 12. It runs Redocly CLI 2.92.0 through `pnpm dlx`
with telemetry off, then a convention check in plain Python. It exits 1 when
the contract breaks a rule and 2 when a tool is missing.

The stream events are checked with Go 1.27.5 or later:

```bash
cd api/tools/validate && go test ./...   # also run by scripts/check.sh contract
```

The test validates every fixture in `fixtures/stream/` against the event
schemas with santhosh-tekuri/jsonschema (patterns are matched with
ECMAScript rules, as JSON Schema requires), checks the stream rules below,
and checks that the shared definitions in `events/common.schema.json` and
`events/error.schema.json` still equal their copies in `openapi.yaml`.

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
| `unauthorized` | 401 |
| `forbidden` | 403 |
| `not_found` | 404 |
| `conflict`, `cursor_expired` | 409 |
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

**Permissions.** `x-permission` names what an operation needs, as
`resource:action` (for example `system:read`). Which roles hold each
permission is decided with the role and permission work.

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
  generation.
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
