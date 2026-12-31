// Display preferences that belong to a user, kept in this browser under each
// user's id: switching accounts switches preferences, and sign-out keeps
// them for that user's next visit. For now the only one is the time format.
//
// The contract has no per-user preferences resource yet, so the choice stays
// in the browser that made it; once one exists this store loads and saves
// through it and keeps the same interface.
import type { HourCycle } from '@/utils/time-format';

/** 'auto' follows the browser's language; the others force a clock. */
export type TimeFormatChoice = 'auto' | HourCycle;

export const PREFERENCES_STORAGE_KEY = 'tld-preferences';
/** The most users one browser keeps preferences for; the oldest go first. */
const MAX_USERS = 20;

interface UserPreferences {
  timeFormat?: TimeFormatChoice;
}
interface Stored {
  users: Record<string, UserPreferences>;
}

export interface PreferencesEnvironment {
  storage: Pick<Storage, 'getItem' | 'setItem'> | null;
}

const isChoice = (v: unknown): v is TimeFormatChoice => v === 'auto' || v === 'h12' || v === 'h23';

export function hourCycleFor(choice: TimeFormatChoice): HourCycle | undefined {
  return choice === 'auto' ? undefined : choice;
}

export function createPreferencesStore(env: PreferencesEnvironment) {
  const listeners = new Set<() => void>();
  let version = 0;

  const read = (): Stored => {
    try {
      const parsed: unknown = JSON.parse(env.storage?.getItem(PREFERENCES_STORAGE_KEY) ?? 'null');
      if (typeof parsed === 'object' && parsed !== null && 'users' in parsed) {
        const users = (parsed as { users: unknown }).users;
        if (typeof users === 'object' && users !== null) return { users: users as Stored['users'] };
      }
    } catch {
      // Unreadable or unavailable storage: start from nothing.
    }
    return { users: {} };
  };

  const notify = () => {
    version += 1;
    for (const listener of listeners) listener();
  };

  return {
    /** Changes whenever any preference changes, for useSyncExternalStore. */
    getVersion: () => version,
    subscribe(listener: () => void) {
      listeners.add(listener);
      return () => listeners.delete(listener);
    },
    getTimeFormat(userId: string | null | undefined): TimeFormatChoice {
      if (!userId) return 'auto';
      const choice = read().users[userId]?.timeFormat;
      return isChoice(choice) ? choice : 'auto';
    },
    setTimeFormat(userId: string, choice: TimeFormatChoice) {
      const stored = read();
      const { [userId]: previous, ...others } = stored.users;
      // Re-inserted last, so the most recent user is the last key.
      const users: Stored['users'] = { ...others, [userId]: { ...previous, timeFormat: choice } };
      const ids = Object.keys(users);
      for (const id of ids.slice(0, Math.max(0, ids.length - MAX_USERS))) delete users[id];
      try {
        env.storage?.setItem(PREFERENCES_STORAGE_KEY, JSON.stringify({ users }));
      } catch {
        // Storage can be unavailable (private windows); nothing more to do.
      }
      notify();
    },
    /** Another tab changed the stored preferences. */
    changedElsewhere: notify,
  };
}

export type PreferencesStore = ReturnType<typeof createPreferencesStore>;

let browserStore: PreferencesStore | undefined;
export function preferencesStore(): PreferencesStore {
  if (!browserStore) {
    const store = createPreferencesStore({
      storage: (() => {
        try {
          return window.localStorage;
        } catch {
          return null;
        }
      })(),
    });
    window.addEventListener('storage', (event) => {
      if (event.key === PREFERENCES_STORAGE_KEY || event.key === null) store.changedElsewhere();
    });
    browserStore = store;
  }
  return browserStore;
}
