// The one-paragraph text summary every time-series chart carries (linked to
// the chart by aria-describedby). Built from the same rows the chart and its
// table show: the peak of each series, and how many intervals have no data
// or are still being summarized. No totals: a total comes from the server.
import { formatFullNumber, type ChartSeries } from '@/yads/components/Chart';
import { seriesFacts, type BucketState, type SeriesRowBase } from '@/utils/series';

/** A bucket's state in words, for the table view. */
export const STATE_TEXT: Record<BucketState, string> = {
  complete: 'Complete',
  incomplete: 'Not fully summarized',
  missing: 'No data',
};

/** A bucket width in words, such as "5-minute" or "1-hour". */
export function intervalName(stepMs: number): string {
  const units: [number, string][] = [
    [86_400_000, 'day'],
    [3_600_000, 'hour'],
    [60_000, 'minute'],
    [1000, 'second'],
  ];
  for (const [size, name] of units) {
    if (stepMs >= size && stepMs % size === 0) return `${stepMs / size}-${name}`;
  }
  return `${stepMs}-millisecond`;
}

/** A length of time in words, such as "5 minutes" or "1 hour". */
export function durationName(ms: number): string {
  const [count, unit] = intervalName(ms).split('-');
  return `${count} ${unit}${count === '1' ? '' : 's'}`;
}

function list(items: string[]): string {
  return items.length <= 1 ? items.join('') : `${items.slice(0, -1).join(', ')} and ${items.at(-1)}`;
}

export function describeSeries(
  rows: readonly SeriesRowBase[],
  series: readonly ChartSeries[],
  formatTime: (start: number) => string,
): string {
  if (rows.length === 0) return 'No intervals in this range.';
  const first = rows[0];
  const last = rows[rows.length - 1];
  // The first row may be cut off by the edge of the range, so the widest counts.
  const step = Math.max(...rows.map((row) => row.end - row.t));
  const names = list(series.map((s) => s.label));
  const parts = [`${names} per ${intervalName(step)} interval, ${formatTime(first.t)} to ${formatTime(last.end)}.`];

  const facts = series.map((s) => ({ s, f: seriesFacts(rows, s.key) }));
  if (facts.every(({ f }) => f.peak === null)) {
    parts.push('No interval in this range has data yet.');
    return parts.join(' ');
  }
  for (const { s, f } of facts) {
    if (f.peak) parts.push(`${s.label} peak at ${formatFullNumber(f.peak.value)} at ${formatTime(f.peak.t)}.`);
  }
  const lead = facts[0].f;
  const gaps = lead.gaps;
  const incomplete = lead.incomplete;
  if (gaps === 0 && incomplete === 0) {
    parts.push(`All ${rows.length} intervals are summarized.`);
  } else {
    const bits: string[] = [];
    if (gaps > 0) bits.push(`${gaps} of ${rows.length} intervals have no data and show as gaps`);
    if (incomplete > 0) bits.push(`${incomplete} ${incomplete === 1 ? 'is' : 'are'} not fully summarized yet`);
    parts.push(`${bits.join('; ')}.`);
  }
  return parts.join(' ');
}
