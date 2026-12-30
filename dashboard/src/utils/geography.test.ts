// The geography rows add up to the server's total for every shared country
// fixture T14.4 recorded from the real server (api/fixtures/
// getGeographyCountries/aggregate-*.json), and private and unknown requests
// never get a country or a place on the map. The mobile client (T19.1) reads
// the same fixtures, so both clients show the same numbers.
import { readFileSync, readdirSync } from 'node:fs';
import path from 'node:path';
import { describe, expect, it } from 'vitest';
import {
  countryName,
  geographyQueryString,
  geographySummary,
  locationRows,
  mapLocations,
  rowsTotal,
  type GeographyCountries,
} from './geography';

const dir = path.resolve(__dirname, '..', '..', '..', 'api', 'fixtures', 'getGeographyCountries');

interface Fixture {
  response: { status: number; body: GeographyCountries };
}

const fixtures = readdirSync(dir)
  .filter((name) => name.startsWith('aggregate-'))
  .map((name) => ({ name, fixture: JSON.parse(readFileSync(path.join(dir, name), 'utf8')) as Fixture }))
  .filter(({ fixture }) => fixture.response.status === 200);

function body(name: string): GeographyCountries {
  return fixtures.find((f) => f.name === name)!.fixture.response.body;
}

describe('geography fixtures', () => {
  it('finds the server answers T14.4 recorded', () => {
    expect(fixtures.map((f) => f.name).sort()).toEqual(['aggregate-missing-input.json', 'aggregate-top-cut.json', 'aggregate-two-agents.json']);
  });

  it.each(fixtures)('rows add up to the total in $name', ({ fixture }) => {
    const summary = geographySummary(fixture.response.body);
    const rows = locationRows(summary);
    if (summary.total !== null) expect(rowsTotal(rows)).toBe(summary.total);
    else expect(rows).toEqual([]);
    for (const row of rows) {
      if (row.kind !== 'country') expect(row.code).toBeNull();
    }
  });

  it('shows the oracle totals of the two-agent answer', () => {
    const rows = locationRows(geographySummary(body('aggregate-two-agents.json')));
    expect(rows.map((r) => [r.key, r.requests])).toEqual([
      ['DE', 6],
      ['FR', 3],
      ['GB', 2],
      ['US', 1],
      ['private', 6],
      ['unknown', 5],
    ]);
    expect(rowsTotal(rows)).toBe(23);
  });

  it('keeps the countries past the cut in an Other row', () => {
    const rows = locationRows(geographySummary(body('aggregate-top-cut.json')));
    expect(rows.map((r) => r.key)).toEqual(['DE', 'other', 'private', 'unknown']);
    expect(rows.find((r) => r.key === 'other')!.requests).toBe(6);
    expect(rowsTotal(rows)).toBe(23);
  });

  it('shows nothing invented for an agent with no input', () => {
    const summary = geographySummary(body('aggregate-missing-input.json'));
    expect(summary.total).toBeNull();
    expect(summary.incomplete).toBe(true);
    expect(locationRows(summary)).toEqual([]);
    expect(mapLocations(summary)).toEqual([]);
  });
});

describe('locationRows', () => {
  const base = geographySummary({
    interval: { from: '2026-01-02T10:00:00.000Z', to: '2026-01-02T10:05:00.000Z', complete: true, granularity: 'minute' },
    items: [{ countryCode: 'DE', requests: 4 }],
    otherRequests: 0,
    totals: { requests: 9, privateRequests: 0, unknownRequests: null },
    locations: [],
  });

  it('keeps an unknown count as unknown, never as 0', () => {
    const rows = locationRows(base);
    expect(rows.map((r) => r.key)).toEqual(['DE', 'unknown']);
    expect(rows[1].requests).toBeNull();
    expect(rowsTotal(rows)).toBeNull();
  });

  it('gives the map only the listed countries, with no place for private or unknown requests', () => {
    expect(mapLocations(base)).toEqual([{ country: 'DE', count: 4 }]);
  });
});

describe('countryName', () => {
  it('names a country from its ISO code', () => {
    expect(countryName('DE')).toBe('Germany');
  });
});

describe('geographyQueryString', () => {
  it('asks for every agent, the range and the top countries', () => {
    const q = new URLSearchParams(geographyQueryString({ agentIds: ['a1', 'a2'], from: 'f', to: 't', top: 100 }));
    expect(q.getAll('agentId')).toEqual(['a1', 'a2']);
    expect(q.get('top')).toBe('100');
  });
});
