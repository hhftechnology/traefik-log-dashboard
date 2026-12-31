// Placing the server's country counts on the map: every geography fixture
// (api/fixtures/getGeographyCountries, recorded from the server in T14.4)
// puts its listed countries at their label points with the same counts the
// table shows; private, unknown and other requests are never placed.
import { readFileSync, readdirSync } from 'node:fs';
import path from 'node:path';
import { describe, expect, it } from 'vitest';
import { geographySummary, locationRows } from './geography';
import {
  countryPoint,
  equirectangular,
  featureId,
  markerRadius,
  placeCountries,
  sumRequests,
  toFeatureCollection,
} from './geo-features';
import { COUNTRY_POINTS } from './country-points';

const dir = path.resolve(__dirname, '..', '..', '..', 'api', 'fixtures', 'getGeographyCountries');
const fixtures = readdirSync(dir)
  .filter((name) => name.endsWith('.json'))
  .map((name) => ({ name, fixture: JSON.parse(readFileSync(path.join(dir, name), 'utf8')) }))
  .filter(({ fixture }) => fixture.response.status === 200);

describe('country points', () => {
  it('has one point per code, inside the world box', () => {
    const items = COUNTRY_POINTS.split(';');
    const codes = items.map((i) => i.split(':')[0]);
    expect(new Set(codes).size).toBe(codes.length);
    expect(codes.length).toBeGreaterThan(200);
    for (const code of codes) {
      const [lng, lat] = countryPoint(code)!;
      expect(lng).toBeGreaterThanOrEqual(-180);
      expect(lng).toBeLessThanOrEqual(180);
      expect(lat).toBeGreaterThanOrEqual(-90);
      expect(lat).toBeLessThanOrEqual(90);
    }
  });

  it('places the fixture countries where they are', () => {
    const [deLng, deLat] = countryPoint('DE')!;
    expect(deLng).toBeGreaterThan(5);
    expect(deLng).toBeLessThan(15);
    expect(deLat).toBeGreaterThan(47);
    expect(deLat).toBeLessThan(55);
    expect(countryPoint('de')).toEqual(countryPoint('DE'));
    expect(countryPoint('ZZ')).toBeNull();
  });
});

describe('placing countries', () => {
  it.each(fixtures)('map totals equal the table in $name', ({ fixture }) => {
    const summary = geographySummary(fixture.response.body);
    const { placed, unplaced } = placeCountries(summary.countries);
    const tableCountries = locationRows(summary).filter((r) => r.kind === 'country');
    expect(placed.length + unplaced.length).toBe(tableCountries.filter((r) => (r.requests ?? 0) > 0).length);
    const mapSum = placed.reduce((s, c) => s + c.requests, 0) + unplaced.reduce((s, c) => s + c.requests, 0);
    const tableSum = tableCountries.reduce((s, r) => s + (r.requests ?? 0), 0);
    expect(mapSum).toBe(tableSum);
    const collection = toFeatureCollection(placed);
    expect(collection.features.map((f) => f.properties.code)).toEqual(placed.map((c) => c.code));
    expect(collection.features.reduce((s, f) => s + f.properties.requests, 0)).toBe(placed.reduce((s, c) => s + c.requests, 0));
  });

  it('never places private, unknown or other requests', () => {
    const { placed, unplaced } = placeCountries([
      { code: 'DE', requests: 6 },
      { code: 'ZZ', requests: 4 },
      { code: 'FR', requests: 0 },
    ]);
    expect(placed.map((c) => c.code)).toEqual(['DE']);
    expect(unplaced).toEqual([{ code: 'ZZ', requests: 4 }]);
    const two = fixtures.find((f) => f.name === 'aggregate-two-agents.json')!.fixture.response.body;
    const { placed: fromFixture } = placeCountries(geographySummary(two).countries);
    expect(fromFixture.map((c) => [c.code, c.requests])).toEqual([
      ['DE', 6],
      ['FR', 3],
      ['GB', 2],
      ['US', 1],
    ]);
  });

  it('sums the requests of a cluster the way the table counts them', () => {
    const countries = [
      { code: 'DE', requests: 6 },
      { code: 'FR', requests: 3 },
      { code: 'GB', requests: 2 },
    ];
    expect(sumRequests(['de', 'FR'], countries)).toBe(9);
    expect(sumRequests([], countries)).toBe(0);
  });

  it('gives each code its own feature id', () => {
    const ids = COUNTRY_POINTS.split(';').map((i) => featureId(i.split(':')[0]));
    expect(new Set(ids).size).toBe(ids.length);
  });
});

describe('static map helpers', () => {
  it('projects into the 360 x 180 box', () => {
    expect(equirectangular(-180, 90)).toEqual([0, 0]);
    expect(equirectangular(180, -90)).toEqual([360, 180]);
    expect(equirectangular(0, 0)).toEqual([180, 90]);
  });

  it('grows markers with the square root of the count', () => {
    expect(markerRadius(0, 10)).toBe(1.5);
    expect(markerRadius(10, 10)).toBe(7);
    expect(markerRadius(20, 10)).toBe(7);
    expect(markerRadius(2.5, 10)).toBeCloseTo(1.5 + 5.5 * 0.5);
  });
});
