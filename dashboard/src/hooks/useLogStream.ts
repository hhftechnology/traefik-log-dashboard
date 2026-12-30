// Runs one agent's v1 log stream into the log store for as long as the
// component that calls it is mounted. The caller keys that component by
// user and agent, so switching agent, leaving the dashboard, signing out or
// hiding the tab for long unmounts it, and its cleanup aborts the stream
// before the next one opens: at most one open stream at any time.
import { useState } from 'react';
import { followLogStream } from '@/api/log-stream';
import { logStore as defaultStore, type LogStore } from '@/utils/stores/log-store';
import { loadLogsFromIDB, saveLogsToIDB } from '@/utils/stores/log-persistence';
import { useMountEffect } from './useMountEffect';

export interface RunLogStreamOptions {
  agentId: string;
  signal: AbortSignal;
  store?: LogStore;
  fetchImpl?: typeof fetch;
  /** Restore from and save to this browser's IndexedDB cache. */
  persist?: boolean;
  sleep?: (ms: number, signal: AbortSignal) => Promise<void>;
}

/** Restores the agent's cached records, then follows its stream until the signal ends. */
export async function runLogStream(options: RunLogStreamOptions): Promise<void> {
  const { agentId, signal, store = defaultStore, persist = true } = options;
  if (persist) {
    const cached = await loadLogsFromIDB(agentId);
    if (signal.aborted) return;
    if (cached) store.hydrate(agentId, cached.logs, cached.cursor);
  }
  const unsubscribe = persist
    ? store.subscribe(() => {
        const state = store.getState();
        if (state.agentId === agentId && !state.isCached && state.logs.length > 0) {
          saveLogsToIDB(agentId, state.logs, store.cursorOf(agentId));
        }
      })
    : () => undefined;
  try {
    await followLogStream({
      agentId,
      signal,
      fetchImpl: options.fetchImpl,
      sleep: options.sleep,
      cursor: () => store.cursorOf(agentId),
      // As many recent records as the view shows, so it doesn't start empty (#198).
      tail: () => store.getState().limit,
      dropCursor: () => store.dropCursor(agentId),
      onEvent: (event) => store.ingest(agentId, event),
      onStatus: (status) => {
        if (status.state === 'open') store.connectionOpened(agentId);
        store.setStatus(agentId, status);
      },
    });
  } finally {
    unsubscribe();
  }
}

/** Mount once per agent (key the caller by agent); unmounting closes the stream. */
export function useLogStream({ agentId, store, fetchImpl }: { agentId: string; store?: LogStore; fetchImpl?: typeof fetch }): void {
  useMountEffect(() => {
    const controller = new AbortController();
    void runLogStream({ agentId, signal: controller.signal, store, fetchImpl });
    return () => controller.abort();
  });
}

/** How long a hidden tab keeps its stream before closing it. */
export const HIDDEN_GRACE_MS = 60_000;

/**
 * False once the tab has been hidden for longer than graceMs; true again as
 * soon as it is shown. A short switch away keeps the stream open.
 */
export function useStreamWanted(graceMs = HIDDEN_GRACE_MS): boolean {
  const [wanted, setWanted] = useState(() => typeof document === 'undefined' || !document.hidden);
  useMountEffect(() => {
    let timer: ReturnType<typeof setTimeout> | null = null;
    const changed = () => {
      if (timer) clearTimeout(timer);
      timer = null;
      if (document.hidden) timer = setTimeout(() => setWanted(false), graceMs);
      else setWanted(true);
    };
    changed();
    document.addEventListener('visibilitychange', changed);
    return () => {
      if (timer) clearTimeout(timer);
      document.removeEventListener('visibilitychange', changed);
    };
  });
  return wanted;
}
