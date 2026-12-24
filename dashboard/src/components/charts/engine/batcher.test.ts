// Streaming updates reach a chart at most once per interval, and the newest
// waiting value is never lost.
import { describe, expect, it } from 'vitest';
import { createBatcher, type BatcherClock } from './batcher';

function fakeClock() {
  let now = 0;
  const timers = new Map<number, { at: number; fn: () => void }>();
  let id = 0;
  const clock: BatcherClock = {
    now: () => now,
    setTimeout: (fn, ms) => {
      id += 1;
      timers.set(id, { at: now + ms, fn });
      return id;
    },
    clearTimeout: (handle) => {
      timers.delete(handle as number);
    },
  };
  const advance = (ms: number) => {
    now += ms;
    for (const [key, timer] of [...timers]) {
      if (timer.at <= now) {
        timers.delete(key);
        timer.fn();
      }
    }
  };
  return { clock, advance, pending: () => timers.size };
}

describe('createBatcher', () => {
  it('delivers the first value at once and holds the next ones until the interval ends', () => {
    const { clock, advance } = fakeClock();
    const seen: number[] = [];
    const batcher = createBatcher<number>((v) => seen.push(v), 1000, clock);
    batcher.push(1);
    expect(seen).toEqual([1]);
    advance(100);
    batcher.push(2);
    advance(100);
    batcher.push(3);
    expect(seen).toEqual([1]);
    advance(800);
    expect(seen).toEqual([1, 3]);
  });

  it('redraws at most once per interval under a steady stream', () => {
    const { clock, advance } = fakeClock();
    const seen: number[] = [];
    const batcher = createBatcher<number>((v) => seen.push(v), 1000, clock);
    for (let i = 0; i < 100; i += 1) {
      batcher.push(i);
      advance(100);
    }
    advance(1000);
    // 10 seconds of updates every 100 ms: one delivery a second, the last value included.
    expect(seen.length).toBeLessThanOrEqual(11);
    expect(seen.at(-1)).toBe(99);
  });

  it('flushes the waiting value on request and cancels without delivering', () => {
    const { clock, advance, pending } = fakeClock();
    const seen: string[] = [];
    const batcher = createBatcher<string>((v) => seen.push(v), 1000, clock);
    batcher.push('a');
    batcher.push('b');
    batcher.flush();
    expect(seen).toEqual(['a', 'b']);
    batcher.push('c');
    batcher.cancel();
    expect(pending()).toBe(0);
    advance(5000);
    expect(seen).toEqual(['a', 'b']);
  });
});
