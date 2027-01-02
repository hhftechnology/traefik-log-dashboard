// The dashboard's view state as URL search parameters: the open tab, the time
// range and the drill-down trail. Keeping it in the URL means Back undoes the
// last step, a reload keeps the view and a copied link opens the same one.
//
// Everything read from the URL is checked against what the API accepts
// (listAccessLogs in api/openapi.yaml); a value that isn't valid is dropped.
import type { Schemas } from '@/api/client';
import { DEFAULT_RANGE, RANGE_PRESETS, type RangePreset, type SummaryRange } from '@/hooks/useSummaries';

export type AccessLogRecord = Schemas['AccessLogRecord'];

export const DASHBOARD_TABS = ['overview', 'traffic', 'clients', 'geography', 'system', 'logs'] as const;
export type DashboardTab = (typeof DASHBOARD_TABS)[number];

/** What requests can be narrowed by, in the order the trail shows them. */
export const FACETS = ['service', 'router', 'host', 'path', 'status', 'method'] as const;
export type Facet = (typeof FACETS)[number];
export type ExploreFilters = Partial<Record<Facet, string>>;

export const FACET_LABEL: Record<Facet, string> = {
  service: 'Service',
  router: 'Router',
  host: 'Host',
  // The API matches a path by prefix only, so the label says so.
  path: 'Path starts with',
  status: 'Status',
  method: 'Method',
};

/** What the server's summaries call a record with no value; it can't be filtered by. */
export const NOT_AVAILABLE = 'not_available';
const METHODS = ['GET', 'HEAD', 'POST', 'PUT', 'PATCH', 'DELETE', 'OPTIONS'];
const MAX_LENGTH: Record<Facet, number> = { service: 256, router: 256, host: 253, path: 2048, status: 3, method: 7 };

/** Whether the API accepts this value as a filter. */
export function isFilterable(facet: Facet, value: string | null | undefined): value is string {
  if (!value || value === NOT_AVAILABLE || value.length > MAX_LENGTH[facet]) return false;
  if (facet === 'path') return value.startsWith('/');
  if (facet === 'status') return /^[1-5]([0-9]{2}|xx)$/.test(value);
  if (facet === 'method') return METHODS.includes(value);
  return true;
}

export interface DashboardSearch extends Partial<Record<Exclude<Facet, 'status'>, string>> {
  tab?: DashboardTab;
  range?: RangePreset;
  from?: string;
  to?: string;
  /** Present while the request explorer is open. */
  explore?: true;
  /** A code is kept as a number, so the URL reads status=404 without quotes. */
  status?: string | number;
  /** The geography drill-down's place, as DE/BY/Munich (T27.7). */
  geo?: string;
  /** Where a service or router is reached from: service:web@docker or router:web (T27.7). */
  reach?: string;
}

/** service:<name> or router:<name>, as the reach parameter holds it. */
const REACH = /^(service|router):[^\s].*$/;

/** A drill-down place key, or null when it is not one: DE, DE/BY or DE/BY/City. */
function geoKey(raw: string): string | null {
  const [country, region, city, ...rest] = raw.split('/');
  if (rest.length > 0 || !/^[A-Z]{2}$/.test(country ?? '')) return null;
  if (region === undefined) return country;
  if (!/^[A-Z0-9]{1,3}$/.test(region)) return country;
  // The city part is encoded (pathKey), so a "/" in its name stays inside it.
  let name: string | null = null;
  try {
    name = city ? decodeURIComponent(city) : null;
  } catch {
    name = null;
  }
  if (!name || name.length > 256) return `${country}/${region}`;
  return `${country}/${region}/${city}`;
}

const isTime = (value: unknown): value is string => typeof value === 'string' && !Number.isNaN(Date.parse(value));

