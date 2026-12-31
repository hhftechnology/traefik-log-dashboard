# Legacy web types and the generated API

This file maps every export of the eight hand-written web client files to
what replaces it in v4. Types generated from `api/openapi.yaml` live in
`dashboard/src/api/schema.d.ts`; a name such as `Agent` below means
`components["schemas"]["Agent"]` there, and an operation name such as
`listAgents` means `operations["listAgents"]`. `api/legacy-routes.yaml` maps
the old HTTP routes behind these types.

Each row is one of:

- **type**: a generated schema takes its place.
- **operation**: a generated operation (its parameters and responses) takes
  its place.
- **retire**: nothing in the API replaces it, with the reason.

None of the eight files changes in this packet. Pages move to the generated
types when they are rebuilt, and each file is deleted once nothing imports it.

## `dashboard/src/utils/api-client.ts`

| Export | Replacement | Notes |
| --- | --- | --- |
| `APIClient` (class) | retire | One typed client over the generated operations replaces the hand-written fetch wrapper; it calls `/api/v1` on the dashboard, never an agent directly. |
| `apiClient` (instance) | retire | Same as `APIClient`. |
| `APIClient.getStatus` (`/api/logs/status`) | operation `getAgentHealth` | Response `AgentHealth`. |
| `APIClient.getAccessLogs` (`/api/logs/access`) | operation `listAccessLogs` | Response `AccessLogPage`; file positions become a cursor. |
| `APIClient.getErrorLogs` (`/api/logs/error`) | operation `listErrorLogs` | Response `ErrorLogPage`. |
| `APIClient.getLog` (`/api/logs/get`) | operation `getAgentLogFile` | Read by file name from `listAgentLogFiles`. |
| `APIClient.getSystemResources` (`/api/system/resources`) | operation `getAgentSystem` | Response `AgentSystem`. |
| `APIClient.streamAccessLogs` (`/api/logs/stream`) | operation `streamAgentLogs` | Server-sent events `LogEvent`, `CheckpointEvent`, `GapEvent`, `EndEvent`, `StreamErrorEvent` (schemas in `api/events/`). |
| `APIClient.getLogSizes` (`/api/system/logs`) | operation `listAgentLogFiles` | Response `LogFileList`. |
| `APIClient.healthCheck` | operation `getAgentHealth` | The dashboard's own health is `getHealthLive` and `getHealthReady`. |
| `APIClient.setBaseURL` | retire | The base path comes from `ClientSettings.basePath`; the browser has no per-agent base address. |
| `APIClient.lookupLocations` (`/api/location/lookup`) | operation `lookupGeography` | Request `GeoLookupRequest`, response `GeoLookupResult`. |
| `APIClient.getLocationStatus` (`/api/location/status`) | operation `getGeographyStatus` | Response `GeographyStatus`. |

## `dashboard/src/utils/multi-agent-api-client.ts`

| Export | Replacement | Notes |
| --- | --- | --- |
| `MultiAgentAPIClient` (class) | retire | The browser no longer calls agents with their tokens; every agent call goes through `/api/v1/agents/{agentId}/...` on the dashboard. |
| `createAgentClient` | retire | Same as `MultiAgentAPIClient`. |
| `MultiAgentAPIClient.getStatus` | operation `getAgentHealth` | |
| `MultiAgentAPIClient.getAccessLogs` | operation `listAccessLogs` | |
| `MultiAgentAPIClient.getErrorLogs` | operation `listErrorLogs` | |
| `MultiAgentAPIClient.getSystemStats` | operation `getAgentSystem` | |
| `MultiAgentAPIClient.getLogSizes` | operation `listAgentLogFiles` | |
| `MultiAgentAPIClient.getAgent` | operation `getAgent` | Response `Agent`. |
| `MultiAgentAPIClient.getAgentId` | type `Agent` | Field `id`. |
| `MultiAgentAPIClient.getAgentName` | type `Agent` | Field `name`. |
| `MultiAgentAPIClient.getAgentNumber` | type `Agent` | Field `number`. |

## `dashboard/src/utils/types.ts`

