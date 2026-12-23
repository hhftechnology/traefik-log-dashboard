import { useCallback, useRef, useState } from 'react';
import { useMountEffect } from './useMountEffect';

export interface ApiResource<T> {
  data: T | null;
  error: unknown;
  loading: boolean;
  reload: () => Promise<void>;
  /** Replace the data after a change the caller already made on the server. */
  setData: (data: T) => void;
}

/**
 * Reads one v1 resource when the component mounts, and again on reload().
 * Aborts on unmount, so a page left mid-request never writes stale data.
 */
export function useApiResource<T>(load: (signal: AbortSignal) => Promise<T>): ApiResource<T> {
  const [data, setData] = useState<T | null>(null);
  const [error, setError] = useState<unknown>(null);
  const [loading, setLoading] = useState(true);
  const controller = useRef<AbortController | null>(null);
  const loadRef = useRef(load);

  const reload = useCallback(async () => {
    controller.current?.abort();
    const current = new AbortController();
    controller.current = current;
    setLoading(true);
    try {
      const next = await loadRef.current(current.signal);
      if (current.signal.aborted) return;
      setData(next);
      setError(null);
    } catch (err) {
      if (current.signal.aborted) return;
      setError(err);
    } finally {
      if (!current.signal.aborted) setLoading(false);
    }
  }, []);

  useMountEffect(() => {
    void reload();
    return () => controller.current?.abort();
  });

  return { data, error, loading, reload, setData };
}
