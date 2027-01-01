import { describe, expect, it } from 'vitest';
import { demoDrillFetchers, demoSpreadFetcher } from '@/utils/demo-geo-drill';

const q = { from: '2026-01-02T00:00:00.000Z', to: '2026-01-02T01:00:00.000Z', top: 100 };
const signal = new AbortController().signal;
const rows = (a: { items: { requests: number }[]; notKnownRequests?: number | null; otherRequests?: number | null; privateRequests?: number | null; unknownRequests?: number | null }) =>
  a.items.reduce((s, i) => s + i.requests, 0) + (a.notKnownRequests ?? 0) + (a.otherRequests ?? 0) + (a.privateRequests ?? 0) + (a.unknownRequests ?? 0);

describe('demo drill-down answers (T27.8)', () => {
  it('add up at each level, down to the cities of a region', async () => {
    const regions = await demoDrillFetchers.places({ country: 'DE' })(q, signal);
    expect(regions.level).toBe('region');
    expect(rows(regions)).toBe(regions.totals.requests);
    const cities = await demoDrillFetchers.places({ country: 'DE', region: 'BY' })(q, signal);
    expect(cities.level).toBe('city');
    expect(cities.items.map((c) => c.city)).toEqual(['Munich', 'Nuremberg']);
    expect(rows(cities)).toBe(cities.totals.requests);
  });

  it('splits a place among services and routers, adding up to the place', async () => {
    for (const by of ['service', 'router'] as const) {
      const answer = await demoDrillFetchers.services({ country: 'US', region: 'CA' }, by)(q, signal);
      expect(answer.items.length).toBeGreaterThan(0);
      expect(answer.items.reduce((s, i) => s + i.requests, 0) + (answer.otherRequests ?? 0)).toBe(answer.totals.requests);
    }
  });

  it('says where a service is reached from, adding up to its total', async () => {
    const services = await demoDrillFetchers.services({ country: 'US' }, 'service')(q, signal);
    const name = services.items[0].name;
    const spread = await demoSpreadFetcher('service', name, 'country')(q, signal);
    expect(spread.items.length).toBeGreaterThan(1);
    expect(rows(spread)).toBe(spread.totals.requests);
    const inGermany = await demoSpreadFetcher('service', name, 'city', 'DE')(q, signal);
    expect(inGermany.countryCode).toBe('DE');
    expect(inGermany.items.every((c) => c.countryCode === 'DE' && c.city)).toBe(true);
  });
});
