// Made-up access records for the public demo page, so drilling down works
// there too. They use the same names as demo-summaries.ts, documentation
// addresses only (RFC 5737), and depend on the query alone.
import type { AccessLogFetcher } from '@/hooks/useAccessLogs';
import type { AccessLogRecord } from '@/utils/explore';
import { DEMO_HOSTS, DEMO_PATHS, DEMO_ROUTERS, DEMO_SERVICES, DEMO_STATUSES, noise } from '@/utils/demo-summaries';

const METHODS = ['GET', 'GET', 'GET', 'POST', 'GET', 'PUT', 'DELETE'] as const;
const NETWORKS = ['192.0.2', '198.51.100', '203.0.113'];
const TOTAL = 240;

/** Picks from a list, favoring its start as the demo rankings do. */
const pick = <T,>(list: readonly T[], n: number): T => list[Math.floor(n * n * list.length)];

export const fetchDemoAccessLogs: AccessLogFetcher = async ({ filters, from, to, limit, cursor }, signal) => {
  if (signal.aborted) throw new DOMException('Aborted', 'AbortError');
  const start = cursor ? Number(cursor) : 0;
  const end = Date.parse(to);
  const step = (end - Date.parse(from)) / TOTAL;
  const codes = DEMO_STATUSES.map(([code]) => code);
  const statuses = !filters.status
    ? codes
    : filters.status.endsWith('xx')
      ? codes.filter((code) => code[0] === filters.status![0])
      : codes.filter((code) => code === filters.status);
  const paths = DEMO_PATHS.filter((path) => path.startsWith(filters.path ?? '/'));
  const known = (value: string | undefined, list: readonly string[]) => value === undefined || list.includes(value);
  const matches =
    statuses.length > 0 &&
    paths.length > 0 &&
    known(filters.service, DEMO_SERVICES) &&
    known(filters.router, DEMO_ROUTERS) &&
    known(filters.host, DEMO_HOSTS) &&
    known(filters.method, METHODS);

  const items: AccessLogRecord[] = [];
  for (let i = start; matches && i < Math.min(start + limit, TOTAL); i++) {
    const n = (salt: number) => noise(i * 31 + salt * 7919 + 1);
    const status = Number(pick(statuses, n(1)));
    items.push({
      id: `demo-${i}`,
      time: new Date(end - (i + 1) * step).toISOString(),
      clientIp: `${NETWORKS[i % NETWORKS.length]}.${1 + Math.floor(n(2) * 254)}`,
      method: filters.method ?? METHODS[Math.floor(n(3) * METHODS.length)],
      host: filters.host ?? pick(DEMO_HOSTS, n(4)),
      path: pick(paths, n(5)),
      status,
      durationMs: Math.round((status >= 500 ? 900 : 20) + n(6) * 180),
      sizeBytes: Math.round(300 + n(7) * 12_000),
      service: filters.service ?? pick(DEMO_SERVICES, n(8)),
      router: filters.router ?? pick(DEMO_ROUTERS, n(9)),
      entryPoint: 'websecure',
      countryCode: null,
    });
  }
  return { items, nextCursor: matches && start + limit < TOTAL ? String(start + limit) : null };
};
