// Countries placed for the geography map. The server counts requests by
// country only (T14.4), so each country sits at its Natural Earth label
// point. Private, unknown and "other" requests have no place: they are never
// given coordinates and appear only in the table. A code with no label point
// stays off the map too and is named under it.
import type { Feature, FeatureCollection, Point } from 'geojson';
import { COUNTRY_POINTS } from './country-points';

export interface CountryCount {
  /** ISO 3166-1 alpha-2 code. */
  code: string;
  requests: number;
}

export interface PlacedCountry extends CountryCount {
  lng: number;
  lat: number;
}

export interface CountryProperties {
  code: string;
  requests: number;
}

let points: Map<string, [number, number]> | null = null;

/** A country's label point as [longitude, latitude], or null. */
export function countryPoint(code: string): [number, number] | null {
  if (!points) {
    points = new Map();
    for (const item of COUNTRY_POINTS.split(';')) {
      const [c, xy] = item.split(':');
      const [x, y] = xy.split(',').map(Number);
      points.set(c, [x, y]);
    }
  }
  return points.get(code.toUpperCase()) ?? null;
}

/** Splits the countries into those with a label point and those without. Countries with no requests are left out. */
export function placeCountries(countries: readonly CountryCount[]): { placed: PlacedCountry[]; unplaced: CountryCount[] } {
  const placed: PlacedCountry[] = [];
  const unplaced: CountryCount[] = [];
  for (const c of countries) {
    if (!(c.requests > 0)) continue;
    const at = countryPoint(c.code);
    if (at) placed.push({ code: c.code.toUpperCase(), requests: c.requests, lng: at[0], lat: at[1] });
    else unplaced.push(c);
  }
  return { placed, unplaced };
}

/** One GeoJSON point per placed country; the feature id is stable per code. */
export function toFeatureCollection(placed: readonly PlacedCountry[]): FeatureCollection<Point, CountryProperties> {
  return {
    type: 'FeatureCollection',
    features: placed.map(
      (c): Feature<Point, CountryProperties> => ({
        type: 'Feature',
        id: featureId(c.code),
        geometry: { type: 'Point', coordinates: [c.lng, c.lat] },
        properties: { code: c.code, requests: c.requests },
      }),
    ),
  };
}

/** A numeric id from the two letters, as MapLibre wants for feature state. */
export function featureId(code: string): number {
  const c = code.toUpperCase();
  return (c.charCodeAt(0) - 64) * 32 + (c.charCodeAt(1) - 64);
}

/** The requests of the given countries, as the table counts them. */
export function sumRequests(codes: readonly string[], countries: readonly CountryCount[]): number {
  const wanted = new Set(codes.map((c) => c.toUpperCase()));
  return countries.reduce((sum, c) => (wanted.has(c.code.toUpperCase()) ? sum + c.requests : sum), 0);
}

/** A point in the 360 x 180 equirectangular box the static map draws in. */
export function equirectangular(lng: number, lat: number): [number, number] {
  return [lng + 180, 90 - lat];
}

/** A marker radius that grows with the square root of the share of the largest count. */
export function markerRadius(requests: number, max: number, min = 1.5, maxRadius = 7): number {
  if (!(max > 0) || !(requests > 0)) return min;
  return min + (maxRadius - min) * Math.sqrt(Math.min(requests, max) / max);
}
