// Made-up country and client answers for the public demo page, which has no
// session and so no server summaries. They have the contract's shape and
// are built from the same range as the demo's overview and traffic
// summaries (demo-summaries.ts), so the demo's totals agree across sections.
import { fetchDemoSummaries } from '@/utils/demo-summaries';
import type { ClientMetrics, ClientMetricsFetcher } from '@/utils/client-metrics';
import type { GeographyCountries, GeographyFetcher } from '@/utils/geography';
import type { GeographyStatus, GeoStatusLoader } from '@/hooks/useGeoLocation';

const COUNTRIES: [string, number][] = [
  ['US', 0.31],
  ['DE', 0.17],
  ['GB', 0.11],
  ['FR', 0.08],
  ['IN', 0.07],
  ['JP', 0.05],
  ['BR', 0.04],
  ['CA', 0.03],
  ['NL', 0.02],
  ['AU', 0.02],
];
const PRIVATE_SHARE = 0.06;
const AGENTS: [string, number][] = [
  ['Chrome', 0.46],
  ['Firefox', 0.14],
  ['Safari', 0.13],
  ['curl', 0.09],
  ['Edge', 0.07],
  ['Googlebot', 0.05],
  ['Go-http-client', 0.03],
];

function share(total: number, parts: [string, number][]): { key: string; requests: number }[] {
  return parts.map(([key, s]) => ({ key, requests: Math.floor(total * s) })).filter((p) => p.requests > 0);
}

async function demoTotal(from: string, to: string, signal: AbortSignal) {
  const { traffic } = await fetchDemoSummaries({ from, to, top: 100 }, signal);
  return { total: traffic.totals.requests ?? 0, interval: traffic.interval };
}

export const fetchDemoGeography: GeographyFetcher = async ({ from, to, top }, signal) => {
  const { total, interval } = await demoTotal(from, to, signal);
  const all = share(total, COUNTRIES).map((c) => ({ countryCode: c.key, requests: c.requests }));
  const items = all.slice(0, top);
  const otherRequests = all.slice(top).reduce((sum, c) => sum + c.requests, 0);
  const privateRequests = Math.floor(total * PRIVATE_SHARE);
  const placed = all.reduce((sum, c) => sum + c.requests, 0);
  const answer: GeographyCountries = {
    interval,
    totals: { requests: total, privateRequests, unknownRequests: total - placed - privateRequests },
    items,
    otherRequests,
    locations: [],
  };
  return answer;
};

export const fetchDemoClients: ClientMetricsFetcher = async ({ from, to, top }, signal) => {
  const { total, interval } = await demoTotal(from, to, signal);
  const agents = share(total, AGENTS);
  const agentRest = total - agents.reduce((sum, a) => sum + a.requests, 0);
  const geo = await fetchDemoGeography({ from, to, top }, signal);
  const countries = [
    ...geo.items.map((c) => ({ key: c.countryCode, requests: c.requests })),
    { key: 'private', requests: geo.totals.privateRequests ?? 0 },
    { key: 'unknown', requests: geo.totals.unknownRequests ?? 0 },
  ].sort((a, b) => b.requests - a.requests);
  const answer: ClientMetrics = {
    interval,
    totals: { requests: total, uniqueClients: null },
    top: {
      clientIps: { items: [], otherRequests: total },
      userAgents: { items: agents.slice(0, top), otherRequests: agentRest + agents.slice(top).reduce((s, a) => s + a.requests, 0) },
      countries: { items: countries.slice(0, top), otherRequests: (geo.otherRequests ?? 0) + countries.slice(top).reduce((s, c) => s + c.requests, 0) },
    },
  };
  return answer;
};

export const loadDemoGeoStatus: GeoStatusLoader = async () => {
  const status: GeographyStatus = {
    available: true,
    database: 'Demo location database',
    builtAt: null,
    maxLookupAddresses: 100,
    breakdown: 'off',
    cities: 'off',
    cache: { entries: 0, maxEntries: 10_000, hits: 0, misses: 0 },
  };
  return status;
};
