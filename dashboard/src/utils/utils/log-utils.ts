/**
 * Shared log utility functions
 * Consolidated to eliminate duplicate sorting logic across components
 */

import type { TraefikLog } from '../types';
import type { LogEvent, LogRecord } from '@/api/log-stream';
import { NO_TIME } from '@/utils/time-format';

/** What a record with a missing or unreadable time shows, never "Invalid Date" (#111, D#114). */
export const UNKNOWN_TIME = 'Unknown time';

/** A record's time through the user's formatter, or UNKNOWN_TIME. */
export function logTimeText(format: (value: string) => string, log: TraefikLog): string {
  const text = format(log.StartUTC || log.StartLocal);
  return text === NO_TIME ? UNKNOWN_TIME : text;
}

/** A stable React key for a record: the stream's own key when it has one. */
export function logRowKey(log: TraefikLog, index: number): string {
  const key = (log as Partial<StreamLog>).key;
  return typeof key === 'string' ? key : `${log.StartUTC || log.StartLocal}-${index}`;
}

/** A time in ms, or -Infinity when missing or unreadable, so it sorts last. */
function timeOf(log: TraefikLog): number {
  const ms = new Date(log.StartUTC || log.StartLocal).getTime();
  return Number.isNaN(ms) ? -Infinity : ms;
}

/**
 * Sort logs by time (most recent first) and limit to specified count
 * Used by Dashboard, useGeoLocation, and RecentLogsTable
 */
export function sortLogsByTime(logs: TraefikLog[], limit?: number): TraefikLog[] {
  if (logs.length === 0) return [];

  // Each time is read once, not once per comparison: on every stream update
  // this sorts all loaded records (T18.5).
  const keyed = logs.map((log) => ({ log, t: timeOf(log) }));
  keyed.sort((a, b) => b.t - a.t);
  const sorted = keyed.map((k) => k.log);

  if (limit !== undefined && limit > 0) {
    return sorted.slice(0, limit);
  }

  return sorted;
}

/**
 * A record from the v1 stream in the shape the sections read, with the v1
 * event kept beside it. key is unique per record (see streamLogKey), so the
 * same record read twice is dropped.
 */
export interface StreamLog extends TraefikLog {
  key: string;
  agentId: string;
  /** The record as the server sent it: null stays null here. */
  record: LogRecord;
}

/**
 * One key per record: its log file, its place in the file and what tells it
 * from another record there. The generation is left out on purpose: the agent
 * counts it per stream, so a record received live and sent again as history
 * after a restart carries two. A rotated file can hold another record at the
 * same offset, which the time, the request count and the rest tell apart.
 */
export function streamLogKey({ source, offset, record: r }: LogEvent): string {
  return [source.id, offset, r.timestamp, r.requestCount, r.durationMs, r.clientAddr, r.requestPath].join(':');
}

/**
 * A request header the record logged, whatever case its name was logged in:
 * the agent sends names in Go's canonical form (`Cf-Connecting-Ip`). Demo and
 * v3 records have `request_<name>` fields instead.
 */
export function requestHeader(log: TraefikLog, name: string): string | undefined {
  const headers = (log as Partial<StreamLog>).record?.headers?.request;
  return headerOf(headers, name) ?? headerOf(log as unknown as Record<string, unknown>, `request_${name}`);
}

function headerOf(headers: Record<string, unknown> | null | undefined, name: string): string | undefined {
  if (!headers) return undefined;
  const wanted = name.toLowerCase();
  for (const key in headers) {
    if (key.length !== wanted.length || key.toLowerCase() !== wanted) continue;
    const value = headers[key];
    if (typeof value === 'string' && value !== '') return value;
  }
  return undefined;
}

/**
 * Maps a v1 log event onto the v3 field names the sections still read. A
 * null number becomes 0 and a null text '' there; views that must tell
 * "not logged" from 0 read `record`.
 */
export function fromStreamEvent(event: LogEvent): StreamLog {
  const r = event.record;
  const text = (v: string | null) => v ?? '';
  const num = (v: number | null) => v ?? 0;
  return {
    key: streamLogKey(event),
    agentId: event.agentId,
    record: r,
    ClientAddr: text(r.clientAddr),
    ClientHost: text(r.clientHost),
    ClientPort: r.clientPort === null ? '' : String(r.clientPort),
    ClientUsername: text(r.clientUsername),
    DownstreamContentSize: num(r.downstreamContentBytes),
    DownstreamStatus: num(r.downstreamStatus),
    // v3 durations are nanoseconds.
    Duration: num(r.durationMs) * 1_000_000,
    OriginContentSize: num(r.originContentBytes),
    OriginDuration: num(r.originDurationMs) * 1_000_000,
    OriginStatus: num(r.originStatus),
    Overhead: num(r.overheadMs) * 1_000_000,
    RequestAddr: text(r.requestAddr),
    RequestContentSize: num(r.requestContentBytes),
    RequestCount: num(r.requestCount),
    RequestHost: text(r.requestHost),
    RequestMethod: text(r.requestMethod),
    RequestPath: text(r.requestPath),
    RequestPort: r.requestPort === null ? '' : String(r.requestPort),
    RequestProtocol: text(r.requestProtocol),
    RequestScheme: text(r.requestScheme),
    RetryAttempts: num(r.retryAttempts),
    RouterName: text(r.routerName),
    ServiceAddr: text(r.serviceAddr),
    ServiceName: text(r.serviceName),
    ServiceURL: text(r.serviceUrl),
    StartLocal: '',
    StartUTC: text(r.timestamp),
    entryPointName: text(r.entryPointName),
    RequestUserAgent: headerOf(r.headers?.request, 'User-Agent'),
    RequestReferer: headerOf(r.headers?.request, 'Referer'),
  };
}
