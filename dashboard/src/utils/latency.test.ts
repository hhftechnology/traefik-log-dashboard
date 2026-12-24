// The response-time meters' tones and shared scale.
import { describe, expect, it } from 'vitest';
import { DEFAULT_LATENCY_THRESHOLDS, latencyScaleMax, latencyStatus, latencyTone, niceCeil } from './latency';

describe('latency thresholds', () => {
  it('tones below warning, from warning and from critical', () => {
    expect(latencyTone(199)).toBe('success');
    expect(latencyTone(200)).toBe('warning');
    expect(latencyTone(499)).toBe('warning');
    expect(latencyTone(500)).toBe('danger');
    expect(latencyTone(50, { warnMs: 40, criticalMs: 100 })).toBe('warning');
  });

  it('says the tone in words', () => {
    expect(latencyStatus(38)).toBe('Under 200 ms');
    expect(latencyStatus(420)).toBe('At or above 200 ms');
    expect(latencyStatus(900)).toBe('At or above 500 ms');
  });

  it('rounds the scale up to 1, 2 or 5 times a power of ten', () => {
    expect(niceCeil(1000)).toBe(1000);
    expect(niceCeil(1001)).toBe(2000);
    expect(niceCeil(2400)).toBe(5000);
    expect(niceCeil(0)).toBe(1);
  });

  it('keeps one scale for all percentiles: twice critical, or the largest above it', () => {
    expect(latencyScaleMax([38, 180, 420])).toBe(DEFAULT_LATENCY_THRESHOLDS.criticalMs * 2);
    expect(latencyScaleMax([40, 900, 3100])).toBe(5000);
    expect(latencyScaleMax([null, null, null])).toBe(1000);
  });
});
