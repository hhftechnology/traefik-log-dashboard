# Log stream fixtures

Example responses of `GET /api/v1/agents/{agentId}/logs/stream`, used by
`api/tools/validate` (`go test ./...`) and by client tests. Each `.sse` file
is one HTTP response as a client receives it: the status line, the headers, a
blank line, then the body. A 200 body is a server-sent event stream; any other
status has a JSON `Error` body.

Every value is made up. Addresses come from the documentation ranges
(192.0.2.0/24, 198.51.100.0/24, 203.0.113.0/24 and 2001:db8::/32) and host
names end in example.com.

`valid-*` and `error-*` files must pass. `invalid-*` files must fail, each for
the reason given; the test checks the reason too, so a fixture cannot pass by
failing on something else.

| Fixture | What it shows |
| --- | --- |
| `valid-basic` | Three log events (200, 201 and 404), a checkpoint, comment lines. |
| `valid-ipv6` | An IPv6 client in brackets, and a forwarded `clientHost` list. |
| `valid-status-zero` | Status, duration and size of 0 are measured values, not missing ones. |
| `valid-missing-fields` | A common-format record and a JSON record with unknown fields: they are `null`. |
| `valid-split-frames` | Fields in another order, `data:` with no space, a `: ping` line. The test also decodes it split at every byte. |
| `valid-rotation-gap` | The file is rotated: a gap, then the log goes on in generation 2 at offset 0. |
| `valid-resume-after-checkpoint` | A resumed stream opens with a checkpoint whose seq is 0. |
| `valid-end-timeout` | The stream ends with an `end` event and a resume cursor. |
| `error-unauthorized` | 401 `unauthorized` before the stream opens. |
| `error-agent-forbidden` | 403 `forbidden` for an agent the caller may not read. |
| `error-incompatible-peer` | 502 `agent_incompatible` for an agent too old to stream. |
| `error-cross-agent-cursor` | 400 `cursor_invalid` for a cursor of another agent. |
| `error-expired-cursor` | 200 with a `cursor_expired` error event, a gap, then the log goes on. |
| `invalid-missing-seq` | A log event without `seq` (missing property 'seq'). |
| `invalid-zero-for-missing` | A port written as 0 where it is not known (`/record/clientPort`). |
| `invalid-truncated-json` | A `data:` line cut off mid-object (not one JSON value). |
| `invalid-extra-field` | A record with a field the schema does not have (`status`). |
| `invalid-seq-out-of-order` | seq goes 1, 2, 1 (seq 1 follows seq 2). |
