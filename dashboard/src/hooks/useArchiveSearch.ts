// Search of one agent's opt-in raw archive (searchArchive, T12.4): a first
// page for the filters, then "more" pages with the server's page token. A
// change of filters starts a new first page and drops the old token, which
// the server binds to the filters. An answer that arrives after a newer
// search is ignored. Needs logs:read-sensitive; the caller only offers the
// search to users who hold it.
import { useState, useSyncExternalStore } from 'react';
import { api, ApiError, type Schemas } from '@/api/client';
import { useMountEffect } from './useMountEffect';

export type ArchivePage = Schemas['ArchivePage'];
export type ArchiveRecord = Schemas['ArchiveRecord'];

export interface ArchiveFilters {
  /** RFC 3339 times; empty means the archive's oldest record and now. */
  from?: string;
  to?: string;
  /** A code such as 404 or a class such as 5xx. */
  status?: string;
  method?: string;
  host?: string;
  pathPrefix?: string;
  clientIp?: string;
}

export const ARCHIVE_PAGE_SIZE = 100;

export interface ArchiveSearchState {
  phase: 'idle' | 'loading' | 'ready' | 'error';
  filters: ArchiveFilters;
  items: ArchiveRecord[];
  nextCursor: string | null;
  range: ArchivePage['range'] | null;
  status: ArchivePage['status'] | null;
  error: ApiError | null;
}

/** The query string of one page: only the filters that are set. */
export function archiveQuery(filters: ArchiveFilters, cursor: string | null, limit = ARCHIVE_PAGE_SIZE): string {
  const params = new URLSearchParams();
  for (const [key, value] of Object.entries(filters)) {
    const text = typeof value === 'string' ? value.trim() : '';
    if (text) params.set(key, text);
  }
  params.set('limit', String(limit));
  if (cursor) params.set('cursor', cursor);
  return params.toString();
}

const initial: ArchiveSearchState = { phase: 'idle', filters: {}, items: [], nextCursor: null, range: null, status: null, error: null };

export function createArchiveSearch(agentId: string, request: typeof api = api) {
  const listeners = new Set<() => void>();
  let state = initial;
  let controller: AbortController | null = null;

  const set = (next: ArchiveSearchState) => {
    state = next;
    for (const listener of listeners) listener();
  };

  async function load(filters: ArchiveFilters, cursor: string | null) {
    controller?.abort();
    const mine = new AbortController();
    controller = mine;
    set({ ...state, phase: 'loading', filters, error: null, ...(cursor ? {} : { items: [], nextCursor: null }) });
    try {
      const page = await request<ArchivePage>(
        'GET',
        `/agents/${encodeURIComponent(agentId)}/archive/records?${archiveQuery(filters, cursor)}`,
        undefined,
        { signal: mine.signal },
      );
      if (controller !== mine) return;
      set({
        phase: 'ready',
        filters,
        items: cursor ? [...state.items, ...page.items] : page.items,
        nextCursor: page.nextCursor,
        range: page.range,
        status: page.status,
        error: null,
      });
    } catch (error) {
      if (controller !== mine || mine.signal.aborted) return;
      set({ ...state, phase: 'error', error: error instanceof ApiError ? error : new ApiError(0, null) });
    }
  }

  return {
    getState: () => state,
    subscribe(listener: () => void) {
      listeners.add(listener);
      return () => {
        listeners.delete(listener);
      };
    },
    /** A new first page for these filters. */
    search: (filters: ArchiveFilters) => load(filters, null),
    /** The next page of the current search, if there is one. */
    more: () => (state.nextCursor && state.phase !== 'loading' ? load(state.filters, state.nextCursor) : Promise.resolve()),
    dispose() {
      controller?.abort();
      controller = null;
    },
  };
}

/** One agent's archive search; key the caller by agent so a switch starts fresh. */
export function useArchiveSearch(agentId: string) {
  const [search] = useState(() => createArchiveSearch(agentId));
  const state = useSyncExternalStore(search.subscribe, search.getState, search.getState);
  useMountEffect(() => () => search.dispose());
  return { ...state, search: search.search, more: search.more };
}
