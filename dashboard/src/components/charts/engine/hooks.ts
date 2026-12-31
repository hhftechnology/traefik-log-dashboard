// React glue for the chart engine: update batching, the reader's motion
// preference and an upper axis bound that only grows within one range.
import { useEffect, useRef, useState, useSyncExternalStore } from 'react'; // eslint-disable-line no-restricted-syntax -- one effect hands values to the batcher's timer
import { useMountEffect } from '@/hooks/useMountEffect';
import { createBatcher, type Batcher } from './batcher';

/** How often a streaming chart redraws at most, in ms (T18.1 decision). */
export const CHART_FLUSH_MS = 1000;

/**
 * The value, delivered at most once per `intervalMs` (read once, at mount).
 * A change of `resetKey` (a new range or agent) goes through at once, so a
 * new view never shows the old data for up to a second. `intervalMs` 0 turns
 * batching off.
 */
export function useBatchedValue<T>(value: T, intervalMs: number = CHART_FLUSH_MS, resetKey?: unknown): T {
  const [shown, setShown] = useState(value);
  const batcher = useRef<Batcher<T> | null>(null);
  const lastKey = useRef(resetKey);

  useMountEffect(() => () => {
    batcher.current?.cancel();
    batcher.current = null;
  });

  // eslint-disable-next-line no-restricted-syntax -- hands each new value to the batcher's timer, which delivers it at most once per interval
  useEffect(() => {
    if (intervalMs <= 0) return;
    batcher.current ??= createBatcher<T>(setShown, intervalMs);
    if (lastKey.current !== resetKey) {
      lastKey.current = resetKey;
      batcher.current.cancel();
      setShown(value);
      return;
    }
    batcher.current.push(value);
  }, [value, resetKey, intervalMs]);

  return intervalMs <= 0 ? value : shown;
}

const REDUCED = '(prefers-reduced-motion: reduce)';

function subscribe(onChange: () => void): () => void {
  if (typeof window === 'undefined' || !window.matchMedia) return () => {};
  const query = window.matchMedia(REDUCED);
  query.addEventListener('change', onChange);
  return () => query.removeEventListener('change', onChange);
}

function reducedNow(): boolean {
  return typeof window !== 'undefined' && !!window.matchMedia && window.matchMedia(REDUCED).matches;
}

/** Whether the reader asked for reduced motion; follows changes while mounted. */
export function useReducedMotion(): boolean {
  return useSyncExternalStore(subscribe, reducedNow, () => false);
}

/**
 * An axis maximum that only grows while `resetKey` stays the same, so a
 * streaming chart's scale does not jump down and up between updates. A new
 * range (a new key) starts from the new data's maximum.
 */
export function useStableMax(max: number, resetKey: unknown): number {
  const [kept, setKept] = useState({ key: resetKey, max });
  const next = kept.key !== resetKey || max > kept.max ? { key: resetKey, max } : kept;
  if (next !== kept) setKept(next);
  return next.max;
}
