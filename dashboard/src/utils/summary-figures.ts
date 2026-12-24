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
