// Time series for the charts: a fixed bucket grid for the selected range, so
// the time axis never moves with the data, and one rule for every value:
//   - a bucket the server has no summary for, or did not send, is a gap
//     (null), never zero;
//   - a real zero stays 0;
//   - a bucket that is not fully summarized, or has not ended yet, is marked
//     incomplete, so a chart can show that its value may still grow.
// Every chart, its table view and its text summary read the rows built here,
// so the three always agree. Nothing here draws or formats for display.

export type BucketState = 'complete' | 'incomplete' | 'missing';

/** What every bucket row carries besides its values. */
export interface SeriesRowBase {
  /** Bucket start, UTC ms. */
  t: number;
  /** Bucket end (exclusive), UTC ms. */
  end: number;
  state: BucketState;
}

/** One row per bucket: its start and end in ms, its state, and one value per series key. */
export type SeriesRow<K extends string> = SeriesRowBase & Record<K, number | null>;

/** A row's value for a key: a number, or null for a gap (or a key it doesn't have). */
export function rowValue(row: SeriesRowBase, key: string): number | null {
  const v = (row as unknown as Record<string, unknown>)[key];
  return typeof v === 'number' && Number.isFinite(v) ? v : null;
}

/** A bucket as the API sends it: start time, completeness and values by key. */
export interface SourceBucket {
  start: string | number;
  complete?: boolean;
  [key: string]: unknown;
}

export interface GridOptions {
  /** Range start, inclusive (ISO time or ms). */
  from: string | number;
  /** Range end, exclusive (ISO time or ms). */
  to: string | number;
  /** Bucket width in ms. */
  stepMs: number;
  /** The clock, in ms; a bucket that ends after it is incomplete. */
  now?: number;
}

/** No chart has a use for more points than this; a wider grid is refused. */
export const MAX_BUCKETS = 10_000;

function ms(value: string | number): number {
  return typeof value === 'number' ? value : Date.parse(value);
}

/**
 * Bucket starts from `from` (inclusive) to `to` (exclusive), every `stepMs`.
 * Times are UTC milliseconds, so a daylight-saving change only changes how a
 * start reads, never how many buckets there are per hour.
 */
export function bucketStarts({ from, to, stepMs }: GridOptions): number[] {
  const start = ms(from);
  const end = ms(to);
  if (!Number.isFinite(start) || !Number.isFinite(end) || !(stepMs > 0) || end <= start) return [];
  const count = Math.ceil((end - start) / stepMs);
  if (count > MAX_BUCKETS) throw new RangeError(`series: ${count} buckets is more than ${MAX_BUCKETS}`);
  return Array.from({ length: count }, (_, i) => start + i * stepMs);
}

function value(raw: unknown): number | null {
  return typeof raw === 'number' && Number.isFinite(raw) ? raw : null;
}

/**
 * Places the API's buckets on the range's grid. A bucket whose start is not
 * on the grid goes to the bucket it falls in; one outside the range is
 * dropped. If two land on the same bucket the later one wins: the server
 * sends one bucket per start, and a repeat is a newer answer.
 */
export function alignSeries<K extends string>(buckets: readonly SourceBucket[], keys: readonly K[], options: GridOptions): SeriesRow<K>[] {
  const starts = bucketStarts(options);
  const from = ms(options.from);
  const to = ms(options.to);
  const byIndex = new Map<number, SourceBucket>();
  for (const bucket of buckets) {
    const t = ms(bucket.start);
    if (!Number.isFinite(t) || t < from || t >= to) continue;
    byIndex.set(Math.floor((t - from) / options.stepMs), bucket);
  }
  return starts.map((t, i) => {
    const end = Math.min(t + options.stepMs, to);
    const bucket = byIndex.get(i);
    const row = { t, end } as SeriesRow<K>;
    for (const key of keys) (row as Record<string, number | null>)[key] = bucket ? value(bucket[key]) : null;
    const open = options.now !== undefined && end > options.now;
    row.state = !bucket ? 'missing' : bucket.complete === false || open ? 'incomplete' : 'complete';
    return row;
  });
}

export interface BucketizeOptions extends GridOptions {
  /**
   * When counting started, in ms (for example when the live stream
   * connected). Buckets that end before it are gaps: nothing was watching
   * them, so no event is not the same as zero events.
   */
  coveredFrom?: number;
}

export interface BucketizeResult {
  rows: SeriesRow<'count'>[];
  /** Events outside the range, which no bucket counts. */
  dropped: number;
}

/**
 * Counts events per bucket, for live data that has no summary yet. An event
 * that arrives late counts in the bucket of its own time, not the newest
 * one; the window never shifts to make room for it.
 */
