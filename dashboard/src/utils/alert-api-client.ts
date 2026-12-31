// Alert rules, notification destinations, alert history and statistics on
// the v1 API. The server evaluates rules, keeps the delivery outbox and sends
// every notification; the browser only reads and changes settings and asks
// the server to send a test.
//
// Destination webhook URLs and bot tokens are write-only: they go out in a
// create or change and never come back (the contract returns secretSet and
// a redacted target instead).
import { api, type RequestOptions } from '@/api/client';
import type {
  AlertHistoryEntry,
  AlertHistoryPage,
  AlertHistoryStats,
  AlertRule,
  AlertRuleCreate,
  AlertRuleTestResult,
  AlertRuleUpdate,
  AlertRun,
  DeliveryTestResult,
  Destination,
  DestinationCreate,
  DestinationType,
  DestinationUpdate,
} from './types/alerting';

type Method = 'GET' | 'POST' | 'PUT' | 'PATCH' | 'DELETE';
export type AlertRequest = <T>(method: Method, path: string, body?: unknown, options?: RequestOptions) => Promise<T>;

const PAGE_SIZE = 500;
const MAX_PAGES = 20;

/** The filters the history list and its statistics take. */
export interface HistoryQuery {
  agentId?: string | null;
  ruleId?: string | null;
  destinationType?: DestinationType | null;
  status?: AlertHistoryEntry['deliveryStatus'] | null;
  /** Inclusive start, RFC 3339; omitted means the oldest history kept. */
  from?: string | null;
  /** Exclusive end, RFC 3339; omitted means now. */
  to?: string | null;
}

export const HISTORY_PAGE_SIZE = 50;

export function historyQuery(q: HistoryQuery, cursor: string | null = null, limit = HISTORY_PAGE_SIZE): string {
  const p = new URLSearchParams();
  p.set('limit', String(limit));
  if (cursor) p.set('cursor', cursor);
  if (q.agentId) p.append('agentId', q.agentId);
  if (q.ruleId) p.set('ruleId', q.ruleId);
  if (q.destinationType) p.set('destinationType', q.destinationType);
  if (q.status) p.set('status', q.status);
  if (q.from) p.set('from', q.from);
  if (q.to) p.set('to', q.to);
  return `?${p.toString()}`;
}

export function statsQuery(q: HistoryQuery): string {
  const p = new URLSearchParams();
  if (q.agentId) p.append('agentId', q.agentId);
  if (q.from) p.set('from', q.from);
  if (q.to) p.set('to', q.to);
  const s = p.toString();
  return s ? `?${s}` : '';
}

const enc = encodeURIComponent;

export function createAlertApi(request: AlertRequest = api) {
  /** Every page of a cursor list, up to MAX_PAGES pages of PAGE_SIZE. */
  async function listAll<T extends { id: string }>(path: string): Promise<T[]> {
    const items: T[] = [];
    const seen = new Set<string>();
    let cursor: string | null = null;
    for (let page = 0; page < MAX_PAGES; page += 1) {
      const query: string = cursor ? `?limit=${PAGE_SIZE}&cursor=${enc(cursor)}` : `?limit=${PAGE_SIZE}`;
      const result: { items: T[]; nextCursor: string | null } = await request('GET', `${path}${query}`);
      let added = 0;
      for (const item of result.items) {
        if (seen.has(item.id)) continue;
        seen.add(item.id);
        items.push(item);
        added += 1;
      }
      if (!result.nextCursor || result.nextCursor === cursor || added === 0) break;
      cursor = result.nextCursor;
    }
    return items;
  }

  return {
    listRules: () => listAll<AlertRule>('/alerts/rules'),
    createRule: (body: AlertRuleCreate) => request<AlertRule>('POST', '/alerts/rules', body),
    updateRule: (id: string, body: AlertRuleUpdate) => request<AlertRule>('PATCH', `/alerts/rules/${enc(id)}`, body),
    deleteRule: (id: string) => request<void>('DELETE', `/alerts/rules/${enc(id)}`),
    /** Measures the latest closed window; nothing is sent or stored. */
    testRule: (id: string) => request<AlertRuleTestResult>('POST', `/alerts/rules/${enc(id)}/test`),
    /** Queues an evaluation of the enabled rules named, or of all of them. */
    startRun: (ruleIds?: string[]) =>
      request<AlertRun>('POST', '/alerts/runs', ruleIds && ruleIds.length > 0 ? { ruleIds } : undefined),
    getRun: (id: string) => request<AlertRun>('GET', `/alerts/runs/${enc(id)}`),

    listDestinations: () => listAll<Destination>('/notifications/destinations'),
    createDestination: (body: DestinationCreate) => request<Destination>('POST', '/notifications/destinations', body),
    updateDestination: (id: string, body: DestinationUpdate) =>
      request<Destination>('PATCH', `/notifications/destinations/${enc(id)}`, body),
    deleteDestination: (id: string) => request<void>('DELETE', `/notifications/destinations/${enc(id)}`),
    /** The server sends a test message with the stored settings. */
    testDestination: (id: string) =>
      request<DeliveryTestResult>('POST', `/notifications/destinations/${enc(id)}/test`),
    /** The server sends a test message to settings that are not saved yet. */
    testDraft: (body: DestinationCreate) =>
      request<DeliveryTestResult>('POST', '/notifications/destinations/test', body),

    listHistory: (q: HistoryQuery, cursor: string | null = null, options?: RequestOptions) =>
      request<AlertHistoryPage>('GET', `/alerts/history${historyQuery(q, cursor)}`, undefined, options),
    getStats: (q: HistoryQuery, options?: RequestOptions) =>
      request<AlertHistoryStats>('GET', `/alerts/history/stats${statsQuery(q)}`, undefined, options),
  };
}

export type AlertApi = ReturnType<typeof createAlertApi>;

export const alertApiClient: AlertApi = createAlertApi();
