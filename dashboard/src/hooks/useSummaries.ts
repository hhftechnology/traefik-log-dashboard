// Reads the overview and traffic summaries the server keeps for a time range
// (v1 getOverview and getTrafficMetrics). Totals come from stored summaries,
// so they stay right past the browser's row limit and after log rotation
// (#188, #223); nothing here counts records in the browser.
//
// A change of agent or range aborts the request in flight and clears the
// old answer, so a card never shows one range's numbers under another's
// label (#187). A preset range ("the last hour") is read again on an
// interval; a custom range is fixed and read once.
import { useCallback, useEffect, useRef, useState } from 'react'; // eslint-disable-line no-restricted-syntax
import { api, type Schemas } from '@/api/client';

export type Overview = Schemas['Overview'];
export type TrafficMetrics = Schemas['TrafficMetrics'];

// Four presets and Custom: a segmented control holds five choices at most.
export const RANGE_PRESETS = ['1h', '24h', '7d', '30d'] as const;
export type RangePreset = (typeof RANGE_PRESETS)[number];

export type SummaryRange =
  | { kind: 'preset'; preset: RangePreset }
  | { kind: 'custom'; from: string; to: string };

export const DEFAULT_RANGE: SummaryRange = { kind: 'preset', preset: '1h' };

const PRESET_MS: Record<RangePreset, number> = {
  '1h': 60 * 60_000,
  '24h': 24 * 60 * 60_000,
  '7d': 7 * 24 * 60 * 60_000,
  '30d': 30 * 24 * 60 * 60_000,
};

/** Entries asked for per top list: the most the API gives, so a card can count distinct values. */
export const SUMMARY_TOP = 100;

export interface SummaryQuery {
  /** Omitted means every agent the session may read; the server decides. */
  agentIds?: string[];
  from: string;
  to: string;
  top: number;
}

export interface SummaryData {
  overview: Overview;
  traffic: TrafficMetrics;
}

export type SummaryFetcher = (query: SummaryQuery, signal: AbortSignal) => Promise<SummaryData>;

/** The from and to a range means at `now`, as ISO 8601 UTC strings. */
export function resolveRange(range: SummaryRange, now: Date = new Date()): { from: string; to: string } {
  if (range.kind === 'custom') return { from: range.from, to: range.to };
  const to = now.getTime();
  return { from: new Date(to - PRESET_MS[range.preset]).toISOString(), to: new Date(to).toISOString() };
}

export function rangeKey(range: SummaryRange): string {
  return range.kind === 'preset' ? range.preset : `${range.from}/${range.to}`;
}

function query(q: SummaryQuery, withTop: boolean): string {
  const params = new URLSearchParams();
  for (const id of q.agentIds ?? []) params.append('agentId', id);
  params.set('from', q.from);
  params.set('to', q.to);
  if (withTop) params.set('top', String(q.top));
  return params.toString();
}

/** Reads both operations from the dashboard server. */
export const fetchSummaries: SummaryFetcher = async (q, signal) => {
  const [overview, traffic] = await Promise.all([
    api<Overview>('GET', `/overview?${query(q, false)}`, undefined, { signal }),
    api<TrafficMetrics>('GET', `/metrics/traffic?${query(q, true)}`, undefined, { signal }),
  ]);
  return { overview, traffic };
};

export interface UseSummariesOptions {
  agentId?: string | null;
  range: SummaryRange;
  /** Aborts the reads too, for a caller that owns a wider lifetime. */
  signal?: AbortSignal;
  /** How often a preset range is read again; 0 turns it off. */
  refreshMs?: number;
  fetcher?: SummaryFetcher;
}

export interface SummaryState {
  data: SummaryData | null;
  loading: boolean;
  error: unknown;
  reload: () => void;
}

export function useSummaries({
  agentId,
  range,
  signal,
  refreshMs = 30_000,
  fetcher = fetchSummaries,
}: UseSummariesOptions): SummaryState {
  const [data, setData] = useState<SummaryData | null>(null);
  const [error, setError] = useState<unknown>(null);
  const [loading, setLoading] = useState(true);
  const controller = useRef<AbortController | null>(null);
  const [tick, setTick] = useState(0);
  const key = `${agentId ?? '*'}|${rangeKey(range)}`;
  const lastKey = useRef<string | null>(null);
  const rangeRef = useRef(range);
  rangeRef.current = range;

  // eslint-disable-next-line no-restricted-syntax -- reads again when the agent, range or refresh tick changes, and aborts the read it replaces
  useEffect(() => {
    controller.current?.abort();
    const current = new AbortController();
    controller.current = current;
    const onOuterAbort = () => current.abort();
    signal?.addEventListener('abort', onOuterAbort);
    if (signal?.aborted) current.abort();

    if (lastKey.current !== key) {
      // A new agent or range: never show the old answer under the new label.
      lastKey.current = key;
      setData(null);
      setError(null);
    }
    setLoading(true);

    const { from, to } = resolveRange(rangeRef.current);
    fetcher({ agentIds: agentId ? [agentId] : undefined, from, to, top: SUMMARY_TOP }, current.signal).then(
      (next) => {
        if (current.signal.aborted) return;
        setData(next);
        setError(null);
        setLoading(false);
      },
      (err: unknown) => {
        if (current.signal.aborted) return;
        setError(err);
        setLoading(false);
      },
    );

    return () => {
      current.abort();
      signal?.removeEventListener('abort', onOuterAbort);
    };
  }, [key, tick, fetcher, agentId, signal]);

  const live = range.kind === 'preset' && refreshMs > 0;
  // eslint-disable-next-line no-restricted-syntax -- a preset range moves with the clock, so it is read again on an interval
  useEffect(() => {
    if (!live) return;
    const timer = setInterval(() => setTick((n) => n + 1), refreshMs);
    return () => clearInterval(timer);
  }, [live, refreshMs, key]);

  const reload = useCallback(() => setTick((n) => n + 1), []);

  return { data, loading, error, reload };
}

/** What the overview and traffic sections take from the dashboard. */
export interface SummarySectionProps {
  summary: SummaryState;
  range: SummaryRange;
  onRangeChange: (range: SummaryRange) => void;
  /** Rows a ranking shows before "Other" (runtime config trafficTopItemsLimit). */
  topItemsLimit: number;
}
