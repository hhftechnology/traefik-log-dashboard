// Reproduce-first for T17.4: 5,000 numbered records through the stream
// runner and the log store, with a switch to another agent and back in the
// middle. At most one stream is open at any time, no record is missing or
// repeated across the switch, the counts come from the store, and no agent
// is ever sent another agent's cursor (the fake server refuses one).
import { describe, expect, it } from 'vitest';
import { createFakeStreamServer, numbersOf } from '@/test/stream-fixtures';
import { createLogStore, type LogStore } from '@/utils/stores/log-store';
import { runLogStream } from './useLogStream';

const A = 'agt-a';
const B = 'agt-b';
const immediately = async () => undefined;

async function until(check: () => boolean, what: string, timeoutMs = 10_000): Promise<void> {
  const started = Date.now();
  while (!check()) {
    if (Date.now() - started > timeoutMs) throw new Error(`timed out waiting for ${what}`);
    await new Promise((resolve) => setTimeout(resolve, 1));
  }
}

function start(store: LogStore, agentId: string, fetchImpl: typeof fetch) {
  const controller = new AbortController();
  const done = runLogStream({ agentId, signal: controller.signal, store, fetchImpl, persist: false, sleep: immediately });
  return {
    stop: async () => {
      controller.abort();
      await done;
    },
  };
}

const receivedOf = (store: LogStore) => {
  store.flush();
  return store.getState().received;
};

describe('runLogStream', () => {
  for (const limit of [1000, 2000, 5000]) {
    it(`keeps the newest ${limit} of 5,000 records and counts all 5,000`, async () => {
      const server = createFakeStreamServer({ [A]: 5000 });
      const store = createLogStore({ limit, notifyDelayMs: 0 });
      store.select(A);
      const run = start(store, A, server.fetch);
      await until(() => receivedOf(store) === 5000, '5,000 records');
      await run.stop();

      const state = store.getState();
      expect(state.received).toBe(5000);
      expect(state.logs).toHaveLength(limit);
      expect(numbersOf(state.logs)).toEqual(Array.from({ length: limit }, (_, i) => 5000 - limit + 1 + i));
      expect(server.stats.maxOpen).toBe(1);
      expect(server.stats.open).toBe(0);
    });
  }

  it('switching agent mid-stream and back loses and repeats nothing, with one stream open at a time', async () => {
    const server = createFakeStreamServer({ [A]: 5000, [B]: 300 });
    const store = createLogStore({ limit: 2000, notifyDelayMs: 0 });

    store.select(A);
    let run = start(store, A, server.fetch);
    await until(() => receivedOf(store) >= 2500, 'half of agent A');
    await run.stop();
    expect(server.stats.open).toBe(0);

    store.select(B);
    run = start(store, B, server.fetch);
    await until(() => receivedOf(store) === 300, 'agent B');
    await run.stop();
    expect(numbersOf(store.getState().logs)).toEqual(Array.from({ length: 300 }, (_, i) => i + 1));

    store.select(A);
    run = start(store, A, server.fetch);
    await until(() => receivedOf(store) === 5000, 'the rest of agent A');
    await run.stop();

    const state = store.getState();
    expect(state.agentId).toBe(A);
    // Counted once each: a repeat would be dropped, a hole would leave it short.
    expect(state.received).toBe(5000);
    expect(numbersOf(state.logs)).toEqual(Array.from({ length: 2000 }, (_, i) => 3001 + i));
    expect(state.gaps).toEqual([]);
    expect(server.stats.maxOpen).toBe(1);
    expect(server.stats.refusedCursors).toBe(0);
  });

  it('asks for as many recent records as the view shows, up to what the server allows (#198)', async () => {
    for (const [limit, tail] of [[500, '500'], [10_000, '5000']] as const) {
      const server = createFakeStreamServer({ [A]: 1 });
      const urls: string[] = [];
      const store = createLogStore({ limit, notifyDelayMs: 0 });
      store.select(A);
      const run = start(store, A, ((input: RequestInfo | URL, init?: RequestInit) => {
        urls.push(String(input));
        return server.fetch(input, init);
      }) as typeof fetch);
      await until(() => receivedOf(store) === 1, 'the record');
      await run.stop();
      expect(new URL(urls[0], 'http://127.0.0.1').searchParams.get('tail')).toBe(tail);
    }
  });
});
