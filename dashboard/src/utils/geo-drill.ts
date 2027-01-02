// The geography drill-down (T27.6): places one level down a place, the
// services or routers of a place, and where a service or router is reached
// from, read from the server's geography breakdown (getGeographyPlaces,
// getGeographyBreakdown, getGeographySpread). Like the country summary, the
// rows of each answer add up to its total with the not-known and other
// rows, and a count the server does not have is null, never 0.
import { api, type Schemas } from '@/api/client';
import type { RangedFetcher, RangedQuery } from '@/hooks/useRangedRead';
import { countryName } from '@/utils/geography';

export type GeographyPlaces = Schemas['GeographyPlaces'];
export type GeographyBreakdown = Schemas['GeographyBreakdown'];
export type GeographySpread = Schemas['GeographySpread'];
export type GeoPlaceCount = Schemas['GeoPlaceCount'];

/** Where the drill-down stands: nothing is the world. */
export interface GeoPath {
  country?: string;
  region?: string;
  city?: string;
}

export type GeoBy = 'service' | 'router';
export type GeoLevel = 'country' | 'region' | 'city';

/** Rows asked for: the most the contract allows. */
export const DRILL_TOP = 100;

function baseParams(q: RangedQuery): URLSearchParams {
  const params = new URLSearchParams();
  for (const id of q.agentIds ?? []) params.append('agentId', id);
  params.set('from', q.from);
  params.set('to', q.to);
  params.set('top', String(q.top));
  return params;
}

export function placesFetcher(path: GeoPath): RangedFetcher<GeographyPlaces> {
  return (q, signal) => {
    const params = baseParams(q);
    if (path.country) params.set('country', path.country);
    if (path.country && path.region) params.set('region', path.region);
    return api<GeographyPlaces>('GET', `/geography/places?${params.toString()}`, undefined, { signal });
  };
}

export function breakdownFetcher(path: GeoPath, by: GeoBy): RangedFetcher<GeographyBreakdown> {
  return (q, signal) => {
    const params = baseParams(q);
    params.set('by', by);
    params.set('country', path.country ?? '');
    if (path.region) params.set('region', path.region);
    if (path.region && path.city) params.set('city', path.city);
    return api<GeographyBreakdown>('GET', `/geography/breakdown?${params.toString()}`, undefined, { signal });
  };
}

export function spreadFetcher(by: GeoBy, name: string, level: GeoLevel, country?: string): RangedFetcher<GeographySpread> {
  return (q, signal) => {
    const params = baseParams(q);
    params.set(by, name);
    params.set('level', level);
    if (country) params.set('country', country);
    return api<GeographySpread>('GET', `/geography/spread?${params.toString()}`, undefined, { signal });
  };
}

/**
 * A path's stable key, for reads and the address: its parts joined by "/",
 * each encoded, so a city whose name holds a "/" keeps all of it.
 */
export function pathKey(path: GeoPath): string {
  return [path.country, path.region, path.city]
    .filter((part): part is string => !!part)
    .map((part) => encodeURIComponent(part))
    .join('/');
}

/** Decodes one part of a path key; null when it is not valid encoding. */
function decodePart(part: string): string | null {
  try {
    return decodeURIComponent(part);
  } catch {
    return null;
  }
}

/** The level the places under a path are: what a click on a row opens. */
export function childLevel(path: GeoPath): GeoLevel | null {
  if (!path.country) return 'country';
  if (!path.region) return 'region';
  if (!path.city) return 'city';
  return null;
}

/** One row of a drill-down table. */
export interface DrillRow {
  key: string;
  kind: 'place' | 'notKnown' | 'notCollected' | 'other' | 'private' | 'unknown';
  name: string;
  /** The place the row opens; null for rows that are not a place. */
  path: GeoPath | null;
  requests: number | null;
  country: string | null;
}

/** A place's label: "Munich", "Bavaria (BY)" or "Germany". */
export function placeLabel(p: GeoPlaceCount): string {
  if (p.city) return p.city;
  if (p.regionCode) return p.region ? `${p.region} (${p.regionCode})` : p.regionCode;
  return countryName(p.countryCode);
}

