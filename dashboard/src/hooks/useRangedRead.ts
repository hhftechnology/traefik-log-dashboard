// One server read for an agent and a time range, kept current the way the
// overview and traffic summaries are (useSummaries): a change of agent or
// range aborts the read in flight and clears the old answer, so a card never
// shows one range's numbers under another's label (#187); a preset range is
// read again on an interval, a custom range once. The clients and geography
// sections read through it.
import { useCallback, useEffect, useRef, useState } from 'react'; // eslint-disable-line no-restricted-syntax
import { rangeKey, resolveRange, type SummaryRange } from '@/hooks/useSummaries';

export interface RangedQuery {
  /** Omitted means every agent the session may read; the server decides. */
  agentIds?: string[];
  from: string;
  to: string;
  top: number;
}

export type RangedFetcher<T> = (query: RangedQuery, signal: AbortSignal) => Promise<T>;

export interface RangedReadOptions<T> {
  agentId?: string | null;
  range: SummaryRange;
  top: number;
  fetcher: RangedFetcher<T>;
  /** Aborts the reads too, for a caller that owns a wider lifetime. */
  signal?: AbortSignal;
  /** How often a preset range is read again; 0 turns it off. */
  refreshMs?: number;
  /** False reads nothing and reports nothing loading. */
  enabled?: boolean;
  /** More of what the read asks, such as a place: a change reads again and clears the old answer. */
  extraKey?: string;
}

export interface RangedState<T> {
  data: T | null;
  loading: boolean;
  error: unknown;
  reload: () => void;
}

export function useRangedRead<T>({
  agentId,
  range,
  top,
  fetcher,
  signal,
  refreshMs = 30_000,
  enabled = true,
  extraKey = '',
}: RangedReadOptions<T>): RangedState<T> {
  const [data, setData] = useState<T | null>(null);
  const [error, setError] = useState<unknown>(null);
  const [loading, setLoading] = useState(enabled);
  const [tick, setTick] = useState(0);
  const key = `${agentId ?? '*'}|${rangeKey(range)}|${top}|${extraKey}`;
  const lastKey = useRef<string | null>(null);
  const rangeRef = useRef(range);
  rangeRef.current = range;

  // eslint-disable-next-line no-restricted-syntax -- reads again when the agent, range or refresh tick changes, and aborts the read it replaces
  useEffect(() => {
    if (lastKey.current !== key) {
      // A new agent or range: never show the old answer under the new label.
      lastKey.current = key;
      setData(null);
      setError(null);
    }
    if (!enabled) {
      setLoading(false);
      return;
    }
    const current = new AbortController();
    const onOuterAbort = () => current.abort();
    signal?.addEventListener('abort', onOuterAbort);
    if (signal?.aborted) current.abort();
    setLoading(true);

    const { from, to } = resolveRange(rangeRef.current);
    fetcher({ agentIds: agentId ? [agentId] : undefined, from, to, top }, current.signal).then(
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
  }, [key, tick, fetcher, agentId, top, signal, enabled]);

  const live = enabled && range.kind === 'preset' && refreshMs > 0;
  // eslint-disable-next-line no-restricted-syntax -- a preset range moves with the clock, so it is read again on an interval
  useEffect(() => {
    if (!live) return;
    const timer = setInterval(() => setTick((n) => n + 1), refreshMs);
    return () => clearInterval(timer);
  }, [live, refreshMs, key]);

  const reload = useCallback(() => setTick((n) => n + 1), []);

  return { data, loading, error, reload };
}
