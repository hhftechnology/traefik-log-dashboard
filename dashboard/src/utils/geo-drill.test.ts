import { describe, expect, it } from 'vitest';
import { childLevel, cityPoints, drillRows, parsePath, pathKey, type GeographyPlaces } from './geo-drill';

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
      otherRequests: null,
      collection,
    };
    const rows = drillRows(answer);
    expect(rows.map((r) => [r.kind, r.requests])).toEqual([
      ['notKnown', null],
      ['other', null],
    ]);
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
