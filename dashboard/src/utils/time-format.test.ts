import { describe, expect, it } from 'vitest';
import { formatDateTime, formatRange, formatTick, formatTime, NO_TIME, type TimeFormatOptions } from './time-format';

const utc = (iso: string) => new Date(iso);
const h23 = (timeZone: string): TimeFormatOptions => ({ hourCycle: 'h23', timeZone, locale: 'en-US' });
const h12 = (timeZone: string): TimeFormatOptions => ({ hourCycle: 'h12', timeZone, locale: 'en-US' });

describe('formatTime', () => {
  it.each([
    ['2026-06-01T00:00:00Z', '00:00:00', '12:00:00 AM'],
    ['2026-06-01T12:00:00Z', '12:00:00', '12:00:00 PM'],
    ['2026-06-01T23:59:00Z', '23:59:00', '11:59:00 PM'],
  ])('%s in UTC: 24-hour %s, 12-hour %s', (iso, want24, want12) => {
    expect(formatTime(utc(iso), h23('UTC'))).toBe(want24);
    expect(formatTime(utc(iso), h12('UTC'))).toBe(want12);
  });

  it('follows the clock change in Europe/Berlin (spring forward and fall back)', () => {
    // 2026-03-29: 02:00 CET jumps to 03:00 CEST.
    expect(formatTime(utc('2026-03-29T00:59:59Z'), h23('Europe/Berlin'))).toBe('01:59:59');
    expect(formatTime(utc('2026-03-29T01:00:00Z'), h23('Europe/Berlin'))).toBe('03:00:00');
    // 2026-10-25: 03:00 CEST falls back to 02:00 CET, so 02:30 happens twice.
    expect(formatTime(utc('2026-10-25T00:30:00Z'), h23('Europe/Berlin'))).toBe('02:30:00');
    expect(formatTime(utc('2026-10-25T01:30:00Z'), h23('Europe/Berlin'))).toBe('02:30:00');
    expect(formatTime(utc('2026-03-29T01:00:00Z'), h12('Europe/Berlin'))).toBe('03:00:00 AM');
  });

  it('follows the clock change in America/New_York (spring forward and fall back)', () => {
    // 2026-03-08: 02:00 EST jumps to 03:00 EDT.
    expect(formatTime(utc('2026-03-08T06:59:00Z'), h12('America/New_York'))).toBe('01:59:00 AM');
    expect(formatTime(utc('2026-03-08T07:00:00Z'), h12('America/New_York'))).toBe('03:00:00 AM');
    // 2026-11-01: 02:00 EDT falls back to 01:00 EST.
    expect(formatTime(utc('2026-11-01T05:30:00Z'), h23('America/New_York'))).toBe('01:30:00');
    expect(formatTime(utc('2026-11-01T06:30:00Z'), h23('America/New_York'))).toBe('01:30:00');
    expect(formatTime(utc('2026-11-01T04:00:00Z'), h23('America/New_York'))).toBe('00:00:00');
  });

  it('can leave the seconds out', () => {
    expect(formatTime(utc('2026-06-01T23:59:30Z'), { ...h23('UTC'), noSeconds: true })).toBe('23:59');
  });

  it.each([null, undefined, '', 'not a time', Number.NaN])('shows %j as a dash', (value) => {
    expect(formatTime(value)).toBe(NO_TIME);
  });
});

describe('formatDateTime', () => {
  it('puts midnight on the right day in both cycles', () => {
    expect(formatDateTime(utc('2026-06-01T22:00:00Z'), h23('Europe/Berlin'))).toBe('Jun 2, 2026, 00:00:00');
    expect(formatDateTime(utc('2026-06-01T22:00:00Z'), h12('Europe/Berlin'))).toBe('Jun 2, 2026, 12:00:00 AM');
  });

  it('accepts ISO strings and epoch milliseconds', () => {
    const iso = '2026-06-01T12:00:00Z';
    expect(formatDateTime(iso, h23('UTC'))).toBe(formatDateTime(Date.parse(iso), h23('UTC')));
  });
});

describe('formatRange', () => {
  it('shows only the end time on the same day', () => {
    expect(formatRange('2026-06-01T10:00:00Z', '2026-06-01T23:59:00Z', h23('UTC'))).toBe(
      'Jun 1, 2026, 10:00:00 – 23:59:00',
    );
  });

  it('shows both dates across midnight in the chosen time zone', () => {
    expect(formatRange('2026-06-01T21:00:00Z', '2026-06-01T22:30:00Z', h23('Europe/Berlin'))).toBe(
      'Jun 1, 2026, 23:00:00 – Jun 2, 2026, 00:30:00',
    );
  });

  it('shows a dash when either end is missing', () => {
    expect(formatRange(null, '2026-06-01T22:30:00Z')).toBe(NO_TIME);
  });
});

describe('formatTick', () => {
  const at = '2026-01-02T13:05:30.000Z';
  const utc = { locale: 'en-US', timeZone: 'UTC' } as const;

  it('shows the time of day, without seconds, for a range up to a day', () => {
    expect(formatTick(at, 3_600_000, { ...utc, hourCycle: 'h23' })).toBe('13:05');
    expect(formatTick(at, 86_400_000, { ...utc, hourCycle: 'h12' })).toBe('01:05 PM');
  });

  it('adds the day for a range up to a week', () => {
    expect(formatTick(at, 7 * 86_400_000, { ...utc, hourCycle: 'h23' })).toBe('Jan 2, 13:05');
  });

  it('shows the day alone beyond a week', () => {
    expect(formatTick(at, 30 * 86_400_000, { ...utc, hourCycle: 'h23' })).toBe('Jan 2');
  });

  it('shows a missing time as missing', () => {
    expect(formatTick(null, 3_600_000)).toBe(NO_TIME);
  });
});
