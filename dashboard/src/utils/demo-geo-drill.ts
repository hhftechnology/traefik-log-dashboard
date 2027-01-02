// Made-up drill-down answers for the public demo page (T27.8): regions and
// cities of a few countries, the services and routers each place reached,
// and where a service or router is reached from. They have the contract's
// shape and are built from the demo's country answer and traffic rankings,
// so every level adds up to the level above, as the server's answers do.
// Countries with no made-up regions count their requests as "not known".
import { fetchDemoGeography } from '@/utils/demo-geography';
import { fetchDemoSummaries } from '@/utils/demo-summaries';
import type { RangedFetcher, RangedQuery } from '@/hooks/useRangedRead';
import type { GeoDrillFetchers } from '@/hooks/useGeoDrill';
import type { GeoBy, GeoLevel, GeographyBreakdown, GeographyPlaces, GeographySpread, GeoPath, GeoPlaceCount } from '@/utils/geo-drill';

/** [city, latitude, longitude, share of the region]. */
type DemoCity = [string, number, number, number];
/** [region code, name, share of the country, cities]. */
type DemoRegion = [string, string, number, DemoCity[]];

const NOT_KNOWN_SHARE = 0.08;

const REGIONS: Record<string, DemoRegion[]> = {
  US: [
    ['CA', 'California', 0.38, [['San Francisco', 37.77, -122.42, 0.55], ['Los Angeles', 34.05, -118.24, 0.45]]],
    ['NY', 'New York', 0.27, [['New York', 40.71, -74.01, 1]]],
    ['TX', 'Texas', 0.19, [['Austin', 30.27, -97.74, 0.6], ['Dallas', 32.78, -96.8, 0.4]]],
    ['WA', 'Washington', 0.16, [['Seattle', 47.61, -122.33, 1]]],
  ],
  DE: [
    ['BY', 'Bavaria', 0.41, [['Munich', 48.14, 11.58, 0.7], ['Nuremberg', 49.45, 11.08, 0.3]]],
    ['BE', 'Berlin', 0.34, [['Berlin', 52.52, 13.4, 1]]],
    ['HE', 'Hesse', 0.25, [['Frankfurt am Main', 50.11, 8.68, 1]]],
  ],
  GB: [
    ['ENG', 'England', 0.82, [['London', 51.51, -0.13, 0.7], ['Manchester', 53.48, -2.24, 0.3]]],
    ['SCT', 'Scotland', 0.18, [['Edinburgh', 55.95, -3.19, 1]]],
  ],
};

const COLLECTION = { approximate: false, collectedSince: '2026-01-01T00:00:00.000Z' };

/** A stable small number from a text, so each place leans on other services. */
function lean(text: string): number {
  let h = 0;
  for (let i = 0; i < text.length; i++) h = (h * 31 + text.charCodeAt(i)) >>> 0;
  return h;
}

interface DemoPlace extends GeoPlaceCount {
  key: string;
}

/** Every made-up place at a level, with its requests, for the demo's range. */
async function demoPlaces(q: RangedQuery, signal: AbortSignal) {
  const geo = await fetchDemoGeography({ from: q.from, to: q.to, top: 1000 }, signal);
  const countries: DemoPlace[] = geo.items.map((c) => ({
    key: c.countryCode,
    countryCode: c.countryCode,
    regionCode: null,
    region: null,
    city: null,
    latitude: null,
    longitude: null,
    requests: c.requests,
  }));
  const regions: DemoPlace[] = [];
  const cities: DemoPlace[] = [];
  for (const c of countries) {
    const known = Math.floor(c.requests * (1 - NOT_KNOWN_SHARE));
    for (const [code, name, share, list] of REGIONS[c.countryCode] ?? []) {
      const requests = Math.floor(known * share);
      regions.push({ ...c, key: `${c.countryCode}/${code}`, regionCode: code, region: name, requests });
      const cityKnown = Math.floor(requests * (1 - NOT_KNOWN_SHARE));
      for (const [city, lat, lng, s] of list) {
        cities.push({ ...c, key: `${c.countryCode}/${code}/${city}`, regionCode: code, region: name, city, latitude: lat, longitude: lng, requests: Math.floor(cityKnown * s) });
      }
    }
  }
  return { geo, countries, regions, cities };
}

