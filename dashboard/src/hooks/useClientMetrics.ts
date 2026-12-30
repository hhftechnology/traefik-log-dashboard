// Client rankings for the selected agent and range from the server's
// summaries (getClientMetrics): requests, user agents and countries. A change
// of agent or range aborts the read in flight and clears the old answer.
import type { SummaryRange } from '@/hooks/useSummaries';
import { SUMMARY_TOP } from '@/hooks/useSummaries';
import { useRangedRead, type RangedState } from '@/hooks/useRangedRead';
import { fetchClientMetrics, type ClientMetrics, type ClientMetricsFetcher } from '@/utils/client-metrics';

export interface UseClientMetricsOptions {
  agentId?: string | null;
  range: SummaryRange;
  signal?: AbortSignal;
  refreshMs?: number;
  fetcher?: ClientMetricsFetcher;
}

export type ClientMetricsState = RangedState<ClientMetrics>;

export function useClientMetrics({ agentId, range, signal, refreshMs, fetcher = fetchClientMetrics }: UseClientMetricsOptions): ClientMetricsState {
  return useRangedRead({ agentId, range, top: SUMMARY_TOP, fetcher, signal, refreshMs });
}