/** The rows of a places or spread answer, adding up to its total. */
export function drillRows(
  answer: Pick<GeographyPlaces, 'items' | 'privateRequests' | 'unknownRequests' | 'notKnownRequests' | 'otherRequests' | 'totals' | 'level'> &
    Partial<Pick<GeographyPlaces, 'notCollectedRequests'>>,
  parent: GeoPath = {},
): DrillRow[] {
  const rows: DrillRow[] = answer.items.map((p) => {
    const path: GeoPath =
      answer.level === 'country'
        ? { country: p.countryCode }
        : answer.level === 'region'
          ? { country: p.countryCode, region: p.regionCode ?? undefined }
          : { country: p.countryCode, region: p.regionCode ?? parent.region, city: p.city ?? undefined };
    return { key: pathKey(path), kind: 'place', name: placeLabel(p), path, requests: p.requests, country: p.countryCode };
  });
  const notKnownName = answer.level === 'city' ? 'City not known' : answer.level === 'region' ? 'Region not known' : 'Not known';
  const extra: DrillRow[] = [
    { key: 'not-known', kind: 'notKnown', name: notKnownName, path: null, requests: answer.notKnownRequests ?? null, country: null },
    // Only a places answer says how many requests had city collection off.
    ...(answer.notCollectedRequests === undefined
      ? []
      : [{ key: 'not-collected', kind: 'notCollected', name: 'Not collected (cities off)', path: null, requests: answer.notCollectedRequests, country: null } as DrillRow]),
    { key: 'other', kind: 'other', name: 'Other places', path: null, requests: answer.otherRequests ?? null, country: null },
    { key: 'private', kind: 'private', name: 'Private network', path: null, requests: answer.privateRequests ?? null, country: null },
    { key: 'unknown', kind: 'unknown', name: 'Unknown location', path: null, requests: answer.unknownRequests ?? null, country: null },
  ];
  const total = answer.totals.requests ?? null;
  for (const row of extra) {
    if (row.requests === null ? total !== null : row.requests > 0) rows.push(row);
  }
  return rows;
}

/** City points for the map: code is the city's path key, never a country code. */
export function cityPoints(answer: GeographyPlaces | GeographySpread | null): { code: string; requests: number; lng: number; lat: number; name: string }[] {
  if (!answer) return [];
  const out = [];
  for (const p of answer.items) {
    if (p.city == null || p.latitude == null || p.longitude == null || !(p.requests > 0)) continue;
    const path = { country: p.countryCode, region: p.regionCode ?? undefined, city: p.city };
    out.push({ code: pathKey(path), requests: p.requests, lng: p.longitude, lat: p.latitude, name: `${p.city}, ${countryName(p.countryCode)}` });
  }
  return out;
}

/** Reads a path back from pathKey's form; anything else is the world. */
export function parsePath(key: string | null | undefined): GeoPath {
  if (!key) return {};
  const parts = key.split('/');
  if (parts.length > 3) return {};
  const [country, region, rawCity] = parts;
  if (!country || !/^[A-Z]{2}$/.test(country)) return {};
  const out: GeoPath = { country };
  if (region && /^[A-Z0-9]{1,3}$/.test(region)) {
    out.region = region;
    const city = rawCity ? decodePart(rawCity) : null;
    if (city && city.length <= 256) out.city = city;
  }
  return out;
}

/** What the address and the shared country selection last were. */
export interface GeoSeen {
  key: string | null;
  country: string | null;
}

/** The one change that brings the address and the selection back in step. */
export type GeoSync = { select: string | null } | { keep: string | null } | null;

/**
 * Keeps the address and the shared country selection in step. When the
 * address changed (a reload, a shared link, Back or Forward), the
 * selection takes its country; when the selection changed anywhere else,
 * the address takes the new country, with no region or city. On the first
 * render an address place wins over a selection, and a selection fills an
 * empty address. last is null on the first render.
 */
export function geoSync(last: GeoSeen | null, key: string | null, country: string | null): GeoSync {
  const keyCountry = parsePath(key).country ?? null;
  if (keyCountry === country) return null;
  if (last === null ? key !== null : last.key !== key) return { select: keyCountry };
  return { keep: country ? pathKey({ country }) : null };
}