const strip = (p: DemoPlace): GeoPlaceCount => ({
  countryCode: p.countryCode,
  regionCode: p.regionCode,
  region: p.region,
  city: p.city,
  latitude: p.latitude,
  longitude: p.longitude,
  requests: p.requests,
});
const sum = (list: { requests: number }[]) => list.reduce((a, p) => a + p.requests, 0);

function within(list: DemoPlace[], path: GeoPath): DemoPlace[] {
  return list.filter((p) => (!path.country || p.countryCode === path.country) && (!path.region || p.regionCode === path.region) && (!path.city || p.city === path.city));
}

function placesAnswer(interval: GeographyPlaces['interval'], level: GeoLevel, path: GeoPath, all: DemoPlace[], parentTotal: number, top: number): GeographyPlaces {
  const sorted = [...all].sort((a, b) => b.requests - a.requests);
  const items = sorted.slice(0, top);
  return {
    interval,
    level,
    countryCode: path.country ?? null,
    regionCode: level === 'city' ? (path.region ?? null) : null,
    totals: { requests: parentTotal },
    items: items.map(strip),
    privateRequests: 0,
    unknownRequests: 0,
    notKnownRequests: parentTotal - sum(all),
    notCollectedRequests: 0,
    otherRequests: sum(sorted.slice(top)),
    collection: COLLECTION,
  };
}

/** The services or routers a number of requests went to, leaning by place. */
async function demoNames(q: RangedQuery, by: GeoBy, signal: AbortSignal) {
  const { traffic } = await fetchDemoSummaries({ from: q.from, to: q.to, top: 1000 }, signal);
  return (by === 'service' ? traffic.top.services : traffic.top.routers).items.map((i) => ({ name: i.key, weight: i.requests }));
}

function splitBy(total: number, names: { name: string; weight: number }[], place: string): { name: string; requests: number }[] {
  const h = lean(place);
  const weights = names.map((n, i) => n.weight * (1 + ((h + i * 7) % 5) / 2));
  const all = weights.reduce((a, w) => a + w, 0) || 1;
  const out = names.map((n, i) => ({ name: n.name, requests: Math.floor((total * weights[i]) / all) }));
  // What rounding left over goes to the largest, so the rows add up.
  const rest = total - sum(out);
  if (out.length > 0) out[0].requests += rest;
  return out.filter((r) => r.requests > 0).sort((a, b) => b.requests - a.requests);
}

function placeRequests(path: GeoPath, d: Awaited<ReturnType<typeof demoPlaces>>): number {
  if (path.city) return within(d.cities, path)[0]?.requests ?? 0;
  if (path.region) return within(d.regions, path)[0]?.requests ?? 0;
  return within(d.countries, path)[0]?.requests ?? 0;
}

/**
 * One place that is split among services or routers: a city, or what a
 * region or country holds beyond its children (its not-known requests).
 * Splitting only these and adding them up makes every parent the sum of
 * its children, at every level, for every service and router.
 */
interface DemoLeaf {
  country: string;
  region: string | null;
  city: string | null;
  requests: number;
}

function demoLeaves(d: Awaited<ReturnType<typeof demoPlaces>>): DemoLeaf[] {
  const leaves: DemoLeaf[] = [];
  for (const c of d.countries) {
    const regions = within(d.regions, { country: c.countryCode });
    leaves.push({ country: c.countryCode, region: null, city: null, requests: c.requests - sum(regions) });
    for (const r of regions) {
      const cities = within(d.cities, { country: c.countryCode, region: r.regionCode ?? undefined });
      leaves.push({ country: c.countryCode, region: r.regionCode, city: null, requests: r.requests - sum(cities) });
      for (const ci of cities) leaves.push({ country: c.countryCode, region: r.regionCode, city: ci.city, requests: ci.requests });
    }
  }
  return leaves.filter((l) => l.requests > 0);
}

/** Each leaf's requests by service or router, from one split per leaf. */
function allocate(leaves: DemoLeaf[], names: { name: string; weight: number }[]): (DemoLeaf & { byName: Map<string, number> })[] {
  return leaves.map((l) => ({
    ...l,
    byName: new Map(splitBy(l.requests, names, `${l.country}/${l.region ?? '-'}/${l.city ?? '-'}`).map((r) => [r.name, r.requests])),
  }));
}

