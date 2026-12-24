// Status classes add up to the server's total, unknown statuses included,
// and a cut status list leaves an explicit "not itemized" row rather than
// dropping requests (#188).
import { describe, expect, it } from 'vitest';
import { summaryData } from '@/test/summary-fixtures';
import statuses from '@/test/fixtures/breakdown/statuses.json';
import type { SummaryData } from '@/hooks/useSummaries';
import { statusBreakdown } from './summary-figures';

function withStatuses(over: { totals: Partial<SummaryData['traffic']['totals']>; items: { key: string; requests: number }[]; otherRequests: number | null }): SummaryData {
  const base = summaryData();
  return {
    ...base,
    traffic: {
      ...base.traffic,
      totals: { ...base.traffic.totals, ...over.totals },
      top: { ...base.traffic.top, statuses: { items: over.items, otherRequests: over.otherRequests } },
    },
  };
}

const sum = (rows: { count: number }[]) => rows.reduce((a, r) => a + r.count, 0);

describe('statusBreakdown', () => {
  it('splits every status into its class, unknown included, and adds up to the total', () => {
    const data = withStatuses({ totals: statuses.totals, items: statuses.statuses.items, otherRequests: 0 });
    const result = statusBreakdown(data)!;
    expect(result.total).toBe(9600);
    expect(result.estimate).toBe(false);
    expect(Object.fromEntries(result.rows.map((r) => [r.cls, r.count]))).toEqual(statuses.expected);
    expect(sum(result.rows)).toBe(statuses.totals.requests);
  });

  it('always lists 1xx to 5xx in class order, zeros kept', () => {
    const data = withStatuses({ totals: { requests: 10, errors4xx: 0, errors5xx: 0 }, items: [{ key: '200', requests: 10 }], otherRequests: 0 });
    expect(statusBreakdown(data)!.rows).toEqual([
      { cls: '1xx', count: 0 },
      { cls: '2xx', count: 10 },
      { cls: '3xx', count: 0 },
      { cls: '4xx', count: 0 },
      { cls: '5xx', count: 0 },
    ]);
  });

  it('gives requests the server did not itemize their own row and flags the estimate', () => {
    const data = withStatuses({
      totals: { requests: 1000, errors4xx: 50, errors5xx: 10 },
      items: [{ key: '200', requests: 800 }, { key: '404', requests: 50 }],
      otherRequests: 150,
    });
    const result = statusBreakdown(data)!;
    expect(result.estimate).toBe(true);
    expect(result.rows.at(-1)).toEqual({ cls: 'unitemized', count: 140 });
    expect(sum(result.rows)).toBe(1000);
  });

  it('takes 4xx and 5xx from the exact totals, not the list', () => {
    const data = withStatuses({
      totals: { requests: 100, errors4xx: 30, errors5xx: 5 },
      items: [{ key: '200', requests: 65 }, { key: '404', requests: 20 }],
      otherRequests: 15,
    });
    const rows = Object.fromEntries(statusBreakdown(data)!.rows.map((r) => [r.cls, r.count]));
    expect(rows['4xx']).toBe(30);
    expect(rows['5xx']).toBe(5);
  });

  it('is null when nothing covers the range', () => {
    expect(statusBreakdown(summaryData({ missing: true }))).toBeNull();
  });
});
