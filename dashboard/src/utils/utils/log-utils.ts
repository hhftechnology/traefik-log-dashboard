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
 * event kept beside it. key is unique per record (source, generation and
 * byte offset), so the same record read twice is dropped.
 */
export interface StreamLog extends TraefikLog {
  key: string;
  agentId: string;
  /** The record as the server sent it: null stays null here. */
  record: LogRecord;
}

export function streamLogKey(event: LogEvent): string {
  return `${event.source.id}:${event.source.generation}:${event.offset}`;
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
    RequestUserAgent: r.headers?.request?.['User-Agent'],
    RequestReferer: r.headers?.request?.Referer,
  };
}