const inPath = (l: DemoLeaf, path: GeoPath) =>
  (!path.country || l.country === path.country) && (!path.region || l.region === path.region) && (!path.city || l.city === path.city);

export const demoDrillFetchers: GeoDrillFetchers = {
  places: (path: GeoPath): RangedFetcher<GeographyPlaces> => async (q, signal) => {
    const d = await demoPlaces(q, signal);
    const interval = d.geo.interval;
    if (path.country && path.region) {
      return placesAnswer(interval, 'city', path, within(d.cities, { country: path.country, region: path.region }), placeRequests({ country: path.country, region: path.region }, d), q.top);
    }
    if (path.country) return placesAnswer(interval, 'region', path, within(d.regions, { country: path.country }), placeRequests({ country: path.country }, d), q.top);
    return placesAnswer(interval, 'country', {}, d.countries, d.geo.totals.requests ?? 0, q.top);
  },
  services: (path: GeoPath, by: GeoBy): RangedFetcher<GeographyBreakdown> => async (q, signal) => {
    const [d, names] = await Promise.all([demoPlaces(q, signal), demoNames(q, by, signal)]);
    const sums = new Map<string, number>();
    for (const l of allocate(demoLeaves(d).filter((l) => inPath(l, path)), names)) {
      for (const [name, n] of l.byName) sums.set(name, (sums.get(name) ?? 0) + n);
    }
    const all = [...sums].map(([name, requests]) => ({ name, requests })).sort((a, b) => b.requests - a.requests || a.name.localeCompare(b.name));
    return {
      interval: d.geo.interval,
      by,
      place: { countryCode: path.country ?? '', regionCode: path.region ?? null, city: path.city ?? null },
      totals: { requests: sum(all) },
      items: all.slice(0, q.top),
      otherRequests: sum(all.slice(q.top)),
      collection: COLLECTION,
    };
  },
};

/** Where a made-up service or router is reached from, at a level. */
export function demoSpreadFetcher(by: GeoBy, name: string, level: GeoLevel, country?: string): RangedFetcher<GeographySpread> {
  return async (q, signal) => {
    const [d, names] = await Promise.all([demoPlaces(q, signal), demoNames(q, by, signal)]);
    const narrow = level !== 'country' && country ? country : undefined;
    const leaves = allocate(demoLeaves(d).filter((l) => !narrow || l.country === narrow), names)
      .map((l) => ({ ...l, requests: l.byName.get(name) ?? 0 }))
      .filter((l) => l.requests > 0);
    const placed = sum(leaves);
    // A row per country, region or city; leaves without that level are not known.
    const rows = new Map<string, DemoPlace>();
    let notKnown = 0;
    for (const l of leaves) {
      const region = level === 'country' ? null : l.region;
      const city = level === 'city' ? l.city : null;
      if ((level !== 'country' && !region) || (level === 'city' && !city)) {
        notKnown += l.requests;
        continue;
      }
      const key = [l.country, region, city].join('/');
      const place = (level === 'country' ? d.countries : level === 'region' ? d.regions : d.cities).find(
        (p) => p.countryCode === l.country && (level === 'country' || p.regionCode === region) && (level !== 'city' || p.city === city),
      );
      const row = rows.get(key) ?? { ...(place as DemoPlace), requests: 0 };
      row.requests += l.requests;
      rows.set(key, row);
    }
    const counted = [...rows.values()].sort((a, b) => b.requests - a.requests);
    const share = (d.geo.totals.privateRequests ?? 0) / Math.max(1, d.geo.totals.requests ?? 1);
    const privateRequests = narrow ? 0 : Math.floor(placed * share);
    return {
      interval: d.geo.interval,
      subject: { by, name },
      level,
      countryCode: narrow ?? null,
      totals: { requests: placed + privateRequests },
      items: counted.slice(0, q.top).map(strip),
      privateRequests,
      unknownRequests: 0,
      notKnownRequests: notKnown,
      otherRequests: sum(counted.slice(q.top)),
      collection: COLLECTION,
    };
  };
}
