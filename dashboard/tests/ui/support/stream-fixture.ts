// A live v1 log stream at a fixed rate, for the performance tests (T18.5).
//
// Unlike log-stream.ts, which answers each connection with a fixed body, this
// starts a small local server that keeps each connection open and writes
// `eventsPerSecond` log events a second, in ticks of `tickMs`, the way the
// dashboard server streams. The page's stream request is sent to it with
// route.continue, so the page sees its own URL and reads the events as they
// arrive. The server counts open connections per agent, so a test can check
// that the dashboard keeps one stream for the agent on screen and none for
// the others.
//
// Records vary in client address, service, method and status, so the table's
// filter, sort and the shared selection have something to work on; every
// address is from the documentation ranges (RFC 5737).
import http from 'node:http';
import type { AddressInfo, Socket } from 'node:net';
import type { Page } from '@playwright/test';
import { record } from './log-stream';

const CLIENTS = ['203.0.113.10', '203.0.113.27', '198.51.100.7', '198.51.100.44', '192.0.2.15', '192.0.2.200'];
const SERVICES = ['app@docker', 'api@docker', 'auth@docker', 'static@file'];
const METHODS = ['GET', 'GET', 'GET', 'POST', 'PUT', 'DELETE'];
const STATUSES = [200, 200, 200, 200, 204, 301, 404, 500];

/** The nth record of an agent: deterministic, stamped with the time it is sent. */
export function streamRecord(n: number) {
  const client = CLIENTS[n % CLIENTS.length];
  const status = STATUSES[(n * 7) % STATUSES.length];
  return record(n, {
    timestamp: new Date().toISOString(),
    clientHost: client,
    clientAddr: `${client}:51234`,
    requestMethod: METHODS[n % METHODS.length],
    requestPath: `/items/${n % 997}/detail`,
    downstreamStatus: status,
    originStatus: status,
    durationMs: 5 + ((n * 13) % 400),
    serviceName: SERVICES[(n >> 1) % SERVICES.length],
  });
}

export interface RateStream {
  /** Events a second for each open connection; can change during a test. */
  eventsPerSecond: number;
  /** Open connections now, by agent id. */
  open: Record<string, number>;
  /** The most connections that were open at once, by agent id. */
  maxOpen: Record<string, number>;
  /** Log events written, by agent id. */
  sent: Record<string, number>;
  /** Connections made, by agent id. */
  connections: Record<string, number>;
  /** Total open connections now. */
  openTotal(): number;
  /** Sends the page's stream requests to this server. Call after mockApi. */
  attach(page: Pick<Page, 'route'>): Promise<void>;
  close(): Promise<void>;
}

const frame = (event: string, data: unknown, id?: string) => `${id ? `id: ${id}\n` : ''}event: ${event}\ndata: ${JSON.stringify(data)}\n\n`;

export async function startRateStream(options: { eventsPerSecond: number; tickMs?: number }): Promise<RateStream> {
  const tickMs = options.tickMs ?? 50;
  const sockets = new Set<Socket>();
  const bump = (map: Record<string, number>, key: string, by: number) => {
    map[key] = (map[key] ?? 0) + by;
    return map[key];
  };

  const stream: RateStream = {
    eventsPerSecond: options.eventsPerSecond,
    open: {},
    maxOpen: {},
    sent: {},
    connections: {},
    openTotal: () => Object.values(stream.open).reduce((a, b) => a + b, 0),
    attach: async () => undefined,
    close: async () => undefined,
  };

  const server = http.createServer((req, res) => {
    const match = /^\/stream\/([^/?]+)/.exec(req.url ?? '');
    if (!match) {
      res.writeHead(404).end();
      return;
    }
    const agentId = decodeURIComponent(match[1]);
    const lastEventId = typeof req.headers['last-event-id'] === 'string' ? req.headers['last-event-id'] : null;
    const resumed = lastEventId ? /^cur_(.+)_(\d+)$/.exec(lastEventId) : null;
    let n = resumed && resumed[1] === agentId ? Number(resumed[2]) : 0;
    let seq = 0;
    let carry = 0;

    bump(stream.connections, agentId, 1);
    const now = bump(stream.open, agentId, 1);
    stream.maxOpen[agentId] = Math.max(stream.maxOpen[agentId] ?? 0, now);

    res.writeHead(200, { 'Content-Type': 'text/event-stream', 'Cache-Control': 'no-store', Connection: 'keep-alive' });
    if (lastEventId) res.write(frame('checkpoint', { seq: 0, cursor: lastEventId, agentId, at: new Date().toISOString() }, lastEventId));

    const timer = setInterval(() => {
      carry += (stream.eventsPerSecond * tickMs) / 1000;
      const count = Math.floor(carry);
      carry -= count;
      if (count === 0) return;
      let body = '';
      for (let i = 0; i < count; i += 1) {
        n += 1;
        seq += 1;
        body += frame(
          'log',
          { seq, agentId, source: { id: 'src-1', path: '/var/log/traefik/access.log', generation: 1 }, offset: n * 100, record: streamRecord(n) },
          `cur_${agentId}_${n}`,
        );
      }
      bump(stream.sent, agentId, count);
      res.write(body);
    }, tickMs);

    let closed = false;
    const done = () => {
      if (closed) return;
      closed = true;
      clearInterval(timer);
      bump(stream.open, agentId, -1);
    };
    req.on('close', done);
    res.on('close', done);
  });
  server.on('connection', (socket) => {
    sockets.add(socket);
    socket.on('close', () => sockets.delete(socket));
  });
  await new Promise<void>((resolve) => server.listen(0, '127.0.0.1', resolve));
  const { port } = server.address() as AddressInfo;

  stream.attach = async (page) => {
    await page.route(/\/api\/v1\/agents\/[^/]+\/logs\/stream(\?|$)/, async (route) => {
      const agentId = /\/agents\/([^/]+)\/logs\/stream/.exec(new URL(route.request().url()).pathname)?.[1] ?? '';
      await route.continue({ url: `http://127.0.0.1:${port}/stream/${agentId}` });
    });
  };
  stream.close = async () => {
    for (const socket of sockets) socket.destroy();
    await new Promise<void>((resolve) => server.close(() => resolve()));
  };
  return stream;
}
