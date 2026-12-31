// Figures the overview and traffic sections show, worked out from the
// server's summaries only. A figure the server doesn't know stays null and
// is shown as missing, never as zero.
import type { SummaryData } from '@/hooks/useSummaries';

export interface StatusGroups {
  status2xx: number;
  status3xx: number;
  status4xx: number;
  status5xx: number;
  /** True when the status list was cut, so 2xx and 3xx may be short. */
  estimate: boolean;
}

/**
 * Status classes for the range. 4xx and 5xx come from the exact totals;
 * 2xx and 3xx from the status code list. Null when nothing covers the range.
 */
export function statusGroups({ traffic }: SummaryData): StatusGroups | null {
  const { totals, top } = traffic;
  if (totals.requests === null) return null;
  let status2xx = 0;
  let status3xx = 0;
  for (const item of top.statuses.items) {
    const code = Number(item.key);
    if (code >= 200 && code < 300) status2xx += item.requests;
    else if (code >= 300 && code < 400) status3xx += item.requests;
  }
  return {
    status2xx,
    status3xx,
    status4xx: totals.errors4xx ?? 0,
    status5xx: totals.errors5xx ?? 0,
    estimate: top.statuses.otherRequests !== 0,
  };
}

/** Share of requests answered 4xx or 5xx, as a percentage; null when unknown or empty. */
export function errorRate({ overview }: SummaryData): number | null {
  const { total, errors4xx, errors5xx } = overview.requests;
  if (total === null || errors4xx === null || errors5xx === null || total === 0) return null;
  return ((errors4xx + errors5xx) / total) * 100;
}

/** Requests per second over the interval the server answered for. */
export function requestRate({ overview }: SummaryData): number | null {
  const total = overview.requests.total;
  if (total === null) return null;
  const seconds = (Date.parse(overview.interval.to) - Date.parse(overview.interval.from)) / 1000;
  return seconds > 0 ? total / seconds : null;
}

export type StatusClass = '1xx' | '2xx' | '3xx' | '4xx' | '5xx' | 'unknown' | 'unitemized';

export interface StatusBreakdownRow {
  cls: StatusClass;
  count: number;
}

export interface StatusBreakdown {
  /** 1xx to 5xx always, then unknown and unitemized when above zero. */
  rows: StatusBreakdownRow[];
  /** Every request in the range, from the server's totals: the rows add up to it. */
  total: number;
  /** True when the rows can't be split exactly (the status list was cut). */
  estimate: boolean;
}

function statusClass(key: string): StatusClass {
  const code = /^\d{3}$/.test(key) ? Number(key) : NaN;
  if (code >= 100 && code < 200) return '1xx';
  if (code >= 200 && code < 300) return '2xx';
  if (code >= 300 && code < 400) return '3xx';
  if (code >= 400 && code < 500) return '4xx';
  if (code >= 500 && code < 600) return '5xx';
  return 'unknown';
}

/**
 * Requests by status class, adding up to the range's total (#188). 4xx and
 * 5xx come from the exact totals; 1xx, 2xx, 3xx and unknown statuses (no
 * code, or outside 100-599) from the status list. When the server cut the
 * list, the requests it didn't itemize get their own row, so nothing is
 * dropped and nothing is guessed. Null when nothing covers the range.
 */
export function statusBreakdown({ traffic }: SummaryData): StatusBreakdown | null {
  const { totals, top } = traffic;
  if (totals.requests === null) return null;
  const counts: Record<StatusClass, number> = { '1xx': 0, '2xx': 0, '3xx': 0, '4xx': 0, '5xx': 0, unknown: 0, unitemized: 0 };
  for (const item of top.statuses.items) counts[statusClass(item.key)] += item.requests;
  let estimate = top.statuses.otherRequests !== 0;
  // Exact class totals win over the list, which may be cut.
  if (totals.errors4xx !== null) counts['4xx'] = totals.errors4xx;
  else estimate = true;
  if (totals.errors5xx !== null) counts['5xx'] = totals.errors5xx;
  else estimate = true;

  const listed = Object.values(counts).reduce((sum, n) => sum + n, 0);
  const rest = totals.requests - listed;
  if (rest > 0) counts.unitemized = rest;
  else if (rest < 0) estimate = true;

  const rows: StatusBreakdownRow[] = (['1xx', '2xx', '3xx', '4xx', '5xx'] as const).map((cls) => ({ cls, count: counts[cls] }));
  if (counts.unknown > 0) rows.push({ cls: 'unknown', count: counts.unknown });
  if (counts.unitemized > 0) rows.push({ cls: 'unitemized', count: counts.unitemized });
  return { rows, total: totals.requests, estimate };
}
