// An independent oracle for the overview and traffic tests: 30,000 made-up
// access events in one hour across 17 services, counted here one by one,
// and the getOverview and getTrafficMetrics answers a server holding them
// would send. The dashboard must show the oracle's totals, whatever its own
// display limit (#223, #188). No real hosts, addresses or logs.
import type { components } from '../../../src/api/schema';

type Overview = components['schemas']['Overview'];
type TrafficMetrics = components['schemas']['TrafficMetrics'];
type TopList = components['schemas']['TopList'];

export const WINDOW_FROM = '2026-01-02T00:00:00.000Z';
export const WINDOW_TO = '2026-01-02T01:00:00.000Z';
export const EVENTS = 30_000;
export const SERVICES = 17;

interface Event {
  at: number;
  service: string;
  router: string;
  host: string;
  path: string;
  status: number;
  bytes: number;
}

/** Same sequence on every run: a linear congruential generator. */
function random(seed: number) {
  let state = seed >>> 0;
  return () => {
    state = (Math.imul(state, 1664525) + 1013904223) >>> 0;
    return state / 2 ** 32;
  };
}

export function events(): Event[] {
  const next = random(172);
  const start = Date.parse(WINDOW_FROM);
  // Skewed so the services rank clearly: service k gets weight 1/(k+1).
  const weights = Array.from({ length: SERVICES }, (_, j) => 1 / (j + 1));
  const norm = weights.reduce((a, b) => a + b, 0);
  const out: Event[] = [];
  for (let i = 0; i < EVENTS; i++) {
    const r = next();
    let k = 0;
    let acc = 0;
    for (; k < SERVICES - 1; k++) {
      acc += weights[k] / norm;
      if (r < acc) break;
    }
    const s = next();
    const status = s < 0.9 ? 200 : s < 0.93 ? 304 : s < 0.97 ? 404 : 500;
    out.push({
      at: start + Math.floor(next() * 3_600_000),
      service: `svc-${String(k).padStart(2, '0')}@docker`,
      router: `router-${k % 5}@docker`,
      host: `host-${k % 3}.example.test`,
      path: `/synthetic/${k % 8}`,
      status,
      bytes: 200 + Math.floor(next() * 5000),
    });
  }
  return out;
}

export interface Oracle {
  total: number;
  errors4xx: number;
  errors5xx: number;
  sizeBytes: number;
  services: Map<string, number>;
}

/** Counts the events one by one, with no summary code involved. */
export function oracle(list: Event[] = events()): Oracle {
  const result: Oracle = { total: 0, errors4xx: 0, errors5xx: 0, sizeBytes: 0, services: new Map() };
  for (const e of list) {
    result.total++;
    if (e.status >= 400 && e.status < 500) result.errors4xx++;
    if (e.status >= 500) result.errors5xx++;
    result.sizeBytes += e.bytes;
    result.services.set(e.service, (result.services.get(e.service) ?? 0) + 1);
  }
  return result;
}

function top(list: Event[], key: (e: Event) => string, n: number): TopList {
  const counts = new Map<string, number>();
  for (const e of list) counts.set(key(e), (counts.get(key(e)) ?? 0) + 1);
  const sorted = [...counts].map(([k, requests]) => ({ key: k, requests })).sort((a, b) => b.requests - a.requests || a.key.localeCompare(b.key));
  return { items: sorted.slice(0, n), otherRequests: sorted.slice(n).reduce((a, i) => a + i.requests, 0) };
}

/** The answers a server holding these events would send for the window. */
export function serverAnswers(list: Event[] = events(), n = 100): { overview: Overview; traffic: TrafficMetrics } {
  const o = oracle(list);
  const interval = { from: WINDOW_FROM, to: WINDOW_TO, complete: true, granularity: 'minute' as const };
  const bucketMs = 300_000;
  const series = Array.from({ length: 12 }, (_, b) => {
    const from = Date.parse(WINDOW_FROM) + b * bucketMs;
    const inBucket = list.filter((e) => e.at >= from && e.at < from + bucketMs);
    return {
      start: new Date(from).toISOString(),
      requests: inBucket.length,
      errors: inBucket.filter((e) => e.status >= 400).length,
      p95Ms: 120,
      complete: true,
    };
  });
  return {
    overview: {
      interval,
      agents: { total: 1, online: 1, offline: 0, unknown: 0 },
      requests: { total: o.total, errors4xx: o.errors4xx, errors5xx: o.errors5xx },
      latency: { p50Ms: 40, p95Ms: 120, p99Ms: 300, averageMs: 55 },
      alerts: { triggered: 0 },
    },
    traffic: {
      interval,
      bucketMs,
      series,
      totals: { requests: o.total, errors4xx: o.errors4xx, errors5xx: o.errors5xx, sizeBytes: o.sizeBytes },
      top: {
        services: top(list, (e) => e.service, n),
        routers: top(list, (e) => e.router, n),
        hosts: top(list, (e) => e.host, n),
        paths: top(list, (e) => e.path, n),
        statuses: top(list, (e) => String(e.status), n),
      },
    },
  };
}
