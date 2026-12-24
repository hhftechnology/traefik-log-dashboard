// Made-up summary answers for component tests, in the contract's shape
// (getOverview and getTrafficMetrics). No real hosts, addresses or logs.
import type { SummaryData } from '@/hooks/useSummaries';

export const FROM = '2026-01-02T00:00:00.000Z';
export const TO = '2026-01-02T01:00:00.000Z';

export interface SummaryOptions {
  /** Distinct services with traffic; the server lists up to `cap`. */
  services?: number;
  cap?: number;
  complete?: boolean;
  /** Null totals: no summary covers the range. */
  missing?: boolean;
}

/** Requests of service i: 1000, 960, 920 … never below 5. */
export function serviceRequests(i: number): number {
  return Math.max(5, 1000 - i * 40);
}

export function summaryData({ services = 17, cap = 100, complete = true, missing = false }: SummaryOptions = {}): SummaryData {
  const all = Array.from({ length: services }, (_, i) => ({ key: `svc-${String(i).padStart(2, '0')}@docker`, requests: serviceRequests(i) }));
  const total = all.reduce((sum, s) => sum + s.requests, 0);
  const listed = all.slice(0, cap);
  const otherRequests = all.slice(cap).reduce((sum, s) => sum + s.requests, 0);
  const errors4xx = Math.round(total * 0.04);
  const errors5xx = Math.round(total * 0.005);
  const interval = { from: FROM, to: TO, complete, granularity: 'minute' as const };
  const list = (keys: string[]) => {
    const share = Math.floor(total / keys.length);
    const items = keys.map((key, i) => ({ key, requests: i === 0 ? total - share * (keys.length - 1) : share }));
    return { items, otherRequests: 0 };
  };

  if (missing) {
    const empty = { items: [], otherRequests: null };
    return {
      overview: {
        interval: { ...interval, complete: false },
        agents: { total: 1, online: 0, offline: 0, unknown: 1 },
        requests: { total: null, errors4xx: null, errors5xx: null },
        latency: { p50Ms: null, p95Ms: null, p99Ms: null, averageMs: null },
        alerts: { triggered: 0 },
      },
      traffic: {
        interval: { ...interval, complete: false },
        bucketMs: 900_000,
        series: [0, 1, 2, 3].map((i) => ({ start: new Date(Date.parse(FROM) + i * 900_000).toISOString(), requests: null, errors: null, p95Ms: null, complete: false })),
        totals: { requests: null, errors4xx: null, errors5xx: null, sizeBytes: null },
        top: { services: empty, routers: empty, hosts: empty, paths: empty, statuses: empty },
      },
    };
  }

  const quarter = Math.floor(total / 4);
  const redirects = Math.min(100, total);
  return {
    overview: {
      interval,
      agents: { total: 2, online: 1, offline: 1, unknown: 0 },
      requests: { total, errors4xx, errors5xx },
      latency: { p50Ms: 38, p95Ms: 180, p99Ms: 420, averageMs: 61 },
      alerts: { triggered: 0 },
    },
    traffic: {
      interval,
      bucketMs: 900_000,
      series: [0, 1, 2, 3].map((i) => ({
        start: new Date(Date.parse(FROM) + i * 900_000).toISOString(),
        requests: !complete && i === 3 ? null : i === 0 ? total - quarter * 3 : quarter,
        errors: !complete && i === 3 ? null : 10,
        p95Ms: 180,
        complete: complete || i < 3,
      })),
      totals: { requests: total, errors4xx, errors5xx, sizeBytes: 73_400_320 },
      top: {
        services: { items: listed, otherRequests },
        routers: list(['web@docker', 'api@docker', 'admin@file']),
        hosts: list(['shop.example.test', 'api.example.test']),
        paths: list(['/', '/api/v1/orders', '/login', '/static/app.js']),
        statuses: {
          items: [
            { key: '200', requests: Math.max(0, total - errors4xx - errors5xx - redirects) },
            { key: '304', requests: redirects },
            { key: '404', requests: errors4xx },
            { key: '500', requests: errors5xx },
          ],
          otherRequests: 0,
        },
      },
    },
  };
}
