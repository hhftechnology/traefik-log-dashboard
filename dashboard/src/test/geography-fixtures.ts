// Country and client answers for the component tests, with the numbers of
// the T14.4 server fixture api/fixtures/getGeographyCountries/
// aggregate-two-agents.json (the unit test geography.test.ts reads that file
// itself; the browser tests cannot reach files outside the package).
import type { ClientMetrics } from '@/utils/client-metrics';
import { geographySummary, type GeographyCountries, type GeographySummary } from '@/utils/geography';

const interval = { from: '2026-01-02T10:00:00.000Z', to: '2026-01-02T10:05:00.000Z', complete: true, granularity: 'minute' as const };

export function countriesAnswer(over: Partial<GeographyCountries> = {}): GeographyCountries {
  return {
    interval,
    items: [
      { countryCode: 'DE', requests: 6 },
      { countryCode: 'FR', requests: 3 },
      { countryCode: 'GB', requests: 2 },
      { countryCode: 'US', requests: 1 },
    ],
    otherRequests: 0,
    totals: { requests: 23, privateRequests: 6, unknownRequests: 5 },
    locations: [],
    ...over,
  };
}

export function geographyData(over: Partial<GeographyCountries> = {}): GeographySummary {
  return geographySummary(countriesAnswer(over));
}

export const missingGeography: GeographySummary = geographySummary(
  countriesAnswer({
    interval: { ...interval, complete: false },
    items: [],
    otherRequests: null,
    totals: { requests: null, privateRequests: null, unknownRequests: null },
  }),
);

export function clientMetrics(over: Partial<ClientMetrics> = {}): ClientMetrics {
  return {
    interval,
    totals: { requests: 23, uniqueClients: null },
    top: {
      clientIps: { items: [], otherRequests: 23 },
      userAgents: {
        items: [
          { key: 'Chrome', requests: 12 },
          { key: 'curl', requests: 7 },
          { key: 'Firefox', requests: 4 },
        ],
        otherRequests: 0,
      },
      countries: {
        items: [
          { key: 'DE', requests: 6 },
          { key: 'private', requests: 6 },
          { key: 'unknown', requests: 5 },
          { key: 'FR', requests: 3 },
          { key: 'GB', requests: 2 },
          { key: 'US', requests: 1 },
        ],
        otherRequests: 0,
      },
    },
    ...over,
  };
}