export function bucketize(times: readonly number[], options: BucketizeOptions): BucketizeResult {
  const starts = bucketStarts(options);
  const from = ms(options.from);
  const to = ms(options.to);
  const counts = new Array<number>(starts.length).fill(0);
  let dropped = 0;
  for (const time of times) {
    if (!Number.isFinite(time) || time < from || time >= to) {
      dropped += 1;
      continue;
    }
    counts[Math.floor((time - from) / options.stepMs)] += 1;
  }
  const covered = options.coveredFrom ?? from;
  const rows = starts.map((t, i) => {
    const end = Math.min(t + options.stepMs, to);
    if (end <= covered) return { t, end, state: 'missing', count: null } as SeriesRow<'count'>;
    const partial = t < covered || (options.now !== undefined && end > options.now);
    return { t, end, state: partial ? 'incomplete' : 'complete', count: counts[i] } as SeriesRow<'count'>;
  });
  return { rows, dropped };
}

const MINUTE = 60_000;
const HOUR = 60 * MINUTE;
const DAY = 24 * HOUR;
/** The widths a merged interval may have: ones a reader can say. */
const ROUND_STEPS = [
  ...[1, 2, 5, 10, 15, 30].map((n) => n * 1000),
  ...[1, 2, 3, 5, 10, 15, 20, 30].map((n) => n * MINUTE),
  ...[1, 2, 3, 4, 6, 8, 12].map((n) => n * HOUR),
  ...[1, 2, 7, 14, 28].map((n) => n * DAY),
];

/**
 * Merges neighbouring buckets until about `maxPoints` are left, for a line
 * that reads as a shape rather than as noise. Values are added up, so the
 * drawn rows hold exactly the requests of the rows they came from. A merged
 * bucket is a gap only if all of it is; one that is partly unknown, or cut
 * off by the edge of the range, is incomplete. Merged buckets start at round
 * times, so they stay put while the range moves on.
 */
export function coarsen(rows: readonly SeriesRowBase[], keys: readonly string[], maxPoints: number): readonly SeriesRowBase[] {
  if (rows.length <= maxPoints) return rows;
  const width = rows[0].end - rows[0].t;
  const span = rows[rows.length - 1].end - rows[0].t;
  const step = ROUND_STEPS.find((s) => s % width === 0 && span / s <= maxPoints) ?? width * Math.ceil(rows.length / maxPoints);
  const merged: SeriesRowBase[] = [];
  let group: SeriesRowBase[] = [];
  const flush = () => {
    if (group.length === 0) return;
    const row: SeriesRowBase & Record<string, unknown> = { t: group[0].t, end: group[group.length - 1].end, state: 'complete' };
    for (const key of keys) {
      const known = group.map((r) => rowValue(r, key)).filter((v) => v !== null);
      row[key] = known.length > 0 ? known.reduce((sum, v) => sum + v, 0) : null;
    }
    if (group.every((r) => r.state === 'missing')) row.state = 'missing';
    else if (row.end - row.t < step || group.some((r) => r.state !== 'complete')) row.state = 'incomplete';
    merged.push(row);
    group = [];
  };
  let current = Number.NaN;
  for (const row of rows) {
    const slot = Math.floor(row.t / step);
    if (slot !== current) flush();
    current = slot;
    group.push(row);
  }
  flush();
  return merged;
}

export interface SeriesFacts {
  /** Buckets in the range. */
  buckets: number;
  /** Buckets with no value (gaps). */
  gaps: number;
  /** Buckets marked incomplete. */
  incomplete: number;
  /** Largest value and the start of its bucket; null when every bucket is a gap. */
  peak: { t: number; value: number } | null;
  /** Smallest value present; null when every bucket is a gap. */
  low: number | null;
}

/**
 * The figures a chart's text summary states, from the same rows it plots.
 * No sum: a range total comes from the server, never from adding buckets.
 */
export function seriesFacts(rows: readonly SeriesRowBase[], key: string): SeriesFacts {
  let gaps = 0;
  let incomplete = 0;
  let peak: SeriesFacts['peak'] = null;
  let low: number | null = null;
  for (const row of rows) {
    if (row.state === 'incomplete') incomplete += 1;
    const v = rowValue(row, key);
    if (v === null) {
      gaps += 1;
      continue;
    }
    if (peak === null || v > peak.value) peak = { t: row.t, value: v };
    if (low === null || v < low) low = v;
  }
  return { buckets: rows.length, gaps, incomplete, peak, low };
}

/** Highest value across the keys, ignoring gaps; 0 when there is none. */
export function seriesMax(rows: readonly SeriesRowBase[], keys: readonly string[]): number {
  let max = 0;
  for (const row of rows) for (const key of keys) {
    const v = rowValue(row, key);
    if (v !== null && v > max) max = v;
  }
  return max;
}
