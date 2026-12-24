// How each user likes the log table: how many records to keep, the sort and
// which columns show (#96, D#20, D#110). Kept in this browser under the
// user's id like the display preferences, so sign-out keeps them for that
// user's next visit and the next user gets their own.
export const TABLE_PREFS_STORAGE_KEY = 'tld-table-prefs';
/** The most users one browser keeps table choices for; the oldest go first. */
const MAX_USERS = 20;

/** Row limits offered; the server's own default is added when it differs. */
export const ROW_LIMIT_CHOICES = [500, 1000, 2000, 5000, 10000] as const;
/** The contract's maximum for maxLogRows. */
export const ROW_LIMIT_MAX = 100_000;

export interface SortChoice {
  id: string;
  desc: boolean;
}

export interface LogTablePrefs {
  rowLimit?: number;
  sorting?: SortChoice[];
  /** Column id to shown (true) or hidden (false). */
  columns?: Record<string, boolean>;
}

interface Stored {
  users: Record<string, { logs?: LogTablePrefs }>;
}

export interface TablePrefsEnvironment {
  storage: Pick<Storage, 'getItem' | 'setItem'> | null;
}

function clean(value: unknown): LogTablePrefs {
  if (typeof value !== 'object' || value === null) return {};
  const v = value as Record<string, unknown>;
  const prefs: LogTablePrefs = {};
  if (typeof v.rowLimit === 'number' && Number.isInteger(v.rowLimit) && v.rowLimit >= 1 && v.rowLimit <= ROW_LIMIT_MAX) {
    prefs.rowLimit = v.rowLimit;
  }
  if (Array.isArray(v.sorting)) {
    prefs.sorting = (v.sorting as unknown[])
      .filter((s): s is SortChoice => typeof (s as SortChoice)?.id === 'string' && typeof (s as SortChoice)?.desc === 'boolean')
      .map((s) => ({ id: s.id, desc: s.desc }));
  }
  if (typeof v.columns === 'object' && v.columns !== null) {
    prefs.columns = Object.fromEntries(
      Object.entries(v.columns as Record<string, unknown>).filter(([, shown]) => typeof shown === 'boolean'),
    ) as Record<string, boolean>;
  }
  return prefs;
}

/** The row limits to offer: the fixed choices plus the server default, sorted. */
export function rowLimitChoices(serverDefault: number): number[] {
  return [...new Set<number>([...ROW_LIMIT_CHOICES, serverDefault])].filter((n) => n <= ROW_LIMIT_MAX).sort((a, b) => a - b);
}

export function createTablePrefsStore(env: TablePrefsEnvironment) {
  const listeners = new Set<() => void>();
  let version = 0;

  const read = (): Stored => {
    try {
      const parsed: unknown = JSON.parse(env.storage?.getItem(TABLE_PREFS_STORAGE_KEY) ?? 'null');
      const users = (parsed as { users?: unknown } | null)?.users;
      if (typeof users === 'object' && users !== null) return { users: users as Stored['users'] };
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
    getVersion: () => version,
    subscribe(listener: () => void) {
      listeners.add(listener);
      return () => {
        listeners.delete(listener);
      };
    },
    getLogPrefs(userId: string | null | undefined): LogTablePrefs {
      return userId ? clean(read().users[userId]?.logs) : {};
    },
    setLogPrefs(userId: string, change: LogTablePrefs) {
      const stored = read();
      const { [userId]: previous, ...others } = stored.users;
      const logs = clean({ ...clean(previous?.logs), ...change });
      // Re-inserted last, so the most recent user is the last key.
      const users: Stored['users'] = { ...others, [userId]: { ...previous, logs } };
      const ids = Object.keys(users);
      for (const id of ids.slice(0, Math.max(0, ids.length - MAX_USERS))) delete users[id];
      try {
        env.storage?.setItem(TABLE_PREFS_STORAGE_KEY, JSON.stringify({ users }));
      } catch {
        // Storage can be unavailable (private windows); nothing more to do.
      }
      notify();
    },
    /** Another tab changed the stored choices. */
    changedElsewhere: notify,
  };
}

export type TablePrefsStore = ReturnType<typeof createTablePrefsStore>;

let browserStore: TablePrefsStore | undefined;
export function tablePrefsStore(): TablePrefsStore {
  if (!browserStore) {
    const store = createTablePrefsStore({
      storage: (() => {
        try {
          return window.localStorage;
        } catch {
          return null;
        }
      })(),
    });
    window.addEventListener('storage', (event) => {
      if (event.key === TABLE_PREFS_STORAGE_KEY || event.key === null) store.changedElsewhere();
    });
    browserStore = store;
  }
  return browserStore;
}
