# Fixtures

One folder per operation, named after its `operationId`, with one JSON file
per case. `api/tools/check-fixtures.sh` validates every file against the
contract. All data is made up: example.test hosts, documentation IP ranges
(192.0.2.0/24, 198.51.100.0/24, 203.0.113.0/24, 2001:db8::/32) and values
that start with `synthetic`.

```json
{
  "description": "What the case shows.",
  "requestValid": false,
  "credentialRejected": false,
  "request": {"method": "GET", "path": "/api/v1/...", "query": {}, "headers": {}, "body": {}},
  "response": {"status": 200, "body": {}}
}
```

`requestValid: false` marks a request that is meant to be rejected, so its
query and body are not validated. `credentialRejected: true` lets an
`unauthorized` case send a credential the server refuses.

| Case | Status | Shows |
| --- | --- | --- |
| `valid` | 2xx | A successful call. Every operation has one. |
| `unauthorized` | 401 | No credential. Every protected operation has one. |
| `forbidden-agent` | 403 | The caller may not see the agent named. |
| `validation-error` | 400 or 422 | A body or query the server rejects. |
| `missing-values` | 2xx | Values the server does not know are null, never 0. |

Other names describe one case, such as `getHealthReady/store-failed`.
Stream events have their own fixtures under `stream/`; `streamAgentLogs/` holds
only the calls the server answers before the stream opens.
