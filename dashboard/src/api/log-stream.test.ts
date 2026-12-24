// The v1 stream client against the contract's stream fixtures
// (api/fixtures/stream) and a fake server: frames split anywhere, the
// cursor sent back as Last-Event-ID, a refused cursor dropped, and the
// answers that end following (403, end without retryAfterMs).
import { readFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';
import { describe, expect, it, vi } from 'vitest';
import { backoffMs, createSseParser, followLogStream, parseStreamEvent, type SseFrame, type StreamEvent, type StreamStatus } from './log-stream';

const here = dirname(fileURLToPath(import.meta.url));
const streamFixtures = join(here, '..', '..', '..', 'api', 'fixtures', 'stream');

/** A fixture file: one HTTP response as a client receives it. */
function fixture(name: string): { status: number; body: string } {
  const text = readFileSync(join(streamFixtures, `${name}.sse`), 'utf8');
  const split = text.search(/\r?\n\r?\n/);
  const status = Number(text.slice(0, split).split(/\r?\n/)[0].split(' ')[1]);
  return { status, body: text.slice(split).replace(/^\r?\n\r?\n/, '') };
}

function framesOf(body: string, chunkSize = body.length): SseFrame[] {
  const frames: SseFrame[] = [];
  const parser = createSseParser((frame) => frames.push(frame));
  for (let i = 0; i < body.length; i += chunkSize) parser.push(body.slice(i, i + chunkSize));
  return frames;
}

describe('createSseParser', () => {
  it('reads the basic fixture: three logs and a checkpoint, comments skipped', () => {
    const events = framesOf(fixture('valid-basic').body).map(parseStreamEvent);
    expect(events.map((e) => e?.type)).toEqual(['log', 'log', 'log', 'checkpoint']);
    const first = events[0] as Extract<StreamEvent, { type: 'log' }>;
    expect(first.id).toBe('c1-agt-fixture-1-g1-o00000000');
    expect(first.data.seq).toBe(1);
  });

  it('gives the same frames however the bytes are split', () => {
    for (const name of ['valid-split-frames', 'valid-rotation-gap', 'valid-basic']) {
      const body = fixture(name).body;
      const whole = framesOf(body);
      expect(whole.length).toBeGreaterThan(0);
      for (const size of [1, 2, 3, 7, 64]) expect(framesOf(body, size)).toEqual(whole);
      expect(framesOf(body.replace(/\r?\n/g, '\r\n'), 5)).toEqual(whole);
    }
  });

  it('reads the gap and the end events', () => {
    const gap = framesOf(fixture('valid-rotation-gap').body).map(parseStreamEvent).find((e) => e?.type === 'gap');
    expect(gap).toMatchObject({ type: 'gap', data: { reason: 'rotated', afterSeq: 2 } });
    const end = framesOf(fixture('valid-end-timeout').body).map(parseStreamEvent).find((e) => e?.type === 'end');
    expect(end).toMatchObject({ type: 'end', data: { reason: 'timeout', retryAfterMs: 1000 } });
  });

  it('drops frames that are not a readable event', () => {
    for (const name of ['invalid-missing-seq', 'invalid-truncated-json']) {
      const events = framesOf(fixture(name).body).map(parseStreamEvent);
      expect(events).toContain(null);
    }
  });
});

describe('backoffMs', () => {
  it('doubles from 1 s up to 30 s', () => {
    expect([1, 2, 3, 4, 5, 6, 7].map(backoffMs)).toEqual([1000, 2000, 4000, 8000, 16000, 30000, 30000]);
  });
});

function textResponse(status: number, body: string, type = 'text/event-stream'): Response {
  return new Response(body, { status, headers: { 'Content-Type': type } });
}

async function follow(fetchImpl: typeof fetch, options: { cursor?: string | null; maxConnections?: number } = {}) {
  const controller = new AbortController();
  const events: StreamEvent[] = [];
  const statuses: StreamStatus[] = [];
  let cursor = options.cursor ?? null;
  let connections = 0;
  const counting = ((input: RequestInfo | URL, init?: RequestInit) => {
    connections += 1;
    if (connections > (options.maxConnections ?? 5)) controller.abort();
    return fetchImpl(input, init);
  }) as typeof fetch;
  await followLogStream({
    agentId: 'agt-fixture-1',
    signal: controller.signal,
    fetchImpl: counting,
    sleep: async () => undefined,
    cursor: () => cursor,
    dropCursor: () => {
      cursor = null;
    },
    onEvent: (event) => {
      events.push(event);
      if (event.type === 'log' && event.id) cursor = event.id;
      if (event.type === 'checkpoint') cursor = event.data.cursor;
    },
    onStatus: (status) => statuses.push(status),
  });
  return { events, statuses, connections, cursor };
}

describe('followLogStream', () => {
  it('sends the last cursor as Last-Event-ID when it reconnects', async () => {
    const seen: (string | null)[] = [];
    const fetchImpl = vi.fn(async (_input: RequestInfo | URL, init?: RequestInit) => {
      seen.push(new Headers(init?.headers).get('Last-Event-ID'));
      return textResponse(200, fixture('valid-basic').body);
    }) as unknown as typeof fetch;
    const result = await follow(fetchImpl, { maxConnections: 2 });
    expect(seen[0]).toBeNull();
    expect(seen[1]).toBe('c1-agt-fixture-1-g1-o00001290');
    expect(result.events.filter((e) => e.type === 'log')).toHaveLength(6);
  });

  it('drops a cursor the server refuses and starts again without one', async () => {
    const seen: (string | null)[] = [];
    const refused = fixture('error-cross-agent-cursor');
    const fetchImpl = (async (_input: RequestInfo | URL, init?: RequestInit) => {
      const last = new Headers(init?.headers).get('Last-Event-ID');
      seen.push(last);
      if (last === 'c1-other-agent') return textResponse(refused.status, refused.body, 'application/json');
      return textResponse(200, fixture('valid-end-timeout').body.replace(/"retryAfterMs":\s*\d+/, '"retryAfterMs":null'));
    }) as typeof fetch;
    const result = await follow(fetchImpl, { cursor: 'c1-other-agent' });
    expect(seen).toEqual(['c1-other-agent', null]);
    expect(result.statuses.at(-1)).toMatchObject({ state: 'stopped', reason: 'timeout' });
  });

  it('stops on a 403 and does not ask again', async () => {
    const denied = fixture('error-agent-forbidden');
    const fetchImpl = vi.fn(async () => textResponse(denied.status, denied.body, 'application/json')) as unknown as typeof fetch;
    const result = await follow(fetchImpl);
    expect(result.connections).toBe(1);
    expect(result.statuses.at(-1)).toMatchObject({ state: 'stopped', error: { status: 403, code: 'forbidden' } });
  });

  it('waits longer after each connection that brings nothing', async () => {
    const delays: number[] = [];
    const controller = new AbortController();
    let calls = 0;
    await followLogStream({
      agentId: 'agt-fixture-1',
      signal: controller.signal,
      fetchImpl: (async () => {
        calls += 1;
        if (calls > 3) controller.abort();
        return textResponse(502, '{"error":"agent_unreachable","message":"x","requestId":"r1"}', 'application/json');
      }) as typeof fetch,
      sleep: async (ms) => {
        delays.push(ms);
      },
      cursor: () => null,
      dropCursor: () => undefined,
      onEvent: () => undefined,
      onStatus: () => undefined,
    });
    expect(delays.slice(0, 3)).toEqual([1000, 2000, 4000]);
  });
});
