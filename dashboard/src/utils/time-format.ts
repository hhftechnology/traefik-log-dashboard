// One place that turns times into text, so the 12- or 24-hour choice and the
// time zone apply the same way in logs, charts, alerts and section headers.
// Built on Intl.DateTimeFormat: midnight, noon and daylight-saving changes
// come from the browser's time zone data, never from arithmetic here.
export type HourCycle = 'h12' | 'h23';

export interface TimeFormatOptions {
  /** 'h23' for 00:00–23:59, 'h12' for 12:00 AM–11:59 PM; omitted: the locale's habit. */
  hourCycle?: HourCycle;
  /** IANA time zone; omitted: the browser's own. */
  timeZone?: string;
  /** BCP 47 locale; omitted: the browser's language. */
  locale?: string;
  /** Leave the seconds out. */
  noSeconds?: boolean;
}

export type TimeInput = Date | string | number | null | undefined;

/** What a missing or unreadable time shows as. */
export const NO_TIME = '—';

const formatters = new Map<string, Intl.DateTimeFormat>();

function formatter(kind: 'time' | 'date' | 'datetime', o: TimeFormatOptions): Intl.DateTimeFormat {
  const key = [kind, o.hourCycle ?? '', o.timeZone ?? '', o.locale ?? '', o.noSeconds ? 1 : 0].join('|');
  let f = formatters.get(key);
  if (!f) {
    const time: Intl.DateTimeFormatOptions = {
      hour: '2-digit',
      minute: '2-digit',
      ...(o.noSeconds ? {} : { second: '2-digit' }),
      ...(o.hourCycle ? { hourCycle: o.hourCycle } : {}),
    };
    const date: Intl.DateTimeFormatOptions = { year: 'numeric', month: 'short', day: 'numeric' };
    const parts = kind === 'time' ? time : kind === 'date' ? date : { ...date, ...time };
    f = new Intl.DateTimeFormat(o.locale, { ...parts, timeZone: o.timeZone });
    formatters.set(key, f);
  }
  return f;
}

// Some ICU versions put a narrow no-break space before AM/PM; one plain
// space keeps text, copies and tests the same everywhere.
const clean = (text: string) => text.replace(/\u202f/g, ' ');

function toDate(value: TimeInput): Date | null {
  if (value === null || value === undefined || value === '') return null;
  const date = value instanceof Date ? value : new Date(value);
  return Number.isNaN(date.getTime()) ? null : date;
}

/** The time of day, such as 23:59:00 or 11:59:00 PM. */
export function formatTime(value: TimeInput, options: TimeFormatOptions = {}): string {
  const date = toDate(value);
  return date ? clean(formatter('time', options).format(date)) : NO_TIME;
}

/** The date and the time, such as Mar 29, 2026, 03:00:00. */
export function formatDateTime(value: TimeInput, options: TimeFormatOptions = {}): string {
  const date = toDate(value);
  return date ? clean(formatter('datetime', options).format(date)) : NO_TIME;
}

/**
 * A span of time. The end shows only its time when it falls on the same day
 * as the start in the chosen time zone.
 */
export function formatRange(start: TimeInput, end: TimeInput, options: TimeFormatOptions = {}): string {
  const from = toDate(start);
  const to = toDate(end);
  if (!from || !to) return NO_TIME;
  const day = formatter('date', options);
  const sameDay = day.format(from) === day.format(to);
  return `${formatDateTime(from, options)} – ${sameDay ? formatTime(to, options) : formatDateTime(to, options)}`;
}