| Export | Replacement | Notes |
| --- | --- | --- |
| `TraefikLog` | type `AccessLogRecord`, `AccessLogDetail` | List rows carry the table's fields; `getAccessLog` returns the rest. Missing values are `null`, never `0` or `""`. |
| `LogPosition` | type `Cursor`, `NextCursor` | An opaque cursor replaces file positions. |
| `AgentInfo` | type `Agent` | |
| `LogsResponse` | type `AccessLogPage`, `ErrorLogPage` | |
| `SystemStats` | type `AgentSystem` | |
| `SystemMonitoringDisabled` | type `AgentSystem` | Field `monitoring` says whether collection is on. |
| `SystemStatsResponse` | type `AgentSystem` | |
| `CPUStats` | type `AgentSystem` | Field `cpu`. |
| `MemoryStats` | type `AgentSystem` | Field `memory`. |
| `DiskStats` | type `AgentSystem` | Field `disks`. |
| `LogFileSize` | type `LogFileList` | Entries of `items`. |
| `LogFilesSummary` | type `LogFileList` | Fields `fileCount` and `totalSizeBytes`. |
| `LogSizesResponse` | type `LogFileList` | |
| `StatusResponse` | type `AgentHealth` | |
| `ParserMetrics` | retire | Parser counters are agent internals shown on one card; they belong to the operators' metrics endpoint of a later packet, not the web API. |
| `RequestMetrics` | type `Overview`, `TrafficMetrics` | Fields `requests` and `totals`. Aggregation moves to the server. |
| `ResponseTimeMetrics` | type `Overview` | Field `latency`. |
| `StatusCodeMetrics` | type `TrafficMetrics` | Status classes in `totals` and `series`. |
| `RouteMetrics` | type `TopList` | Through `TrafficMetrics.top`. |
| `BackendMetrics` | type `TopList` | Services through `TrafficMetrics.top`. |
| `RouterMetrics` | type `TopList` | Routers through `TrafficMetrics.top`. |
| `GeoLocation` | type `GeoLookupResult`, `GeographyCountries` | |
| `UserAgentMetrics` | type `ClientMetrics` | |
| `TimeSeriesPoint` | type `TrafficMetrics` | Field `series`. |
| `ErrorLog` | type `ErrorLogRecord` | |
| `AddressMetric` | type `ClientMetrics` | Client addresses in `top`. |
| `HostMetric` | type `TopList` | Hosts through `TrafficMetrics.top`. |
| `ClientMetric` | type `ClientMetrics` | |
| `ChartData` | retire | Chart library input built in the page from API data; not part of the API. |
| `ChartDataset` | retire | Same as `ChartData`. |
| `DashboardState` | retire | Page state, not API data. |
| `DashboardMetrics` | type `Overview` | `getOverview` returns the numbers the browser used to compute. |
| `DashboardConfig` | type `ClientSettings` | Operation `getClientSettings`. |
| `LogFilter` | operation `listAccessLogs` | Filters become query parameters `status`, `method`, `host`, `service`, `router`, `pathPrefix`, `from` and `to`. |
| `TimeRange` | operation `listAccessLogs` | Query parameters `from` and `to`; metric operations also take `bucketMs`. |
| `CardProps` | retire | Component props, not API data. |
| `ChartProps` | retire | Component props, not API data. |

## `dashboard/src/utils/types/agent.ts`

| Export | Replacement | Notes |
| --- | --- | --- |
| `Agent` | type `Agent` | The agent token is never returned. |
| `AgentUpdate` | type `AgentUpdate` | Create uses `AgentCreate`. |
| `AgentStore` | retire | Browser store shape; agents load through `listAgents` (`AgentPage`) and the selection through `getAgentSelection` (`AgentSelection`). |
| `AgentStatus` | type `AgentHealth` | Status comes from the health check, not a field the browser sets. |

## `dashboard/src/utils/types/alerting.ts`

| Export | Replacement | Notes |
| --- | --- | --- |
| `WebhookType` | type `Destination` | Field `target` carries the destination kind. |
| `Webhook` | type `Destination` | Secrets are write-only; `secretSet` says one is stored. |
| `WebhookUpdate` | type `DestinationUpdate` | Create uses `DestinationCreate`. |
| `AlertParameter` | type `AlertCondition` | Field `metric`. |
| `AlertParameterConfig` | type `AlertCondition` | Fields `operator`, `threshold` and `windowMs`. |
| `AlertTriggerType` | type `AlertRule` | |
| `AlertInterval` | type `Interval` | |
| `AlertConditionOperator` | type `AlertCondition` | Field `operator`. |
| `AlertRule` | type `AlertRule` | |
| `AlertRuleUpdate` | type `AlertRuleUpdate` | Create uses `AlertRuleCreate`. |
| `NotificationHistory` | type `AlertHistoryEntry` | Page `AlertHistoryPage`, totals `AlertHistoryStats`. |
| `DiscordEmbed` | retire | The server builds each destination's message; the browser no longer sends Discord payloads. |
| `DiscordEmbedField` | retire | Same as `DiscordEmbed`. |
| `DiscordWebhookPayload` | retire | Same as `DiscordEmbed`. |
| `TelegramWebhookPayload` | retire | Same as `DiscordEmbed`. |
| `AlertData` | retire | Input of the in-browser alert engine, which is retired; the server evaluates alerts (`createAlertRun`, `AlertRun`). |

## `dashboard/src/utils/types/filter.ts`

| Export | Replacement | Notes |
| --- | --- | --- |
| `FilterCondition` | retire | Free-form browser filters are replaced by the query parameters of `listAccessLogs` and the metric operations. |
| `ProxySettings` | retire | Which header holds the client address is server configuration, not a browser setting; the choice is still open for the server packets. |
| `FilterSettings` | type `ClientSettings` | Internal-traffic hiding moves to `ClientSettings.internalTraffic`; the other filters become query parameters. |
| `defaultFilterSettings` | type `ClientSettings` | Defaults come from `getClientSettings`. |

## `dashboard/src/utils/types/historical.ts`

| Export | Replacement | Notes |
| --- | --- | --- |
| `HistoricalConfig` | type `RetentionSettings` | Read with `getRetentionSettings` and changed with `updateRetentionSettings`: how long minute, hour and day summaries are kept (#212). |
| `HistoricalDataEntry` | type `TrafficMetrics` | Stored history is read through the metric operations with `from`, `to` and `bucketMs`. |
| `HistoricalDataQuery` | operation `getTrafficMetrics` | Query parameters `agentId`, `from`, `to`, `bucketMs` and `top`. |
| `HistoricalMetrics` | type `TrafficMetrics` | |

## `dashboard/src/utils/types/metrics-snapshot.ts`

| Export | Replacement | Notes |
| --- | --- | --- |
| `MetricSnapshot` | retire | Snapshots fed the in-browser alert engine, which is retired; the server keeps its own windows. |
| `SnapshotMetrics` | type `TrafficMetrics` | Windowed numbers come from the metric operations. |
| `SnapshotOptions` | retire | Same as `MetricSnapshot`. |
| `StoredSnapshot` | retire | Same as `MetricSnapshot`. |
