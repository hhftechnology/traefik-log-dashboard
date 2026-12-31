// Synthetic v1 stream events and a fake stream server for the unit tests of
// the stream client, the cursor rules and the log store. Record n of an
// agent carries requestCount n, so a test can check that no record is
// missing or repeated; its cursor is cur_<agent>_<n>.
import type { LogEvent, StreamEvent } from '@/api/log-stream';

const BASE_MS = Date.parse('2026-01-02T03:04:05.678Z');

export function streamLogRecord(n: number, overrides: Partial<LogEvent['record']> = {}): LogEvent['record'] {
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
  } as LogEvent['record'];
}

export function streamLogEvent(agentId: string, n: number, seq: number, overrides: Partial<LogEvent['record']> = {}): Extract<StreamEvent, { type: 'log' }> {
  const data = {
    seq,
    agentId,
    source: { id: 'src-1', path: '/var/log/traefik/access.log', generation: 1 },
    offset: n * 100,
    record: streamLogRecord(n, overrides),
  } as unknown as LogEvent;
  return { type: 'log', id: `cur_${agentId}_${n}`, data };
}

/** The record numbers (requestCount) of logs, in order. */
export const numbersOf = (logs: { RequestCount: number }[]) => logs.map((log) => log.RequestCount);

export interface FakeStreamServer {
  fetch: typeof fetch;
  /** Connections open now, the most open at once, and all made. */
  stats: { open: number; maxOpen: number; connections: number; refusedCursors: number; cursorsSent: (string | null)[] };
}

/**
 * Serves each agent's records 1..total in connections of `perConnection`
 * records, each ending with end{timeout, retryAfterMs 0}; once all are sent
 * a connection stays open, idle, until it is aborted, as a live stream
 * would. A resumed connection opens with a checkpoint whose seq is 0. A
 * cursor of another agent is refused with 400 cursor_invalid.
 */
export function createFakeStreamServer(totals: Record<string, number>, perConnection = 500, piece = 50): FakeStreamServer {
  const stats = { open: 0, maxOpen: 0, connections: 0, refusedCursors: 0, cursorsSent: [] as (string | null)[] };

  const frame = (event: string, data: unknown, id?: string) => `${id ? `id: ${id}\n` : ''}event: ${event}\ndata: ${JSON.stringify(data)}\n\n`;

  const fetchImpl = (async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = String(input);
    const agentId = decodeURIComponent(/\/agents\/([^/]+)\/logs\/stream/.exec(url)?.[1] ?? '');
    const cursor = new Headers(init?.headers).get('Last-Event-ID');
    stats.cursorsSent.push(cursor);
    const match = cursor ? /^cur_(.+)_(\d+)$/.exec(cursor) : null;
    if (cursor && (!match || match[1] !== agentId)) {
      stats.refusedCursors += 1;
      return new Response(JSON.stringify({ error: 'cursor_invalid', message: 'Another agent’s cursor.', requestId: 'req-1' }), {
        status: 400,
        headers: { 'Content-Type': 'application/json' },
      });
    }
    const total = totals[agentId] ?? 0;
    // Without a cursor the stream starts at record 1, as a fresh agent would.
    const after = match ? Number(match[2]) : 0;
    const last = Math.min(total, after + perConnection);
    const pieces: string[] = [];
    if (cursor) pieces.push(frame('checkpoint', { seq: 0, cursor, agentId, at: '2026-01-02T03:04:06.000Z' }, cursor));
    let text = '';
    for (let n = after + 1, seq = 1; n <= last; n += 1, seq += 1) {
      const event = streamLogEvent(agentId, n, seq);
      text += frame('log', event.data, event.id ?? undefined);
      if (seq % piece === 0) {
        pieces.push(text);
        text = '';
      }
    }
    if (text) pieces.push(text);
    const idle = last === after;
    if (!idle) pieces.push(frame('end', { reason: 'timeout', retryAfterMs: 0, resumeCursor: `cur_${agentId}_${last}` }));

    stats.connections += 1;
    stats.open += 1;
    stats.maxOpen = Math.max(stats.maxOpen, stats.open);
    let closed = false;
    const close = () => {
      if (closed) return;
      closed = true;
      stats.open -= 1;
    };
    const encoder = new TextEncoder();
    const body = new ReadableStream<Uint8Array>({
      start(controller) {
        init?.signal?.addEventListener('abort', () => {
          close();
          try {
            controller.error(new DOMException('The operation was aborted.', 'AbortError'));
          } catch {
            // Already closed.
          }
        });
      },
      async pull(controller) {
        await new Promise((resolve) => setTimeout(resolve, 0));
        if (closed) return;
        const next = pieces.shift();
        if (next !== undefined) {
          controller.enqueue(encoder.encode(next));
        } else if (!idle) {
          close();
          controller.close();
        } else {
          // Idle: nothing more until the client goes away.
          await new Promise<void>((resolve) => init?.signal?.addEventListener('abort', () => resolve()));
        }
      },
      cancel() {
        close();
      },
    });
    return new Response(body, { status: 200, headers: { 'Content-Type': 'text/event-stream' } });
  }) as typeof fetch;

  return { fetch: fetchImpl, stats };
}
