import { describe, expect, it } from 'vitest';
import { childLevel, cityPoints, drillRows, geoSync, parsePath, pathKey, type GeographyPlaces } from './geo-drill';

const interval = { from: '2026-01-02T00:00:00.000Z', to: '2026-01-02T01:00:00.000Z', complete: true };
const collection = { approximate: false, collectedSince: '2026-01-01T00:00:00.000Z' };

function place(over: Partial<GeographyPlaces['items'][number]>): GeographyPlaces['items'][number] {
  return { countryCode: 'DE', regionCode: null, region: null, city: null, latitude: null, longitude: null, requests: 1, ...over };
}

describe('geo-drill', () => {
  it('turns a city answer into rows that add up and open the city', () => {
    const answer: GeographyPlaces = {
      interval,
      level: 'city',
      countryCode: 'DE',
      regionCode: 'BY',
      totals: { requests: 10 },
      items: [place({ regionCode: 'BY', region: 'Bavaria', city: 'Munich', latitude: 48.14, longitude: 11.58, requests: 6 }), place({ regionCode: 'BY', city: 'Nuremberg', requests: 3 })],
      privateRequests: 0,
      unknownRequests: 0,
      notKnownRequests: 1,
      notCollectedRequests: 0,
      otherRequests: 0,
      collection,
    };
    const rows = drillRows(answer, { country: 'DE', region: 'BY' });
    expect(rows.map((r) => [r.name, r.requests])).toEqual([
      ['Munich', 6],
      ['Nuremberg', 3],
      ['City not known', 1],
    ]);
    expect(rows[0].path).toEqual({ country: 'DE', region: 'BY', city: 'Munich' });
    expect(rows.reduce((s, r) => s + (r.requests ?? 0), 0)).toBe(10);
    expect(cityPoints(answer)).toEqual([{ code: 'DE/BY/Munich', requests: 6, lng: 11.58, lat: 48.14, name: 'Munich, Germany' }]);
  });

  it('keeps unknown counts as unknown, never 0', () => {
    const answer: GeographyPlaces = {
      interval,
      level: 'region',
      countryCode: 'DE',
      regionCode: null,
      totals: { requests: 5 },
      items: [],
      privateRequests: 0,
      unknownRequests: 0,
      notKnownRequests: null,
      notCollectedRequests: null,
      otherRequests: null,
      collection,
    };
    const rows = drillRows(answer);
    expect(rows.map((r) => [r.kind, r.requests])).toEqual([
      ['notKnown', null],
      ['notCollected', null],
      ['other', null],
    ]);
  });

  it('keeps requests counted with cities off apart from places a capped list dropped, the rows adding up', () => {
    const answer: GeographyPlaces = {
      interval,
      level: 'region',
      countryCode: 'DE',
      regionCode: null,
      totals: { requests: 20 },
      items: [place({ regionCode: 'BY', region: 'Bavaria', requests: 12 })],
      privateRequests: 0,
      unknownRequests: 0,
      notKnownRequests: 1,
      notCollectedRequests: 4,
      otherRequests: 3,
      collection,
    };
    const rows = drillRows(answer, { country: 'DE' });
    expect(rows.map((r) => [r.kind, r.requests])).toEqual([
      ['place', 12],
      ['notKnown', 1],
      ['notCollected', 4],
      ['other', 3],
    ]);
    expect(rows.reduce((s, r) => s + (r.requests ?? 0), 0)).toBe(20);
  });

  it('adds no not-collected row to a spread answer, which has no such count', () => {
    const spread = {
      interval,
      level: 'region' as const,
      countryCode: 'DE',
      regionCode: null,
      totals: { requests: 2 },
      items: [place({ regionCode: 'BY', requests: 2 })],
      privateRequests: 0,
      unknownRequests: 0,
      notKnownRequests: 0,
      otherRequests: 0,
      collection,
    };
    expect(drillRows(spread).some((r) => r.kind === 'notCollected')).toBe(false);
  });

  it('reads paths back and knows the next level', () => {
    for (const path of [{}, { country: 'DE' }, { country: 'DE', region: 'BY' }, { country: 'DE', region: 'BY', city: 'Munich' }]) {
      expect(parsePath(pathKey(path))).toEqual(path);
    }
    expect(parsePath('de/BY')).toEqual({});
    expect(parsePath('DE/bad-region/X')).toEqual({ country: 'DE' });
    expect(childLevel({})).toBe('country');
    expect(childLevel({ country: 'DE' })).toBe('region');
    expect(childLevel({ country: 'DE', region: 'BY' })).toBe('city');
    expect(childLevel({ country: 'DE', region: 'BY', city: 'Munich' })).toBeNull();
  });
});

describe('the place in the address', () => {
  it('keeps a city name with a slash whole', () => {
    const path = { country: 'DE', region: 'BY', city: 'A/B' };
    const key = pathKey(path);
    expect(key).toBe('DE/BY/A%2FB');
    expect(parsePath(key)).toEqual(path);
    expect(parsePath(pathKey({ country: 'DE', region: 'BY', city: 'München' }))).toEqual({ country: 'DE', region: 'BY', city: 'München' });
    expect(parsePath('DE/BY/A/B')).toEqual({});
    expect(parsePath('DE/BY/%E0%A4%A')).toEqual({ country: 'DE', region: 'BY' });
  });

  it('follows the selection: Germany, Bavaria, then France leaves no Bavaria behind', () => {
    // Bavaria is open; France is then picked in the table.
    const seen = { key: 'DE/BY', country: 'DE' };
    expect(geoSync(seen, 'DE/BY', 'FR')).toEqual({ keep: 'FR' });
    // The address now says FR: nothing more to do.
    expect(geoSync({ key: 'DE/BY', country: 'FR' }, 'FR', 'FR')).toBeNull();
    // Clearing the selection clears the address.
    expect(geoSync({ key: 'FR', country: 'FR' }, 'FR', null)).toEqual({ keep: null });
  });

  it('lets the address lead when it changes: reloads, shared links, Back and Forward', () => {
    // A reload with a place in the address selects its country.
    expect(geoSync(null, 'DE/BY/Munich', null)).toEqual({ select: 'DE' });
    expect(geoSync(null, 'DE/BY/Munich', 'FR')).toEqual({ select: 'DE' });
    // Back from France to Bavaria.
    expect(geoSync({ key: 'FR', country: 'FR' }, 'DE/BY', 'FR')).toEqual({ select: 'DE' });
    // Back to the world.
    expect(geoSync({ key: 'DE', country: 'DE' }, null, 'DE')).toEqual({ select: null });
    // First render with a selection and an empty address: the address takes it.
    expect(geoSync(null, null, 'DE')).toEqual({ keep: 'DE' });
    expect(geoSync(null, null, null)).toBeNull();
  });
});
