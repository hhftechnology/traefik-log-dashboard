import { afterEach, describe, expect, it, vi } from 'vitest';
import {
  calculateAverage,
  calculateChange,
  calculatePercentile,
  cn,
  debounce,
  extractUserAgentIdentifier,
  formatBytes,
  formatDuration,
  formatNumber,
  formatPercentage,
  getStatusCategory,
  groupBy,
  parseUserAgent,
  safeJSONParse,
  sleep,
  timeAgo,
  truncate,
} from './utils';

afterEach(() => {
  vi.useRealTimers();
});

describe('cn', () => {
  it('joins, drops falsy values and lets the later class win', () => {
    expect(cn('p-2', false, undefined, 'p-4')).toBe('p-4');
    expect(cn('text-sm', ['font-semibold', { hidden: false, block: true }])).toBe('text-sm font-semibold block');
  });

  it('knows YADS theme names, so an override replaces the YADS class', () => {
    expect(cn('rounded-container-inner', 'rounded-button')).toBe('rounded-button');
    expect(cn('duration-fast-min', 'duration-slow')).toBe('duration-slow');
  });
});

describe('formatting', () => {
  it('formats numbers with thousands separators', () => {
    expect(formatNumber(0)).toBe('0');
    expect(formatNumber(1234567)).toBe('1,234,567');
    expect(formatNumber(-1500.5)).toBe('-1,500.5');
  });

  it('formats bytes in binary units', () => {
    expect(formatBytes(0)).toBe('0 Bytes');
    expect(formatBytes(512)).toBe('512 Bytes');
    expect(formatBytes(1024)).toBe('1 KB');
    expect(formatBytes(1536, 1)).toBe('1.5 KB');
    expect(formatBytes(1048576)).toBe('1 MB');
    expect(formatBytes(1500, -1)).toBe('1 KB');
  });

  it('formats nanosecond durations', () => {
    expect(formatDuration(999)).toBe('999ns');
    expect(formatDuration(1500)).toBe('1.50μs');
    expect(formatDuration(2_500_000)).toBe('2.50ms');
    expect(formatDuration(3_000_000_000)).toBe('3.00s');
  });

  it('formats percentages', () => {
    expect(formatPercentage(12.345)).toBe('12.3%');
    expect(formatPercentage(12.345, 2)).toBe('12.35%');
    expect(formatPercentage(0, 0)).toBe('0%');
  });

  it('truncates with an ellipsis inside the limit', () => {
    expect(truncate('short', 10)).toBe('short');
    expect(truncate('exactly10!', 10)).toBe('exactly10!');
    expect(truncate('synthetic path', 10)).toBe('synthet...');
  });

  it('puts a status code in its class', () => {
    expect(getStatusCategory(204)).toBe('2xx');
    expect(getStatusCategory(301)).toBe('3xx');
    expect(getStatusCategory(404)).toBe('4xx');
    expect(getStatusCategory(503)).toBe('5xx');
    expect(getStatusCategory(101)).toBe('Unknown');
    expect(getStatusCategory(600)).toBe('Unknown');
  });

  it('says how long ago a time was', () => {
    vi.useFakeTimers();
    vi.setSystemTime(new Date('2026-12-23T12:00:00Z'));
    expect(timeAgo(new Date('2026-12-23T11:59:30Z'))).toBe('30 seconds ago');
    expect(timeAgo(new Date('2026-12-23T11:50:00Z'))).toBe('10 minutes ago');
    expect(timeAgo(new Date('2026-12-23T09:00:00Z'))).toBe('3 hours ago');
    expect(timeAgo(new Date('2026-12-20T12:00:00Z'))).toBe('3 days ago');
    expect(timeAgo(new Date('2026-09-01T12:00:00Z'))).toBe('3 months ago');
    expect(timeAgo(new Date('2023-12-01T12:00:00Z'))).toBe('3 years ago');
  });
});

