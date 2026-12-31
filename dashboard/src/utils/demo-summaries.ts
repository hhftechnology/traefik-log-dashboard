// Made-up summaries for the public demo page, which has no session and so no
// server summaries. They have the contract's shape and are generated from
// the requested range alone, so the demo shows the same cards, markers and
// "Other" rows as a real dashboard without counting browser rows.
import type { Overview, SummaryFetcher, TrafficMetrics } from '@/hooks/useSummaries';

const WIDTHS_MS = [60_000, 300_000, 900_000, 3_600_000, 86_400_000];
export const DEMO_SERVICES = Array.from({ length: 17 }, (_, i) => `demo-svc-${String(i + 1).padStart(2, '0')}@docker`);
export const DEMO_ROUTERS = ['web-secure@docker', 'api@docker', 'auth@docker', 'static@file', 'admin@file', 'metrics@internal'];
export const DEMO_PATHS = ['/', '/store/orders', '/account/users', '/login', '/static/app.js', '/health', '/store/cart', '/search'];
export const DEMO_HOSTS = ['shop.example.test', 'api.example.test', 'admin.example.test'];
export const DEMO_STATUSES: [string, number][] = [['200', 0.82], ['304', 0.06], ['301', 0.02], ['404', 0.05], ['401', 0.02], ['500', 0.02], ['503', 0.01]];

/** A stable pseudo-random number in [0, 1) for a bucket start. */
export function noise(seed: number): number {
  const x = Math.sin(seed / 997) * 10000;
  return x - Math.floor(x);
}

function split(total: number, keys: string[], cap: number): TrafficMetrics['top']['services'] {
  const weights = keys.map((_, i) => 1 / (i + 1.5));
  const sum = weights.reduce((a, b) => a + b, 0);
  const counts = weights.map((w) => Math.floor((total * w) / sum));
  counts[0] += total - counts.reduce((a, b) => a + b, 0);
  const items = keys.map((key, i) => ({ key, requests: counts[i] })).filter((item) => item.requests > 0);
  const shown = items.slice(0, cap);
  return { items: shown, otherRequests: items.slice(cap).reduce((a, item) => a + item.requests, 0) };
}

export const fetchDemoSummaries: SummaryFetcher = async ({ from, to, top }, signal) => {
  if (signal.aborted) throw new DOMException('Aborted', 'AbortError');
  const start = Date.parse(from);
  const end = Date.parse(to);
  const width = WIDTHS_MS.find((w) => (end - start) / w <= 500) ?? WIDTHS_MS[WIDTHS_MS.length - 1];
  const first = Math.floor(start / width) * width;
  const now = Date.now();

  const series: TrafficMetrics['series'] = [];
  for (let t = first; t < end; t += width) {
    const perMinute = 40 + Math.round(noise(t) * 25);
    const requests = Math.round((perMinute * width) / 60_000);
    const errors = Math.round(requests * (0.05 + noise(t + 1) * 0.06));
    series.push({ start: new Date(t).toISOString(), requests, errors, p95Ms: 120 + Math.round(noise(t + 2) * 180), complete: t + width <= now });
  }

  const total = series.reduce((sum, bucket) => sum + (bucket.requests ?? 0), 0);
  const statusItems = DEMO_STATUSES.map(([key, share]) => ({ key, requests: Math.round(total * share) }));
  statusItems[0].requests += total - statusItems.reduce((a, item) => a + item.requests, 0);
  const errors4xx = statusItems.filter((s) => s.key.startsWith('4')).reduce((a, s) => a + s.requests, 0);
  const errors5xx = statusItems.filter((s) => s.key.startsWith('5')).reduce((a, s) => a + s.requests, 0);
  const interval = {
    from: new Date(first).toISOString(),
    to: new Date(first + series.length * width).toISOString(),
    complete: series.every((bucket) => bucket.complete),
    granularity: width < 3_600_000 ? ('minute' as const) : width < 86_400_000 ? ('hour' as const) : ('day' as const),
  };

  const traffic: TrafficMetrics = {
    interval,
    bucketMs: width,
    series,
    totals: { requests: total, errors4xx, errors5xx, sizeBytes: total * 6_350 },
    top: {
      services: split(total, DEMO_SERVICES, top),
      routers: split(total, DEMO_ROUTERS, top),
      hosts: split(total, DEMO_HOSTS, top),
      paths: split(total, DEMO_PATHS, top),
      statuses: { items: statusItems.sort((a, b) => b.requests - a.requests), otherRequests: 0 },
    },
  };
  const overview: Overview = {
    interval,
    agents: { total: 1, online: 1, offline: 0, unknown: 0 },
    requests: { total, errors4xx, errors5xx },
    latency: { p50Ms: 42, p95Ms: 210, p99Ms: 480, averageMs: 67 },
    alerts: { triggered: 0 },
  };
  return { overview, traffic };
};
