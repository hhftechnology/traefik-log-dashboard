// The log store: one bounded buffer and one cursor per agent, counts from
// the store itself, and pause that holds the view while records keep
// arriving (#80, #223, D#110).
import { describe, expect, it, vi } from 'vitest';
import { numbersOf, streamLogEvent } from '@/test/stream-fixtures';
import { fromStreamEvent } from '@/utils/utils/log-utils';
import { createLogStore } from './log-store';

const A = 'agt-a';
const B = 'agt-b';

function feed(store: ReturnType<typeof createLogStore>, agentId: string, from: number, to: number, seqFrom = from) {
  for (let n = from, seq = seqFrom; n <= to; n += 1, seq += 1) store.ingest(agentId, streamLogEvent(agentId, n, seq));
}

describe('log store', () => {
  it('keeps the newest records up to the limit and counts every one received', () => {
    const store = createLogStore({ limit: 3, notifyDelayMs: 0 });
    store.select(A);
    feed(store, A, 1, 10);
    const state = store.getState();
    expect(numbersOf(state.logs)).toEqual([8, 9, 10]);
    expect(state.received).toBe(10);
    expect(store.cursorOf(A)).toBe(`cur_${A}_10`);
  });

  it('drops a record it already holds, without counting it again', () => {
    const store = createLogStore({ limit: 10, notifyDelayMs: 0 });
    store.select(A);
    feed(store, A, 1, 3);
    store.connectionOpened(A);
    feed(store, A, 2, 4, 1);
    expect(numbersOf(store.getState().logs)).toEqual([1, 2, 3, 4]);
    expect(store.getState().received).toBe(4);
  });

  // After a restart of the dashboard or the agent, recent records come again
  // as history, and the agent counts the generation of their file from one.
  it('drops a record it holds when it comes again with another generation', () => {
    const store = createLogStore({ limit: 50, notifyDelayMs: 0 });
    const from = (generation: number, n: number, seq: number, path?: string) => {
      const event = streamLogEvent(A, n, seq, path ? { requestPath: path } : {});
      event.data.source.generation = generation;
      store.ingest(A, event);
    };
    store.select(A);
    for (let n = 1; n <= 20; n += 1) from(4, n, n);
    store.connectionOpened(A);
    for (let n = 1; n <= 21; n += 1) from(1, n, n);
    expect(store.getState().logs).toHaveLength(21);
    expect(store.getState().received).toBe(21);
    // A rotated file holds another record at the same offset: both stay.
    from(5, 20, 22, '/another');
    expect(store.getState().logs).toHaveLength(22);
  });

  it('pause holds the view; resume adds what arrived, in order', () => {
    const store = createLogStore({ limit: 10, notifyDelayMs: 0 });
    store.select(A);
    feed(store, A, 1, 3);
    store.setPaused(true);
    feed(store, A, 4, 6);
    expect(numbersOf(store.getState().logs)).toEqual([1, 2, 3]);
    expect(store.getState()).toMatchObject({ paused: true, pending: 3, received: 6 });
    store.setPaused(false);
    expect(numbersOf(store.getState().logs)).toEqual([1, 2, 3, 4, 5, 6]);
    expect(store.getState()).toMatchObject({ paused: false, pending: 0 });
  });

  it('records dropped while paused past the limit are shown as a gap', () => {
    const store = createLogStore({ limit: 3, notifyDelayMs: 0 });
    store.select(A);
    feed(store, A, 1, 3);
    store.setPaused(true);
    feed(store, A, 4, 8);
    store.setPaused(false);
    const state = store.getState();
    expect(numbersOf(state.logs)).toEqual([6, 7, 8]);
    expect(state.gaps).toEqual([{ reason: 'paused_overflow', from: null, to: null, approxCount: 2 }]);
  });

  it('keeps each agent its own records and cursor', () => {
    const store = createLogStore({ limit: 10, notifyDelayMs: 0 });
    store.select(A);
    feed(store, A, 1, 3);
    store.select(B);
    feed(store, B, 1, 2);
    expect(numbersOf(store.getState().logs)).toEqual([1, 2]);
    expect(store.getState().received).toBe(2);
    store.select(A);
    expect(numbersOf(store.getState().logs)).toEqual([1, 2, 3]);
    expect(store.cursorOf(A)).toBe(`cur_${A}_3`);
    expect(store.cursorOf(B)).toBe(`cur_${B}_2`);
    // An event naming another agent never lands in this one.
    store.ingest(A, streamLogEvent(B, 9, 4));
    expect(numbersOf(store.getState().logs)).toEqual([1, 2, 3]);
  });

  it('a lower limit trims every agent at once', () => {
    const store = createLogStore({ limit: 10, notifyDelayMs: 0 });
    store.select(A);
    feed(store, A, 1, 8);
    store.setLimit(5);
    expect(numbersOf(store.getState().logs)).toEqual([4, 5, 6, 7, 8]);
    expect(store.getState().limit).toBe(5);
  });

  it('restores cached records only when it holds nothing newer, and marks them cached', () => {
    const store = createLogStore({ limit: 10, notifyDelayMs: 0 });
    store.select(A);
    const cached = [1, 2].map((n) => fromStreamEvent(streamLogEvent(A, n, n).data));
    store.hydrate(A, cached, `cur_${A}_2`);
    expect(store.getState()).toMatchObject({ isCached: true, received: 0 });
    expect(store.cursorOf(A)).toBe(`cur_${A}_2`);
    feed(store, A, 3, 3);
    expect(store.getState()).toMatchObject({ isCached: false, received: 1 });
    store.hydrate(A, [fromStreamEvent(streamLogEvent(A, 99, 1).data)], 'cur_old');
    expect(numbersOf(store.getState().logs)).toEqual([1, 2, 3]);
  });

  it('reset drops one agent; forgetAll drops every agent and the pause', () => {
    const store = createLogStore({ limit: 10, notifyDelayMs: 0 });
    store.select(A);
    feed(store, A, 1, 2);
    const resets = store.getState().resets;
    store.reset(A);
    expect(store.getState()).toMatchObject({ received: 0, logs: [], resets: resets + 1 });
    expect(store.cursorOf(A)).toBeNull();
    feed(store, A, 3, 3);
    store.setPaused(true);
    store.forgetAll();
    expect(store.getState()).toMatchObject({ agentId: null, paused: false, logs: [] });
    expect(store.cursorOf(A)).toBeNull();
  });

  it('streams in with notifications coalesced; flush sends one at once', () => {
    vi.useFakeTimers();
    try {
      const store = createLogStore({ limit: 10, notifyDelayMs: 100 });
      const listener = vi.fn();
      store.select(A);
      store.subscribe(listener);
      feed(store, A, 1, 5);
      expect(listener).toHaveBeenCalledTimes(0);
      vi.advanceTimersByTime(100);
      expect(listener).toHaveBeenCalledTimes(1);
      expect(store.getState().received).toBe(5);
    } finally {
      vi.useRealTimers();
    }
  });
});
