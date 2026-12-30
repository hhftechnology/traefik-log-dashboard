// One selection shared by the dashboard's views (D#184): a country, a service
// and a time bucket, for the agent on screen. The geography table and map,
// the clients' country ranking, the traffic services ranking, the overview
// timeline and the log table all read it, so a pick in one view highlights
// the related data in the others. Nothing is filtered or hidden by it:
// counts stay the server's and the store's.
//
// Each view reads only its own part (useSelected), so a service pick does
// not re-render the map, and a change notifies every listener once. The
// selection belongs to one agent: switching agents clears it, and so does
// sign-out.
import { useSyncExternalStore } from 'react';

export interface TimeBucket {
  /** Start of the bucket, in ms since the epoch. */
  start: number;
  stepMs: number;
}

export interface Selection {
  /** ISO 3166-1 alpha-2 code. */
  country: string | null;
  /** Service name as Traefik logs it, such as app@docker. */
  service: string | null;
  bucket: TimeBucket | null;
}

export interface SelectionState extends Selection {
  /** The agent the selection belongs to. */
  agentId: string | null;
}

const EMPTY: Selection = { country: null, service: null, bucket: null };

function sameBucket(a: TimeBucket | null, b: TimeBucket | null): boolean {
  return a === b || (a !== null && b !== null && a.start === b.start && a.stepMs === b.stepMs);
}

export function createSelectionStore() {
  let state: SelectionState = { agentId: null, ...EMPTY };
  const listeners = new Set<() => void>();

  function set(next: SelectionState) {
    if (
      next.agentId === state.agentId &&
      next.country === state.country &&
      next.service === state.service &&
      sameBucket(next.bucket, state.bucket)
    ) {
      return;
    }
    // A bucket equal to the current one keeps its object, so readers of the
    // bucket see no change.
    state = { ...next, bucket: sameBucket(next.bucket, state.bucket) ? state.bucket : next.bucket };
    for (const listener of [...listeners]) listener();
  }

  return {
    getState: (): SelectionState => state,
    subscribe(listener: () => void): () => void {
      listeners.add(listener);
      return () => {
        listeners.delete(listener);
      };
    },

    /** The agent on screen; a different agent starts with nothing selected. */
    setAgent(agentId: string | null) {
      if (agentId === state.agentId) return;
      set({ agentId, ...EMPTY });
    },

    /** Sets the given parts; the others stay. */
    select(patch: Partial<Selection>) {
      set({ ...state, ...patch });
    },

    /** Selects the value, or clears it when it is already selected. */
    toggle<K extends keyof Selection>(key: K, value: Selection[K]) {
      const current = state[key];
      const same = key === 'bucket' ? sameBucket(current as TimeBucket | null, value as TimeBucket | null) : current === value;
      set({ ...state, [key]: same ? null : value });
    },

    clear() {
      set({ ...state, ...EMPTY });
    },

    /** Sign-out and account change. */
    reset() {
      set({ agentId: null, ...EMPTY });
    },
  };
}

export type SelectionStore = ReturnType<typeof createSelectionStore>;

export const selectionStore = createSelectionStore();

/** One part of the shared selection; the component re-renders only when that part changes. */
export function useSelected<K extends keyof Selection>(key: K, store: SelectionStore = selectionStore): Selection[K] {
  const get = () => store.getState()[key];
  return useSyncExternalStore(store.subscribe, get, get);
}
