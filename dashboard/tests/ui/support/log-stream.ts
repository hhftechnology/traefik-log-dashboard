// A fake v1 log stream for browser tests. Record n of an agent has
// requestCount n, path /items/n and a time n seconds after a fixed start;
// its cursor is cur_<agent>_<n>. Each connection sends the next
// `perConnection` records and ends with end{timeout} and a resume cursor,
// so the app reconnects with Last-Event-ID; once everything is sent a
// connection sends only an end that asks the app to come back later.
//
// Register it after mockApi: later routes are tried first.
import type { Page, Request } from '@playwright/test';
import type { components } from '../../../src/api/schema';

type LogRecord = components['schemas']['LogRecord'];

const BASE_MS = Date.parse('2026-01-02T03:04:05.678Z');

export function record(n: number, overrides: Partial<LogRecord> = {}): LogRecord {
  return {
    format: 'json',
    timestamp: new Date(BASE_MS + n * 1000).toISOString(),
    clientHost: '203.0.113.10',
    clientAddr: '203.0.113.10:51234',
    clientPort: 51234,
    clientUsername: null,
    requestMethod: 'GET',
    requestScheme: 'https',
    requestProtocol: 'HTTP/2.0',
    requestHost: 'app.example.com',
    requestPort: 443,
    requestAddr: 'app.example.com',
    requestPath: `/items/${n}`,
    downstreamStatus: 200,
    originStatus: 200,
    durationMs: 12,
    originDurationMs: 10,
    overheadMs: 2,
    requestContentBytes: 0,
    originContentBytes: 1532,
    downstreamContentBytes: 1532,
    requestCount: n,
    retryAttempts: 0,
    entryPointName: 'websecure',
    routerName: 'app@docker',
    serviceName: 'app@docker',
    serviceUrl: 'http://192.0.2.20:8080',
    serviceAddr: '192.0.2.20:8080',
    headers: { request: {}, origin: {}, downstream: {} },
    ...overrides,
  } as LogRecord;
}

export interface StreamRequest {
  agentId: string;
  lastEventId: string | null;
  /** How many recent records the app asked for. */
  tail: string | null;
}

export interface FakeStream {
  /** Every stream request, in order. */
  requests: StreamRequest[];
  /** Records each agent has to send; raise it to send more later. */
  totals: Record<string, number>;
}

export interface FakeStreamOptions {
  totals: Record<string, number>;
  perConnection?: number;
  /** How long the app waits before it reconnects once everything is sent. */
  idleRetryMs?: number;
  /** Record overrides by agent and record number. */
  records?: Record<string, Record<number, Partial<LogRecord>>>;
}

const frame = (event: string, data: unknown, id?: string) => `${id ? `id: ${id}\n` : ''}event: ${event}\ndata: ${JSON.stringify(data)}\n\n`;

export async function mockLogStream(page: Pick<Page, 'route'>, options: FakeStreamOptions): Promise<FakeStream> {
  const perConnection = options.perConnection ?? 1000;
  const idleRetryMs = options.idleRetryMs ?? 60_000;
  const stream: FakeStream = { requests: [], totals: { ...options.totals } };

  await page.route(/\/api\/v1\/agents\/[^/]+\/logs\/stream(\?|$)/, async (route) => {
    const request: Request = route.request();
    const agentId = decodeURIComponent(/\/agents\/([^/]+)\/logs\/stream/.exec(new URL(request.url()).pathname)?.[1] ?? '');
    const lastEventId = (await request.allHeaders())['last-event-id'] ?? null;
    stream.requests.push({ agentId, lastEventId, tail: new URL(request.url()).searchParams.get('tail') });

    const match = lastEventId ? /^cur_(.+)_(\d+)$/.exec(lastEventId) : null;
    if (lastEventId && match?.[1] !== agentId) {
      await route.fulfill({
        status: 400,
        contentType: 'application/json',
        body: JSON.stringify({ error: 'cursor_invalid', message: 'The resume position belongs to another agent.', requestId: 'synthetic-request-0100' }),
      });
      return;
    }
    const after = match ? Number(match[2]) : 0;
    const last = Math.min(stream.totals[agentId] ?? 0, after + perConnection);
    let body = lastEventId ? frame('checkpoint', { seq: 0, cursor: lastEventId, agentId, at: '2026-01-02T03:04:06.000Z' }, lastEventId) : '';
    for (let n = after + 1, seq = 1; n <= last; n += 1, seq += 1) {
      const data = {
        seq,
        agentId,
        source: { id: 'src-1', path: '/var/log/traefik/access.log', generation: 1 },
        offset: n * 100,
        record: record(n, options.records?.[agentId]?.[n]),
      };
      body += frame('log', data, `cur_${agentId}_${n}`);
    }
    const resumeCursor = last > 0 ? `cur_${agentId}_${last}` : null;
    body += frame('end', { reason: 'timeout', retryAfterMs: last > after ? 0 : idleRetryMs, resumeCursor });
    await route.fulfill({ status: 200, contentType: 'text/event-stream', headers: { 'Cache-Control': 'no-store' }, body });
  });
  return stream;
}
