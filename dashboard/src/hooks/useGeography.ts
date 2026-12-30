// Requests by country for the selected agent and range, from the server's
// summaries (getGeographyCountries). Nothing here looks an address up: the
// server placed each request when it was ingested (#232). A change of agent
// or range aborts the read in flight and clears the old rows.
//
// The summary operations take no filter parameters, so the dashboard's
// filters (hide internal traffic, user filters) don't narrow these counts,
// as for the overview and traffic sections (T17.2).
import { useMemo } from 'react';
import type { SummaryRange } from '@/hooks/useSummaries';
import { useRangedRead, type RangedState } from '@/hooks/useRangedRead';
import {
  fetchGeography,
  geographySummary,
  GEOGRAPHY_TOP,
  type GeographyCountries,
  type GeographyFetcher,
  type GeographySummary,
} from '@/utils/geography';

export interface UseGeographyOptions {
  agentId?: string | null;
  range: SummaryRange;
  signal?: AbortSignal;
  refreshMs?: number;
  fetcher?: GeographyFetcher;
  /** False reads nothing, for a user without geography:read. */
  enabled?: boolean;
}

export interface GeographyState extends Omit<RangedState<GeographyCountries>, 'data'> {
  data: GeographySummary | null;
}

export function useGeography({ agentId, range, signal, refreshMs, fetcher = fetchGeography, enabled = true }: UseGeographyOptions): GeographyState {
  const read = useRangedRead({ agentId, range, top: GEOGRAPHY_TOP, fetcher, signal, refreshMs, enabled });
  const data = useMemo(() => (read.data ? geographySummary(read.data) : null), [read.data]);
  return { data, loading: read.loading, error: read.error, reload: read.reload };
}
