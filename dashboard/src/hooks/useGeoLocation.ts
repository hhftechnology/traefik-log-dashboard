// Why the geography view may show fewer places than expected, worked out
// from what the server reports: the client settings' geography feature, the
// location database's status (GET /geography/status) and the country
// summary for the range. The browser never looks addresses up and never
// retries a lookup on refresh (#232); the status is read once when the
// section opens, and again only when the user asks.
import { api, type Schemas } from '@/api/client';
import { useApiResource } from '@/hooks/useApiResource';
import type { GeographySummary } from '@/utils/geography';

export type GeographyStatus = Schemas['GeographyStatus'];

export type GeoDiagnosticReason =
  | 'feature_off'
  | 'database_missing'
  | 'no_requests'
  | 'all_private_or_unknown';

export interface GeoDiagnostic {
  reason: GeoDiagnosticReason;
  message: string;
  providerHint?: string;
}

export interface GeoDiagnosticInput {
  /** The client settings' features.geography. */
  featureEnabled: boolean;
  /** The location database status; null while unknown. */
  status: GeographyStatus | null;
  /** The country summary for the range; null while unknown. */
  summary: GeographySummary | null;
}

export function deriveGeoDiagnostic({ featureEnabled, status, summary }: GeoDiagnosticInput): GeoDiagnostic | null {
  if (!featureEnabled) {
    return {
      reason: 'feature_off',
      message: 'Country counts are turned off on this server.',
      providerHint: 'They need GeoIP lookups on and a local location database file (DASHBOARD_GEOIP_LOCAL_DB_PATH).',
    };
  }
  if (status && !status.available) {
    return {
      reason: 'database_missing',
      message: 'No location database is loaded, so public addresses count as unknown.',
      providerHint: 'Check the GeoIP status in the server log; requests counted meanwhile keep no country.',
    };
  }
  if (!summary || summary.total === null) return null;
  if (summary.total === 0) {
    return { reason: 'no_requests', message: 'No requests in this range.' };
  }
  const placed = summary.countries.reduce((sum, c) => sum + c.requests, 0) + (summary.otherCountries ?? 0);
  if (placed === 0) {
    return {
      reason: 'all_private_or_unknown',
      message: 'Every request in this range came from a private address or one with no known country.',
    };
  }
  return null;
}

export type GeoStatusLoader = (signal: AbortSignal) => Promise<GeographyStatus>;

export const loadGeoStatus: GeoStatusLoader = (signal) => api<GeographyStatus>('GET', '/geography/status', undefined, { signal });

/** The location database status, read once per mount; null when not read. */
export function useGeoStatus(load: GeoStatusLoader = loadGeoStatus, enabled = true) {
  return useApiResource<GeographyStatus | null>((signal) => (enabled ? load(signal) : Promise.resolve(null)));
}
