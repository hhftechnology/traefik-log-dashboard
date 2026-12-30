// Reads the access records behind a figure, newest first, a page at a time
// (v1 listAccessLogs). The interval is fixed when the first page is read: a
// cursor belongs to one interval and set of filters, and a list that moved
// while it is being read would lose the reader's place. Reload moves it on.
import { useCallback, useEffect, useRef, useState } from 'react'; // eslint-disable-line no-restricted-syntax
import { api, type Schemas } from '@/api/client';
import { rangeKey, resolveRange, type SummaryRange } from '@/hooks/useSummaries';
import { FACETS, filtersKey, type AccessLogRecord, type ExploreFilters } from '@/utils/explore';

export type AccessLogPage = Schemas['AccessLogPage'];
export const PAGE_SIZE = 100;

export interface AccessLogQuery {
  agentId: string;
  filters: ExploreFilters;
  from: string;
  to: string;
  limit: number;
  cursor?: string;
}

export type AccessLogFetcher = (query: AccessLogQuery, signal: AbortSignal) => Promise<AccessLogPage>;

export const fetchAccessLogs: AccessLogFetcher = (q, signal) => {
  const params = new URLSearchParams({ from: q.from, to: q.to, limit: String(q.limit) });
  for (const facet of FACETS) {
    const value = q.filters[facet];
    if (value) params.set(facet === 'path' ? 'pathPrefix' : facet, value);
  }
  if (q.cursor) params.set('cursor', q.cursor);
  return api<AccessLogPage>('GET', `/agents/${encodeURIComponent(q.agentId)}/logs/access?${params}`, undefined, { signal });
};

interface State {
  key: string;
  records: AccessLogRecord[];
  nextCursor: string | null;
  interval: { from: string; to: string } | null;
  error: unknown;
  moreError: unknown;
  loadingMore: boolean;
  loaded: boolean;
}

const empty = (key: string): State => ({
  key,
  records: [],
  nextCursor: null,
  interval: null,
  error: null,
  moreError: null,
  loadingMore: false,
  loaded: false,
});

export interface AccessLogsState extends Omit<State, 'key' | 'loaded' | 'nextCursor'> {
  loading: boolean;
  hasMore: boolean;
  loadMore: () => void;
  reload: () => void;
}

export interface UseAccessLogsOptions {
  agentId: string;
  filters: ExploreFilters;
  range: SummaryRange;
  fetcher?: AccessLogFetcher;
}

export function useAccessLogs({ agentId, filters, range, fetcher = fetchAccessLogs }: UseAccessLogsOptions): AccessLogsState {
  const [tick, setTick] = useState(0);
  const key = `${agentId}|${rangeKey(range)}|${filtersKey(filters)}|${tick}`;
  const [stored, setState] = useState<State>(() => empty(key));
  // Never show one filter's records under another's trail, not even for a frame.
  const state = stored.key === key ? stored : empty(key);
  const controller = useRef<AbortController | null>(null);
  const latest = useRef({ filters, range });
  latest.current = { filters, range };

  // eslint-disable-next-line no-restricted-syntax -- reads the first page again when the agent, range or filters change, and aborts the read it replaces
  useEffect(() => {
    const current = new AbortController();
    controller.current = current;
    const interval = resolveRange(latest.current.range);
    setState({ ...empty(key), interval });
    fetcher({ agentId, filters: latest.current.filters, ...interval, limit: PAGE_SIZE }, current.signal).then(
      (page) => {
        if (current.signal.aborted) return;
        setState({ ...empty(key), interval, records: page.items, nextCursor: page.nextCursor, loaded: true });
      },
      (error: unknown) => {
        if (current.signal.aborted) return;
        setState({ ...empty(key), interval, error, loaded: true });
      },
    );
    return () => current.abort();
  }, [key, agentId, fetcher]);

  const { nextCursor, interval, loadingMore } = state;
  const loadMore = useCallback(() => {
    const signal = controller.current?.signal;
    if (!nextCursor || !interval || loadingMore || !signal) return;
    setState((s) => (s.key === key ? { ...s, loadingMore: true, moreError: null } : s));
    fetcher({ agentId, filters: latest.current.filters, ...interval, limit: PAGE_SIZE, cursor: nextCursor }, signal).then(
      (page) => {
        if (signal.aborted) return;
        setState((s) => (s.key === key ? { ...s, records: [...s.records, ...page.items], nextCursor: page.nextCursor, loadingMore: false } : s));
      },
      (moreError: unknown) => {
        if (signal.aborted) return;
        setState((s) => (s.key === key ? { ...s, loadingMore: false, moreError } : s));
      },
    );
  }, [agentId, fetcher, interval, key, loadingMore, nextCursor]);

  return {
    records: state.records,
    interval: state.interval,
    error: state.error,
    moreError: state.moreError,
    loadingMore: state.loadingMore,
    loading: !state.loaded,
    hasMore: state.nextCursor !== null,
    loadMore,
    reload: useCallback(() => setTick((n) => n + 1), []),
  };
}
