import { describe, expect, it } from 'vitest';
import { distinctLabel, topN, type TopList } from './top-n';

function services(count: number, otherRequests: number | null = 0): TopList {
  return {
    items: Array.from({ length: count }, (_, i) => ({ key: `svc-${String(i).padStart(2, '0')}@docker`, requests: 2000 - i * 15 })),
    otherRequests,
  };
}

describe('topN', () => {
  it('shows the first n and puts the rest in Other, so rows plus Other equal the total (#188)', () => {
    const list = services(17);
    const all = list.items.reduce((sum, item) => sum + item.requests, 0);
    const result = topN(list, 10);
    expect(result.rows).toHaveLength(10);
    expect(result.rows[0].key).toBe('svc-00@docker');
    expect(result.other).toBe(list.items.slice(10).reduce((sum, item) => sum + item.requests, 0));
    expect(result.total).toBe(all);
    expect(result.rows.reduce((sum, row) => sum + row.requests, 0) + (result.other ?? 0)).toBe(all);
    expect(result.distinct).toEqual({ count: 17, exact: true });
    expect(distinctLabel(result.distinct)).toBe('17');
  });

  it('adds the server otherRequests to Other and says the count is a lower bound', () => {
    const result = topN(services(100, 5000), 10);
    expect(result.distinct).toEqual({ count: 100, exact: false });
    expect(distinctLabel(result.distinct)).toBe('100+');
    expect(result.other).toBeGreaterThan(5000);
  });

  it('keeps an unknown rest unknown instead of counting it as zero', () => {
    const result = topN(services(3, null), 10);
    expect(result.rows).toHaveLength(3);
    expect(result.other).toBeNull();
    expect(result.total).toBeNull();
    expect(result.distinct.exact).toBe(false);
  });

  it('has an Other of zero when every value fits', () => {
    const result = topN(services(4), 10);
    expect(result.other).toBe(0);
    expect(result.total).toBe(result.rows.reduce((sum, row) => sum + row.requests, 0));
  });

  it('treats a missing list as empty and a limit below zero as zero', () => {
    expect(topN(null, 10)).toEqual({ rows: [], other: 0, total: 0, distinct: { count: 0, exact: true } });
    expect(topN(services(5), -1).rows).toEqual([]);
  });
});
