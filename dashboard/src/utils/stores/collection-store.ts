// A list read from the v1 API and changed through it: the alert rules and
// the notification destinations use one each.
//
// Changes show at once and roll back when the server refuses them; the
// caller gets the error to say why. A 403 on the list is kept as "denied",
// so a screen can say the user lacks the permission instead of showing an
// empty list. A load that finishes after a newer one is dropped.
import { ApiError } from '@/api/client';

export type LoadState = 'idle' | 'loading' | 'ready' | 'error' | 'denied';

export interface CollectionSnapshot<T> {
  state: LoadState;
  items: T[];
  error: unknown;
}

export function isDenied(error: unknown): boolean {
  return error instanceof ApiError && error.status === 403;
}

export function createCollectionStore<T extends { id: string }>(list: () => Promise<T[]>) {
  let snapshot: CollectionSnapshot<T> = { state: 'idle', items: [], error: null };
  let generation = 0;
  const listeners = new Set<() => void>();

  const set = (patch: Partial<CollectionSnapshot<T>>) => {
    snapshot = { ...snapshot, ...patch };
    for (const listener of listeners) listener();
  };

  const setItems = (items: T[]) => set({ items });

  return {
    subscribe(listener: () => void): () => void {
      listeners.add(listener);
      return () => listeners.delete(listener);
    },

    getSnapshot: (): CollectionSnapshot<T> => snapshot,

    /** Reads the whole list. Keeps the items shown while it reloads. */
    async load(): Promise<void> {
      const mine = ++generation;
      set({ state: snapshot.state === 'ready' ? 'ready' : 'loading', error: null });
      try {
        const items = await list();
        if (mine !== generation) return;
        set({ state: 'ready', items, error: null });
      } catch (error) {
        if (mine !== generation) return;
        if (isDenied(error)) set({ state: 'denied', items: [], error });
        else if (snapshot.state === 'ready') set({ error });
        else set({ state: 'error', error });
      }
    },

    /** Adds an item the server created. */
    insert(item: T): void {
      setItems([...snapshot.items.filter((i) => i.id !== item.id), item]);
    },

    /** Puts the server's version of an item in place of the shown one. */
    replace(item: T): void {
      setItems(snapshot.items.map((i) => (i.id === item.id ? item : i)));
    },

    /**
     * Shows `optimistic(item)` at once, then the server's answer. When the
     * server refuses, the item goes back to what it was, unless something
     * newer replaced it meanwhile, and the error is thrown on.
     */
    async update(id: string, optimistic: (item: T) => T, call: () => Promise<T>): Promise<T> {
      const before = snapshot.items.find((i) => i.id === id);
      const shown = before ? optimistic(before) : undefined;
      if (before && shown) setItems(snapshot.items.map((i) => (i.id === id ? shown : i)));
      try {
        const saved = await call();
        setItems(snapshot.items.map((i) => (i.id === id ? saved : i)));
        return saved;
      } catch (error) {
        if (before && shown) setItems(snapshot.items.map((i) => (i === shown ? before : i)));
        throw error;
      }
    },

    /** Removes an item at once; it comes back in its place when refused. */
    async remove(id: string, call: () => Promise<void>): Promise<void> {
      const index = snapshot.items.findIndex((i) => i.id === id);
      const before = index >= 0 ? snapshot.items[index] : undefined;
      if (before) setItems(snapshot.items.filter((i) => i.id !== id));
      try {
        await call();
      } catch (error) {
        if (before && !snapshot.items.some((i) => i.id === id)) {
          const items = [...snapshot.items];
          items.splice(Math.min(index, items.length), 0, before);
          setItems(items);
        }
        throw error;
      }
    },
  };
}

export type CollectionStore<T extends { id: string }> = ReturnType<typeof createCollectionStore<T>>;
