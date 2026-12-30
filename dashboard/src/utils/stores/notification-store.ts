// Alert history and its statistics, read from the server (listAlertHistory,
// getAlertHistoryStats). This replaces the localStorage history: the server
// keeps one entry per triggered alert, with each destination's delivery,
// attempts and last error class, and prunes it after the retention.
import { alertApiClient, type AlertApi, type HistoryQuery } from '../alert-api-client';
import type { AlertHistoryEntry, AlertHistoryStats } from '../types/alerting';
import { isDenied, type LoadState } from './collection-store';

export interface HistorySnapshot {
  query: HistoryQuery;
  state: LoadState;
  entries: AlertHistoryEntry[];
  nextCursor: string | null;
  loadingMore: boolean;
  error: unknown;
  moreError: unknown;
  stats: AlertHistoryStats | null;
  statsState: LoadState;
  statsError: unknown;
}

const initial: HistorySnapshot = {
  query: {},
  state: 'idle',
  entries: [],
  nextCursor: null,
  loadingMore: false,
  error: null,
  moreError: null,
  stats: null,
  statsState: 'idle',
  statsError: null,
};

export function createNotificationStore(alertApi: AlertApi = alertApiClient) {
  let snapshot = initial;
  let generation = 0;
  const listeners = new Set<() => void>();

  const set = (patch: Partial<HistorySnapshot>) => {
    snapshot = { ...snapshot, ...patch };
    for (const listener of listeners) listener();
  };

  async function loadHistory(mine: number, query: HistoryQuery) {
    try {
      const page = await alertApi.listHistory(query);
      if (mine !== generation) return;
      set({ state: 'ready', entries: page.items, nextCursor: page.nextCursor, error: null });
    } catch (error) {
      if (mine !== generation) return;
      set({ state: isDenied(error) ? 'denied' : 'error', entries: [], nextCursor: null, error });
    }
  }

  async function loadStats(mine: number, query: HistoryQuery) {
    try {
      const stats = await alertApi.getStats(query);
      if (mine !== generation) return;
      set({ statsState: 'ready', stats, statsError: null });
    } catch (error) {
      if (mine !== generation) return;
      set({ statsState: isDenied(error) ? 'denied' : 'error', stats: null, statsError: error });
    }
  }

  return {
    subscribe(listener: () => void): () => void {
      listeners.add(listener);
      return () => listeners.delete(listener);
    },

    getSnapshot: (): HistorySnapshot => snapshot,

    /** Reads the first page and the statistics for the query (or the current one). */
    async load(query: HistoryQuery = snapshot.query): Promise<void> {
      const mine = ++generation;
      set({
        query,
        state: 'loading',
        entries: [],
        nextCursor: null,
        loadingMore: false,
        error: null,
        moreError: null,
        statsState: 'loading',
        statsError: null,
      });
      await Promise.all([loadHistory(mine, query), loadStats(mine, query)]);
    },

    /** Reads the next page, keeping the entries shown. */
    async loadMore(): Promise<void> {
      const cursor = snapshot.nextCursor;
      if (!cursor || snapshot.loadingMore) return;
      const mine = generation;
      set({ loadingMore: true, moreError: null });
      try {
        const page = await alertApi.listHistory(snapshot.query, cursor);
        if (mine !== generation) return;
        const seen = new Set(snapshot.entries.map((e) => e.id));
        set({
          entries: [...snapshot.entries, ...page.items.filter((e) => !seen.has(e.id))],
          nextCursor: page.nextCursor === cursor ? null : page.nextCursor,
          loadingMore: false,
        });
      } catch (error) {
        if (mine !== generation) return;
        set({ loadingMore: false, moreError: error });
      }
    },
  };
}

export type NotificationStore = ReturnType<typeof createNotificationStore>;
