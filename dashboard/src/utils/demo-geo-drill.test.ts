import { describe, expect, it } from 'vitest';
import { demoDrillFetchers, demoSpreadFetcher } from '@/utils/demo-geo-drill';

const q = { from: '2026-01-02T00:00:00.000Z', to: '2026-01-02T01:00:00.000Z', top: 100 };
const signal = new AbortController().signal;
const itemSum = (a: { items: { requests: number }[] }) => a.items.reduce((s, i) => s + i.requests, 0);
const rows = (a: {
  items: { requests: number }[];
  notKnownRequests?: number | null;
  otherRequests?: number | null;
  privateRequests?: number | null;
  unknownRequests?: number | null;
  notCollectedRequests?: number | null;
}) =>
  itemSum(a) + (a.notKnownRequests ?? 0) + (a.notCollectedRequests ?? 0) + (a.otherRequests ?? 0) + (a.privateRequests ?? 0) + (a.unknownRequests ?? 0);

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

  it('splits a place among services and routers, each level adding up to its place', async () => {
    const bavaria = await demoDrillFetchers.places({ country: 'DE', region: 'BY' })(q, signal);
    const germany = await demoDrillFetchers.places({ country: 'DE' })(q, signal);
    for (const by of ['service', 'router'] as const) {
      const region = await demoDrillFetchers.services({ country: 'DE', region: 'BY' }, by)(q, signal);
      expect(region.items.length).toBeGreaterThan(0);
      expect(itemSum(region) + (region.otherRequests ?? 0)).toBe(region.totals.requests);
      expect(region.totals.requests).toBe(bavaria.totals.requests);
      const country = await demoDrillFetchers.services({ country: 'DE' }, by)(q, signal);
      expect(country.totals.requests).toBe(germany.totals.requests);
      // A city's services are part of its region's, and add up to the
      // city's own count in the place table.
      const munich = await demoDrillFetchers.services({ country: 'DE', region: 'BY', city: 'Munich' }, by)(q, signal);
      const munichPlace = bavaria.items.find((c) => c.city === 'Munich');
      expect(munichPlace).toBeDefined();
      expect(munich.items.length).toBeGreaterThan(0);
      expect(munich.totals.requests).toBe(munichPlace?.requests);
      expect(itemSum(munich) + (munich.otherRequests ?? 0)).toBe(munich.totals.requests);
      for (const it of munich.items) {
        expect(it.requests).toBeLessThanOrEqual(region.items.find((r) => r.name === it.name)?.requests ?? 0);
      }
    }
  });

  it('says where a service is reached from, every level adding up to its total and to the country above', async () => {
    const services = await demoDrillFetchers.services({ country: 'DE' }, 'service')(q, signal);
    const name = services.items[0].name;
    const byCountry = await demoSpreadFetcher('service', name, 'country')(q, signal);
    expect(byCountry.items.length).toBeGreaterThan(1);
    expect(rows(byCountry)).toBe(byCountry.totals.requests);
    const germany = byCountry.items.find((c) => c.countryCode === 'DE')?.requests ?? 0;
    expect(germany).toBe(services.items[0].requests);

    for (const level of ['region', 'city'] as const) {
      const inGermany = await demoSpreadFetcher('service', name, level, 'DE')(q, signal);
      expect(inGermany.countryCode).toBe('DE');
      expect(inGermany.items.length).toBeGreaterThan(0);
      expect(inGermany.items.every((c) => c.countryCode === 'DE')).toBe(true);
      expect(rows(inGermany)).toBe(inGermany.totals.requests);
      expect(itemSum(inGermany)).toBeLessThanOrEqual(inGermany.totals.requests ?? 0);
      // Germany's rows and its not-known requests are the country's count.
      expect(inGermany.totals.requests).toBe(germany);
    }
    const regions = await demoSpreadFetcher('service', name, 'region', 'DE')(q, signal);
    expect(regions.items.map((r) => r.regionCode).sort()).toEqual(['BE', 'BY', 'HE']);
    const cities = await demoSpreadFetcher('service', name, 'city', 'DE')(q, signal);
    expect(cities.items.map((c) => c.city)).toEqual(expect.arrayContaining(['Munich', 'Berlin']));
  });
});
