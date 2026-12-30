import { describe, expect, it } from 'vitest';
import { fetchDemoAccessLogs } from './demo-access-logs';
import type { AccessLogQuery } from '@/hooks/useAccessLogs';

const from = '2026-01-02T00:00:00.000Z';
const to = '2026-01-02T01:00:00.000Z';
const read = (over: Partial<AccessLogQuery> = {}) =>
  fetchDemoAccessLogs({ agentId: '', filters: {}, from, to, limit: 100, ...over }, new AbortController().signal);

describe('demo access records', () => {
  it('honors every filter', async () => {
    const filters = { service: 'demo-svc-02@docker', host: 'api.example.test', path: '/store', status: '5xx', method: 'POST' };
    const { items } = await read({ filters });
    expect(items.length).toBeGreaterThan(0);
    for (const item of items) {
      expect(item).toMatchObject({ service: filters.service, host: filters.host, method: 'POST' });
      expect(item.path).toMatch(/^\/store/);
      expect(item.status).toBeGreaterThanOrEqual(500);
    }
  });

  it('pages through distinct records inside the interval, newest first, then ends', async () => {
    const seen: string[] = [];
    const times: number[] = [];
    let cursor: string | undefined;
    do {
      const page = await read({ cursor });
      seen.push(...page.items.map((item) => item.id));
      times.push(...page.items.map((item) => Date.parse(item.time)));
      cursor = page.nextCursor ?? undefined;
    } while (cursor);
    expect(new Set(seen).size).toBe(seen.length);
    expect(times).toEqual([...times].sort((a, b) => b - a));
    expect(Math.min(...times)).toBeGreaterThanOrEqual(Date.parse(from));
    expect(Math.max(...times)).toBeLessThan(Date.parse(to));
  });

  it('answers nothing for a value the demo does not have', async () => {
    expect(await read({ filters: { service: 'nope' } })).toEqual({ items: [], nextCursor: null });
  });
});