describe('statistics', () => {
  it('computes percent change and treats a zero base as no change', () => {
    expect(calculateChange(150, 100)).toBe(50);
    expect(calculateChange(50, 100)).toBe(-50);
    expect(calculateChange(10, 0)).toBe(0);
  });

  it('takes the nearest-rank percentile without changing its input', () => {
    const values = [5, 1, 4, 2, 3];
    expect(calculatePercentile(values, 50)).toBe(3);
    expect(calculatePercentile(values, 100)).toBe(5);
    expect(calculatePercentile(values, 0)).toBe(1);
    expect(calculatePercentile([], 95)).toBe(0);
    expect(values).toEqual([5, 1, 4, 2, 3]);
  });

  it('averages and returns 0 for no values', () => {
    expect(calculateAverage([1, 2, 3, 4])).toBe(2.5);
    expect(calculateAverage([])).toBe(0);
  });

  it('groups by a key as text', () => {
    const rows = [
      { status: 200, path: '/a' },
      { status: 404, path: '/b' },
      { status: 200, path: '/c' },
    ];
    expect(groupBy(rows, 'status')).toEqual({
      '200': [rows[0], rows[2]],
      '404': [rows[1]],
    });
  });
});

describe('user agents', () => {
  it.each([
    ['osquery/5.19.0', 'osquery'],
    ['MinIO (linux; amd64) minio-go/v7.0.70', 'MinIO'],
    ['curl/7.81.0', 'curl'],
    ['Go-http-client/1.1', 'Go-http-client'],
    ['  Prometheus/2.45.0 ', 'Prometheus'],
    ['', 'Unknown'],
    ['/leading-slash', '/leading-slash'],
  ])('takes the identifier of %j', (agent, id) => {
    expect(extractUserAgentIdentifier(agent)).toBe(id);
  });

  it('caps an identifier with no separator at 50 characters', () => {
    expect(extractUserAgentIdentifier('x'.repeat(80))).toHaveLength(50);
  });

  it('recognises common browsers and systems', () => {
    expect(parseUserAgent('Mozilla/5.0 (Windows NT 10.0) Chrome/120.0 Safari/537.36')).toEqual({ browser: 'Chrome', os: 'Windows' });
    expect(parseUserAgent('Mozilla/5.0 (Macintosh; Mac OS X 14) Version/17 Safari/605')).toEqual({ browser: 'Safari', os: 'macOS' });
    expect(parseUserAgent('Mozilla/5.0 (X11; Linux x86_64) Firefox/121.0')).toEqual({ browser: 'Firefox', os: 'Linux' });
    expect(parseUserAgent('Mozilla/5.0 (Windows NT 10.0) Chrome/120 Edg/120')).toEqual({ browser: 'Edge', os: 'Windows' });
    expect(parseUserAgent('')).toEqual({ browser: 'Unknown', os: 'Unknown' });
  });
});

describe('timing helpers', () => {
  it('debounce runs once with the last arguments after the wait', () => {
    vi.useFakeTimers();
    const fn = vi.fn();
    const debounced = debounce(fn as (...args: unknown[]) => unknown, 100);
    debounced('a');
    debounced('b');
    vi.advanceTimersByTime(99);
    expect(fn).not.toHaveBeenCalled();
    vi.advanceTimersByTime(1);
    expect(fn).toHaveBeenCalledTimes(1);
    expect(fn).toHaveBeenCalledWith('b');
  });

  it('sleep resolves after the delay', async () => {
    vi.useFakeTimers();
    let done = false;
    const pending = sleep(50).then(() => {
      done = true;
    });
    await vi.advanceTimersByTimeAsync(49);
    expect(done).toBe(false);
    await vi.advanceTimersByTimeAsync(1);
    await pending;
    expect(done).toBe(true);
  });

  it('safeJSONParse returns the fallback on bad input', () => {
    expect(safeJSONParse('{"a":1}', {})).toEqual({ a: 1 });
    expect(safeJSONParse('{bad', { ok: false })).toEqual({ ok: false });
  });
});
