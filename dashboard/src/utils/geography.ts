// Requests by country for a time range, read from the server's summaries
// (GET /geography/countries, getGeographyCountries). The server worked out
// each request's country once, when it was ingested, so the browser never
// looks an address up to draw this view (#232).
//
// The rows a view shows always add up to the server's total: every listed
// country, the countries past the list ("Other countries"), private
// addresses and public addresses with no known country.
import { api, type Schemas } from '@/api/client';
import type { GeoLocation } from '@/utils/types';

export type GeographyCountries = Schemas['GeographyCountries'];

export interface GeographyQuery {
  /** Omitted means every agent the session may read; the server decides. */
  agentIds?: string[];
  from: string;
  to: string;
  top: number;
}

export type GeographyFetcher = (query: GeographyQuery, signal: AbortSignal) => Promise<GeographyCountries>;

/** Countries asked for: the most the contract allows in one answer. */
export const GEOGRAPHY_TOP = 100;

export function geographyQueryString(q: GeographyQuery): string {
  const params = new URLSearchParams();
  for (const id of q.agentIds ?? []) params.append('agentId', id);
  params.set('from', q.from);
  params.set('to', q.to);
  params.set('top', String(q.top));
  return params.toString();
}

export const fetchGeography: GeographyFetcher = (q, signal) =>
  api<GeographyCountries>('GET', `/geography/countries?${geographyQueryString(q)}`, undefined, { signal });

/** What the geography views take from one answer. Null counts are unknown, never 0. */
export interface GeographySummary {
  countries: { code: string; requests: number }[];
  /** Requests with a known country that are not in countries. */
  otherCountries: number | null;
  private: number | null;
  unknown: number | null;
  total: number | null;
  /** The range is not fully summarized yet. */
  incomplete: boolean;
  interval: GeographyCountries['interval'];
}

export function geographySummary(answer: GeographyCountries): GeographySummary {
  return {
    countries: answer.items.map((item) => ({ code: item.countryCode, requests: item.requests })),
    otherCountries: answer.otherRequests ?? null,
    private: answer.totals.privateRequests ?? null,
    unknown: answer.totals.unknownRequests ?? null,
    total: answer.totals.requests ?? null,
    incomplete: !answer.interval.complete,
    interval: answer.interval,
  };
}

export type LocationRowKind = 'country' | 'other' | 'private' | 'unknown';

export interface LocationRow {
  /** ISO code for a country; "other", "private" or "unknown" otherwise. */
  key: string;
  kind: LocationRowKind;
  name: string;
  /** ISO 3166-1 alpha-2 code; null for every row that is not a country. */
  code: string | null;
  requests: number | null;
}

const regionNames = (() => {
  try {
    return new Intl.DisplayNames(['en'], { type: 'region' });
  } catch {
    return null;
  }
})();

/** "Germany" for DE; the code itself when the browser has no name for it. */
export function countryName(code: string): string {
  try {
    return regionNames?.of(code) ?? code;
  } catch {
    return code;
  }
}

/**
 * One row per country, then Other countries, Private network and Unknown
 * location. Rows with no requests are left out, except a row whose count
 * is unknown while the total is known: that one stays, so the reader sees
 * it is not known.
 */
export function locationRows(summary: GeographySummary): LocationRow[] {
  const rows: LocationRow[] = summary.countries.map((c) => ({
    key: c.code,
    kind: 'country',
    name: countryName(c.code),
    code: c.code,
    requests: c.requests,
  }));
  const extra: LocationRow[] = [
    { key: 'other', kind: 'other', name: 'Other countries', code: null, requests: summary.otherCountries },
    { key: 'private', kind: 'private', name: 'Private network', code: null, requests: summary.private },
    { key: 'unknown', kind: 'unknown', name: 'Unknown location', code: null, requests: summary.unknown },
  ];
  for (const row of extra) {
    if (row.requests === null ? summary.total !== null : row.requests > 0) rows.push(row);
  }
  return rows;
}

/** The sum of the rows; null when any row is unknown. */
export function rowsTotal(rows: LocationRow[]): number | null {
  let sum = 0;
  for (const row of rows) {
    if (row.requests === null) return null;
    sum += row.requests;
  }
  return sum;
}

/**
 * The listed countries in the shape the map card takes. Private and unknown
 * requests have no place, so they never get a country or coordinates; the
 * map places a country at its own centre.
 */
export function mapLocations(summary: GeographySummary): GeoLocation[] {
  return summary.countries.filter((c) => c.requests > 0).map((c) => ({ country: c.code, count: c.requests }));
}
