import { describe, expect, it } from 'vitest';
import { percentile, summarize } from './latency';

describe('latency summary', () => {
  it('uses the nearest-rank percentile', () => {
    const samples = Array.from({ length: 20 }, (_, i) => i + 1); // 1..20
    expect(percentile(samples, 95)).toBe(19);
    expect(percentile(samples, 50)).toBe(10);
    expect(percentile(samples, 100)).toBe(20);
    expect(percentile(samples, 0)).toBe(1);
  });

  it('does not depend on the order of the samples', () => {
    expect(percentile([30, 10, 20], 95)).toBe(30);
    expect(summarize([30, 10, 20])).toEqual({ n: 3, p50: 20, p95: 30, max: 30 });
  });

  it('reports no value rather than zero for an empty run', () => {
    const empty = summarize([]);
    expect(empty.n).toBe(0);
    expect(empty.p95).toBeNaN();
    expect(empty.max).toBeNaN();
  });

  it('rejects a percentile outside 0 to 100', () => {
    expect(() => percentile([1], 101)).toThrow(RangeError);
  });
});
