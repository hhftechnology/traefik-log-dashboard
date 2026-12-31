// Series fixtures for the chart tests (unit, component and end-to-end). The
// inputs are made up in the API's shape; every expected table below is
// written out by hand, not computed, so a change in the bucketing rules shows
// up as a failing test. No imports with the @ alias: the end-to-end tests
// read this file too.

export type ExpectedRow = [startIso: string, requests: number | null, errors: number | null, state: 'complete' | 'incomplete' | 'missing'];

/**
 * One hour in 5-minute buckets. 00:20 is not sent and 00:25 is sent without
 * a summary (a 10-minute gap), 00:05 and 00:45 are real zeros, 00:35 is a
 * spike, and the trailing bucket 00:55 is still being summarized.
 */
export const hourWithGap = {
  from: '2026-01-02T00:00:00.000Z',
  to: '2026-01-02T01:00:00.000Z',
  bucketMs: 300_000,
  series: [
    { start: '2026-01-02T00:00:00.000Z', requests: 120, errors: 3, p95Ms: 110, complete: true },
    { start: '2026-01-02T00:05:00.000Z', requests: 0, errors: 0, p95Ms: null, complete: true },
    { start: '2026-01-02T00:10:00.000Z', requests: 140, errors: 2, p95Ms: 120, complete: true },
    { start: '2026-01-02T00:15:00.000Z', requests: 130, errors: 1, p95Ms: 118, complete: true },
    { start: '2026-01-02T00:25:00.000Z', requests: null, errors: null, p95Ms: null, complete: false },
    { start: '2026-01-02T00:30:00.000Z', requests: 125, errors: 4, p95Ms: 115, complete: true },
    { start: '2026-01-02T00:35:00.000Z', requests: 1900, errors: 40, p95Ms: 640, complete: true },
    { start: '2026-01-02T00:40:00.000Z', requests: 135, errors: 2, p95Ms: 119, complete: true },
    { start: '2026-01-02T00:45:00.000Z', requests: 0, errors: 0, p95Ms: null, complete: true },
    { start: '2026-01-02T00:50:00.000Z', requests: 128, errors: 1, p95Ms: 117, complete: true },
    { start: '2026-01-02T00:55:00.000Z', requests: 60, errors: 0, p95Ms: 112, complete: false },
  ],
  expected: [
    ['2026-01-02T00:00:00.000Z', 120, 3, 'complete'],
    ['2026-01-02T00:05:00.000Z', 0, 0, 'complete'],
    ['2026-01-02T00:10:00.000Z', 140, 2, 'complete'],
    ['2026-01-02T00:15:00.000Z', 130, 1, 'complete'],
    ['2026-01-02T00:20:00.000Z', null, null, 'missing'],
    ['2026-01-02T00:25:00.000Z', null, null, 'incomplete'],
    ['2026-01-02T00:30:00.000Z', 125, 4, 'complete'],
    ['2026-01-02T00:35:00.000Z', 1900, 40, 'complete'],
    ['2026-01-02T00:40:00.000Z', 135, 2, 'complete'],
    ['2026-01-02T00:45:00.000Z', 0, 0, 'complete'],
    ['2026-01-02T00:50:00.000Z', 128, 1, 'complete'],
    ['2026-01-02T00:55:00.000Z', 60, 0, 'incomplete'],
  ] as ExpectedRow[],
  peak: { start: '2026-01-02T00:35:00.000Z', requests: 1900 },
  gaps: 2,
  incomplete: 2,
};

/**
 * Live events in 1-minute buckets over five minutes, in arrival order. The
 * fourth event arrives after the 00:03 one but belongs to 00:01 (a late
 * event); two fall outside the range. The clock reads 00:04:30, so the last
 * bucket is still open.
 */
export const lateEvent = {
  from: '2026-01-02T00:00:00.000Z',
  to: '2026-01-02T00:05:00.000Z',
  stepMs: 60_000,
  now: '2026-01-02T00:04:30.000Z',
  events: [
    '2026-01-02T00:00:10.000Z',
    '2026-01-02T00:01:30.000Z',
    '2026-01-02T00:03:05.000Z',
    '2026-01-02T00:01:59.000Z',
    '2026-01-02T00:04:59.999Z',
    '2026-01-02T00:05:00.000Z',
    '2026-01-01T23:59:59.000Z',
  ],
  expectedCounts: [1, 2, 0, 1, 1],
  expectedStates: ['complete', 'complete', 'complete', 'complete', 'incomplete'],
  dropped: 2,
  /** Counting starts at 00:01:30: 00:00 was not watched, 00:01 only in part. */
  coveredFrom: '2026-01-02T00:01:30.000Z',
  expectedCoveredCounts: [null, 2, 0, 1, 1],
  expectedCoveredStates: ['missing', 'incomplete', 'complete', 'complete', 'incomplete'],
};

/**
 * Local days in Berlin across the daylight-saving changes, in hourly
 * buckets. Spring forward has 23 buckets and skips 02:00; fall back has 25
 * and shows 02:00 twice. The requests in each bucket equal its position.
 */
export const dstDays = {
  timeZone: 'Europe/Berlin',
  bucketMs: 3_600_000,
  spring: {
    from: '2026-03-28T23:00:00.000Z',
    to: '2026-03-29T22:00:00.000Z',
    labels: [
      '00:00', '01:00', '03:00', '04:00', '05:00', '06:00', '07:00', '08:00', '09:00', '10:00', '11:00', '12:00',
      '13:00', '14:00', '15:00', '16:00', '17:00', '18:00', '19:00', '20:00', '21:00', '22:00', '23:00',
    ],
    lastStart: '2026-03-29T21:00:00.000Z',
  },
  fall: {
    from: '2026-10-24T22:00:00.000Z',
    to: '2026-10-25T23:00:00.000Z',
    labels: [
      '00:00', '01:00', '02:00', '02:00', '03:00', '04:00', '05:00', '06:00', '07:00', '08:00', '09:00', '10:00',
      '11:00', '12:00', '13:00', '14:00', '15:00', '16:00', '17:00', '18:00', '19:00', '20:00', '21:00', '22:00', '23:00',
    ],
    lastStart: '2026-10-25T22:00:00.000Z',
  },
};

/** Builds the API buckets for a DST day: one per hour, requests = position. */
export function dstBuckets(from: string, count: number) {
  return Array.from({ length: count }, (_, i) => ({
    start: new Date(Date.parse(from) + i * 3_600_000).toISOString(),
    requests: i,
    errors: 0,
    p95Ms: null,
    complete: true,
  }));
}
