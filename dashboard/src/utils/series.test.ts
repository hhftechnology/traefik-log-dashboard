// The bucketing rules every chart, table view and text summary share:
// missing intervals are gaps (null), real zeros stay 0, incomplete buckets
// are flagged, late events count in their own bucket and daylight-saving
// days keep one bucket per real hour. Expected tables are written by hand in
// the fixtures.
import { describe, expect, it } from 'vitest';
import { dstBuckets, dstDays, hourWithGap, lateEvent } from '@/test/fixtures/series';
import { alignSeries, bucketize, bucketStarts, MAX_BUCKETS, seriesFacts, seriesMax } from './series';
import { formatTick } from './time-format';

const t = (iso: string) => Date.parse(iso);

describe('alignSeries', () => {
  const rows = alignSeries(hourWithGap.series, ['requests', 'errors'], {
    from: hourWithGap.from,
    to: hourWithGap.to,
    stepMs: hourWithGap.bucketMs,
    now: t(hourWithGap.to),
  });

  it('puts every bucket of the range on the grid, gaps as null and zeros as 0', () => {
    expect(rows.map((r) => [new Date(r.t).toISOString(), r.requests, r.errors, r.state])).toEqual(hourWithGap.expected);
  });

  it('gives each bucket its end', () => {
    expect(rows[0].end - rows[0].t).toBe(hourWithGap.bucketMs);
    expect(rows.at(-1)?.end).toBe(t(hourWithGap.to));
  });

  it('marks a bucket that has not ended yet as incomplete, whatever the server says', () => {
    const open = alignSeries([{ start: '2026-01-02T00:55:00.000Z', requests: 5, complete: true }], ['requests'], {
      from: hourWithGap.from,
      to: hourWithGap.to,
      stepMs: hourWithGap.bucketMs,
      now: t('2026-01-02T00:57:00.000Z'),
    });
    expect(open.at(-1)).toMatchObject({ requests: 5, state: 'incomplete' });
  });

  it('drops buckets outside the range and lets a repeated start replace the earlier one', () => {
    const out = alignSeries(
      [
        { start: '2026-01-01T23:55:00.000Z', requests: 9, complete: true },
        { start: '2026-01-02T00:00:00.000Z', requests: 1, complete: true },
        { start: '2026-01-02T00:00:00.000Z', requests: 2, complete: true },
        { start: '2026-01-02T01:00:00.000Z', requests: 9, complete: true },
      ],
      ['requests'],
      { from: hourWithGap.from, to: hourWithGap.to, stepMs: hourWithGap.bucketMs },
    );
    expect(out).toHaveLength(12);
    expect(out[0].requests).toBe(2);
    expect(out.filter((r) => r.requests !== null)).toHaveLength(1);
  });

  it('reads a value that is not a number as a gap', () => {
    const out = alignSeries([{ start: hourWithGap.from, requests: 'many', complete: true }], ['requests'], {
      from: hourWithGap.from,
      to: '2026-01-02T00:05:00.000Z',
      stepMs: hourWithGap.bucketMs,
    });
    expect(out).toEqual([{ t: t(hourWithGap.from), end: t('2026-01-02T00:05:00.000Z'), state: 'complete', requests: null }]);
  });
});

describe('seriesFacts and seriesMax', () => {
  const rows = alignSeries(hourWithGap.series, ['requests', 'errors'], {
    from: hourWithGap.from,
    to: hourWithGap.to,
    stepMs: hourWithGap.bucketMs,
  });

  it('counts gaps, incomplete buckets and the peak from the plotted rows', () => {
    expect(seriesFacts(rows, 'requests')).toEqual({
      buckets: 12,
      gaps: hourWithGap.gaps,
      incomplete: hourWithGap.incomplete,
      peak: { t: t(hourWithGap.peak.start), value: hourWithGap.peak.requests },
      low: 0,
    });
  });

  it('has no peak when every bucket is a gap', () => {
    const empty = alignSeries([], ['requests'], { from: hourWithGap.from, to: hourWithGap.to, stepMs: hourWithGap.bucketMs });
    expect(seriesFacts(empty, 'requests')).toMatchObject({ gaps: 12, peak: null, low: null });
    expect(seriesMax(empty, ['requests'])).toBe(0);
  });

  it('takes the highest value across series, ignoring gaps', () => {
    expect(seriesMax(rows, ['requests', 'errors'])).toBe(1900);
  });
});

describe('bucketize', () => {
  const base = { from: lateEvent.from, to: lateEvent.to, stepMs: lateEvent.stepMs, now: t(lateEvent.now) };
  const times = lateEvent.events.map(t);

  it('counts a late event in its own bucket and drops events outside the range', () => {
    const { rows, dropped } = bucketize(times, base);
    expect(rows.map((r) => r.count)).toEqual(lateEvent.expectedCounts);
    expect(rows.map((r) => r.state)).toEqual(lateEvent.expectedStates);
    expect(dropped).toBe(lateEvent.dropped);
  });

  it('leaves buckets before counting started as gaps, not zeros', () => {
    const { rows } = bucketize(times, { ...base, coveredFrom: t(lateEvent.coveredFrom) });
    expect(rows.map((r) => r.count)).toEqual(lateEvent.expectedCoveredCounts);
    expect(rows.map((r) => r.state)).toEqual(lateEvent.expectedCoveredStates);
  });
});

describe('bucketStarts', () => {
  it.each(['spring', 'fall'] as const)('keeps one bucket per real hour on the %s daylight-saving day', (which) => {
    const day = dstDays[which];
    const starts = bucketStarts({ from: day.from, to: day.to, stepMs: dstDays.bucketMs });
    expect(starts).toHaveLength(day.labels.length);
    expect(new Date(starts.at(-1)!).toISOString()).toBe(day.lastStart);
    const labels = starts.map((s) => formatTick(s, t(day.to) - t(day.from), { timeZone: dstDays.timeZone, hourCycle: 'h23', locale: 'en-US' }));
    expect(labels).toEqual(day.labels);
    const rows = alignSeries(dstBuckets(day.from, day.labels.length), ['requests'], { from: day.from, to: day.to, stepMs: dstDays.bucketMs });
    expect(rows.map((r) => r.requests)).toEqual(day.labels.map((_, i) => i));
  });

  it('returns nothing for an empty or reversed range', () => {
    expect(bucketStarts({ from: lateEvent.to, to: lateEvent.from, stepMs: 60_000 })).toEqual([]);
    expect(bucketStarts({ from: lateEvent.from, to: lateEvent.to, stepMs: 0 })).toEqual([]);
  });

  it('ends the last bucket at the range end when the range is not a whole number of buckets', () => {
    const rows = alignSeries([], ['requests'], { from: lateEvent.from, to: '2026-01-02T00:02:30.000Z', stepMs: 60_000 });
    expect(rows).toHaveLength(3);
    expect(rows[2].end).toBe(t('2026-01-02T00:02:30.000Z'));
  });

  it('refuses a grid wider than the chart limit', () => {
    expect(() => bucketStarts({ from: 0, to: (MAX_BUCKETS + 1) * 1000, stepMs: 1000 })).toThrow(RangeError);
  });
});
