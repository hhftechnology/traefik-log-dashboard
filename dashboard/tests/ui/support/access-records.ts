// A small in-memory log for the request explorer's tests. It answers
// listAccessLogs as the server would: newest first, every filter applied, a
// page at a time. Synthetic names and documentation addresses only.
import type { Request } from '@playwright/test';
import type { components } from '../../../src/api/schema';
import type { MockAnswer } from './api-mocks';
import { WINDOW_TO } from './summary-oracle';

export type AccessRecord = components['schemas']['AccessLogRecord'];

export const RECORDS = 250;

export const accessRecords: AccessRecord[] = Array.from({ length: RECORDS }, (_, i) => {
  const k = i % 10 < 5 ? 0 : i % 10 < 8 ? 1 : 2;
  return {
    id: `rec_${String(i).padStart(4, '0')}`,
    time: new Date(Date.parse(WINDOW_TO) - (i + 1) * 10_000).toISOString(),
    clientIp: `192.0.2.${1 + (i % 200)}`,
    method: i % 4 === 3 ? 'POST' : 'GET',
    host: `host-${k}.example.test`,
    path: `/synthetic/${i % 8}`,
    status: i % 10 === 0 ? 500 : i % 10 === 1 ? 404 : 200,
    durationMs: i % 10 === 0 ? 1200 : 20 + (i % 50),
    sizeBytes: 500 + i,
    service: `svc-0${k}@docker`,
    router: `router-${k}@docker`,
    entryPoint: 'websecure',
    countryCode: null,
  };
});

/** The records a set of query filters matches, worked out here and not in the app. */
export function matching(query: URLSearchParams): AccessRecord[] {
  const is = (name: string, value: unknown) => !query.has(name) || query.get(name) === String(value);
  const status = query.get('status');
  return accessRecords.filter(
    (r) =>
      is('service', r.service) &&
      is('router', r.router) &&
      is('host', r.host) &&
      is('method', r.method) &&
      (r.path ?? '').startsWith(query.get('pathPrefix') ?? '') &&
      (status === null || (status.endsWith('xx') ? String(r.status)[0] === status[0] : String(r.status) === status)),
  );
}

export function answerAccessLogs(request: Request): MockAnswer {
  const query = new URL(request.url()).searchParams;
  const all = matching(query);
  const start = Number(query.get('cursor') ?? 0);
  const end = start + Number(query.get('limit') ?? 50);
  return { status: 200, body: { items: all.slice(start, end), nextCursor: end < all.length ? String(end) : null } };
}