/** Reads the search parameters, dropping anything that isn't valid. */
export function parseDashboardSearch(raw: Record<string, unknown>): DashboardSearch {
  const search: DashboardSearch = {};
  if (raw.tab !== 'overview' && DASHBOARD_TABS.includes(raw.tab as DashboardTab)) search.tab = raw.tab as DashboardTab;
  if (isTime(raw.from) && isTime(raw.to) && Date.parse(raw.from) < Date.parse(raw.to)) {
    search.from = raw.from;
    search.to = raw.to;
  } else if (RANGE_PRESETS.includes(raw.range as RangePreset)) {
    search.range = raw.range as RangePreset;
  }
  if (typeof raw.geo === 'string') {
    const key = geoKey(raw.geo);
    if (key) search.geo = key;
  }
  // The name is held to the API's 256 characters, apart from its prefix.
  if (typeof raw.reach === 'string' && REACH.test(raw.reach) && raw.reach.slice(raw.reach.indexOf(':') + 1).length <= 256) {
    search.reach = raw.reach;
  }
  if (raw.explore === true || raw.explore === 'true') {
    search.explore = true;
    for (const facet of FACETS) {
      const value = typeof raw[facet] === 'number' ? String(raw[facet]) : raw[facet];
      if (typeof value !== 'string' || !isFilterable(facet, value)) continue;
      if (facet === 'status') search.status = /^\d+$/.test(value) ? Number(value) : value;
      else search[facet] = value;
    }
  }
  return search;
}

export function searchFilters(search: DashboardSearch): ExploreFilters {
  const filters: ExploreFilters = {};
  for (const facet of FACETS) {
    if (search[facet] !== undefined) filters[facet] = String(search[facet]);
  }
  return filters;
}

export function searchRange(search: DashboardSearch): SummaryRange {
  if (search.from && search.to) return { kind: 'custom', from: search.from, to: search.to };
  return search.range ? { kind: 'preset', preset: search.range } : DEFAULT_RANGE;
}

export function withRange(search: DashboardSearch, range: SummaryRange): DashboardSearch {
  const next = range.kind === 'custom' ? { range: undefined, from: range.from, to: range.to } : { range: range.preset, from: undefined, to: undefined };
  return parseDashboardSearch({ ...search, ...next });
}

/** The search with the explorer open on these filters, or closed for null. */
export function withExplore(search: DashboardSearch, filters: ExploreFilters | null): DashboardSearch {
  const { tab, range, from, to, geo, reach } = search;
  return parseDashboardSearch({ tab, range, from, to, geo, reach, ...(filters ? { explore: true, ...filters } : null) });
}

export function filtersKey(filters: ExploreFilters): string {
  return JSON.stringify(FACETS.map((facet) => filters[facet] ?? null));
}

/** A record's value for a facet, as text; null when the record has none. */
export function facetValue(record: AccessLogRecord, facet: Facet): string | null {
  const value = record[facet];
  return value === null ? null : String(value);
}

export interface FacetCount {
  value: string;
  count: number;
}

/** The values of a facet among these records, most frequent first. */
export function countFacet(records: AccessLogRecord[], facet: Facet): FacetCount[] {
  const counts = new Map<string, number>();
  for (const record of records) {
    const value = facetValue(record, facet);
    if (value !== null) counts.set(value, (counts.get(value) ?? 0) + 1);
  }
  return [...counts]
    .map(([value, count]) => ({ value, count }))
    .sort((a, b) => b.count - a.count || a.value.localeCompare(b.value));
}

export interface RecordStats {
  /** Share of records answered 4xx or 5xx, 0 to 100; null when none has a status. */
  errorShare: number | null;
  medianMs: number | null;
  p95Ms: number | null;
}

/** Nearest-rank percentile of sorted numbers. */
function percentile(sorted: number[], p: number): number | null {
  return sorted.length === 0 ? null : sorted[Math.max(0, Math.ceil((p / 100) * sorted.length) - 1)];
}

/** Figures for the records loaded so far; never presented as range totals. */
export function recordStats(records: AccessLogRecord[]): RecordStats {
  const statuses = records.flatMap((r) => (r.status === null ? [] : [r.status]));
  const durations = records.flatMap((r) => (r.durationMs === null ? [] : [r.durationMs])).sort((a, b) => a - b);
  return {
    errorShare: statuses.length === 0 ? null : (statuses.filter((s) => s >= 400).length / statuses.length) * 100,
    medianMs: percentile(durations, 50),
    p95Ms: percentile(durations, 95),
  };
}
