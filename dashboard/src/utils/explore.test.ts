import { describe, expect, it } from 'vitest';
import { DEFAULT_RANGE } from '@/hooks/useSummaries';
import {
  countFacet,
  isFilterable,
  NOT_AVAILABLE,
  parseDashboardSearch,
  recordStats,
  searchFilters,
  searchRange,
  withExplore,
  withRange,
  type AccessLogRecord,
} from './explore';

function record(over: Partial<AccessLogRecord> = {}): AccessLogRecord {
  return {
    id: 'rec', time: '2026-01-02T00:00:00.000Z', clientIp: '192.0.2.1', method: 'GET', host: 'a.example.test', path: '/', status: 200,
    durationMs: 10, sizeBytes: 1, service: 'a@docker', router: 'a@docker', entryPoint: 'web', countryCode: null, ...over,
  };
}

describe('isFilterable', () => {
  it.each([
    ['status', '404', true], ['status', '5xx', true], ['status', '600', false], ['status', 'unknown', false],
    ['path', '/a', true], ['path', 'a', false], ['path', `/${'a'.repeat(2048)}`, false],
    ['method', 'GET', true], ['method', 'BREW', false],
    ['service', NOT_AVAILABLE, false], ['service', '', false], ['service', 'a@docker', true],
  ] as const)('%s %s: %s', (facet, value, ok) => expect(isFilterable(facet, value)).toBe(ok));
});

describe('parseDashboardSearch', () => {
  it('drops what is not valid and leaves the defaults out', () => {
    expect(parseDashboardSearch({ tab: 'nope', range: '9y', explore: true, status: 999, path: 'x', other: 1 })).toEqual({ explore: true });
    expect(parseDashboardSearch({ tab: 'overview' })).toEqual({});
  });

  it('ignores filters while the explorer is closed', () => {
    expect(parseDashboardSearch({ service: 'a@docker' })).toEqual({});
  });

  it('takes a custom interval over a preset, only when it runs forward', () => {
    const from = '2026-01-02T00:00:00.000Z';
    const to = '2026-01-02T01:00:00.000Z';
    expect(parseDashboardSearch({ from, to, range: '7d' })).toEqual({ from, to });
    expect(parseDashboardSearch({ from: to, to: from, range: '7d' })).toEqual({ range: '7d' });
  });

  it('reads a status code as text whichever way the URL gives it', () => {
    for (const status of [404, '404']) expect(searchFilters(parseDashboardSearch({ explore: true, status }))).toEqual({ status: '404' });
  });

  it('is stable: parsing its own answer changes nothing', () => {
    const once = parseDashboardSearch({ tab: 'traffic', range: '7d', explore: 'true', status: '404', host: 'a.example.test' });
    expect(parseDashboardSearch({ ...once })).toEqual(once);
  });
});

describe('moving through the view', () => {
  const start = parseDashboardSearch({ tab: 'traffic', range: '7d' });

  it('opens, replaces and closes the trail without touching tab and range', () => {
    const open = withExplore(start, { service: 'a@docker', status: '5xx' });
    expect(open).toEqual({ tab: 'traffic', range: '7d', explore: true, service: 'a@docker', status: '5xx' });
    expect(withExplore(open, { host: 'b.example.test' })).toEqual({ tab: 'traffic', range: '7d', explore: true, host: 'b.example.test' });
    expect(withExplore(open, null)).toEqual(start);
  });

  it('keeps the trail when the range changes', () => {
    const custom = { kind: 'custom' as const, from: '2026-01-02T00:00:00.000Z', to: '2026-01-02T01:00:00.000Z' };
    const next = withRange(withExplore(start, { status: '404' }), custom);
    expect(searchRange(next)).toEqual(custom);
    expect(searchFilters(next)).toEqual({ status: '404' });
    expect(searchRange(withRange(next, { kind: 'preset', preset: '30d' }))).toEqual({ kind: 'preset', preset: '30d' });
    expect(searchRange({})).toEqual(DEFAULT_RANGE);
  });
});

describe('figures for loaded records', () => {
  it('counts values, most frequent first, leaving out missing ones', () => {
    const records = [record({ status: 500 }), record({ status: 200 }), record({ status: 200 }), record({ status: null })];
    expect(countFacet(records, 'status')).toEqual([{ value: '200', count: 2 }, { value: '500', count: 1 }]);
  });

  it('works out errors and nearest-rank percentiles, and null for nothing known', () => {
    const records = Array.from({ length: 20 }, (_, i) => record({ durationMs: i + 1, status: i < 5 ? 500 : 200 }));
    expect(recordStats(records)).toEqual({ errorShare: 25, medianMs: 10, p95Ms: 19 });
    expect(recordStats([record({ durationMs: null, status: null })])).toEqual({ errorShare: null, medianMs: null, p95Ms: null });
  });
});

describe('the geography place and where-from in the address (T27.7)', () => {
  it('keeps a valid place key and cuts an invalid one back to what is valid', () => {
    expect(parseDashboardSearch({ geo: 'DE/BY/Munich' }).geo).toBe('DE/BY/Munich');
    expect(parseDashboardSearch({ geo: 'DE/BY' }).geo).toBe('DE/BY');
    expect(parseDashboardSearch({ geo: 'DE/bad region/Munich' }).geo).toBe('DE');
    expect(parseDashboardSearch({ geo: 'de' }).geo).toBeUndefined();
    expect(parseDashboardSearch({ geo: 'DE/BY/Munich/extra' }).geo).toBeUndefined();
  });

  it('keeps a service or router to show where it is reached from', () => {
    expect(parseDashboardSearch({ reach: 'service:web@docker' }).reach).toBe('service:web@docker');
    expect(parseDashboardSearch({ reach: 'router:api' }).reach).toBe('router:api');
    expect(parseDashboardSearch({ reach: 'host:example.com' }).reach).toBeUndefined();
    expect(parseDashboardSearch({ reach: 'service:' }).reach).toBeUndefined();
    // The name is held to 256 characters, apart from its prefix.
    expect(parseDashboardSearch({ reach: `service:${'a'.repeat(256)}` }).reach).toBe(`service:${'a'.repeat(256)}`);
    expect(parseDashboardSearch({ reach: `service:${'a'.repeat(257)}` }).reach).toBeUndefined();
  });

  it('keeps an encoded city name with a slash whole', () => {
    expect(parseDashboardSearch({ geo: 'DE/BY/A%2FB' }).geo).toBe('DE/BY/A%2FB');
    expect(parseDashboardSearch({ geo: 'DE/BY/%E0%A4%A' }).geo).toBe('DE/BY');
  });

  it('keeps both when the request explorer opens and closes', () => {
    const start = parseDashboardSearch({ tab: 'geography', geo: 'DE/BY', reach: 'service:web' });
    const opened = withExplore(start, { service: 'web' });
    expect(opened.geo).toBe('DE/BY');
    expect(opened.reach).toBe('service:web');
    expect(withExplore(opened, null).reach).toBe('service:web');
  });
});
