// Cuts a server top list to the rows a card shows and adds an "Other" row,
// so the rows shown always add up to the list's total (#188, #21).
//
// The server answers each top list with its largest entries and
// otherRequests, the requests of every value not in items. A card asks for
// more entries than it shows, so it can also tell how many distinct values
// there were; past what the server sent, it can only say "at least".
import type { Schemas } from '@/api/client';

export type TopList = Schemas['TopList'];

export interface TopRow {
  key: string;
  requests: number;
}

export interface TopNResult {
  /** The first n entries, largest first, as the server sent them. */
  rows: TopRow[];
  /**
   * Requests of everything not in rows: the entries past n plus the
   * server's otherRequests. Null when the server doesn't know the rest.
   */
  other: number | null;
  /** rows plus other; null when other is unknown. */
  total: number | null;
  /** Distinct values: exact when nothing is left in otherRequests. */
  distinct: { count: number; exact: boolean };
}

export function topN(list: TopList | null | undefined, n: number): TopNResult {
  const items = (list?.items ?? []).map((item) => ({ key: item.key, requests: item.requests }));
  const limit = Math.max(0, Math.floor(n));
  const rows = items.slice(0, limit);
  const rest = items.slice(limit).reduce((sum, item) => sum + item.requests, 0);
  const serverOther = list ? (list.otherRequests ?? null) : 0;
  const other = serverOther === null ? null : rest + serverOther;
  const shown = rows.reduce((sum, row) => sum + row.requests, 0);
  return {
    rows,
    other,
    total: other === null ? null : shown + other,
    distinct: { count: items.length, exact: serverOther === 0 },
  };
}

/** "17", or "100+" when the server cut the list. */
export function distinctLabel(distinct: TopNResult['distinct']): string {
  return distinct.exact ? String(distinct.count) : `${distinct.count}+`;
}
