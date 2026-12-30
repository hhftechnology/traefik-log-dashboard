// Named filter sets each user saves and applies again: conditions and hidden
// services, one of them the user's default.
//
// The API has no per-user resource for saved filters yet, so the sets are
// kept in this browser under the user's id, like the log table choices:
// sign-out keeps them for that user's next visit, and the next user gets
// their own. The store's methods are what a server-backed version would
// offer too, so the components don't change when one is added.
import type { FilterCondition, FilterSettings } from '../types/filter';
import { MAP_COUNTRY_CONDITION_ID } from '../utils/filter-utils';

export const SAVED_FILTERS_STORAGE_KEY = 'tld-saved-filters';
/** Session flag: the user's default set was applied in this tab. */
export const DEFAULT_APPLIED_SESSION_KEY = 'tld-saved-filters-default-applied';
/** The most users one browser keeps sets for; the oldest go first. */
const MAX_USERS = 20;
export const MAX_SETS = 50;
export const MAX_NAME_LENGTH = 64;
const MAX_CONDITIONS = 100;

/** What a set holds: the parts of the filter settings a user builds. */
export type SavedFilterContent = Pick<FilterSettings, 'customConditions' | 'hiddenServices'>;

export interface SavedFilterSet extends SavedFilterContent {
  id: string;
  name: string;
  updatedAt: string;
}

interface UserSets {
  sets: SavedFilterSet[];
  defaultId: string | null;
}

interface Stored {
  users: Record<string, UserSets>;
}

export type SaveResult =
  | { ok: true; set: SavedFilterSet }
  | { ok: false; reason: 'empty-name' | 'name-taken' | 'too-many' | 'not-found' };

export interface SavedFilterEnvironment {
  storage: Pick<Storage, 'getItem' | 'setItem'> | null;
  session: Pick<Storage, 'getItem' | 'setItem'> | null;
  now?: () => Date;
  newId?: () => string;
}

const TYPES = new Set<FilterCondition['type']>([
  'ip', 'status', 'user-agent', 'custom', 'country', 'city', 'response-time', 'missing-route', 'service', 'router', 'path',
]);
const OPERATORS = new Set<FilterCondition['operator']>([
  'equals', 'contains', 'starts_with', 'ends_with', 'regex', 'not_equals', 'greater_than', 'less_than',
]);

function cleanCondition(value: unknown): FilterCondition | null {
  if (typeof value !== 'object' || value === null) return null;
  const v = value as Record<string, unknown>;
  if (typeof v.id !== 'string' || typeof v.value !== 'string' || typeof v.field !== 'string') return null;
  if (!TYPES.has(v.type as FilterCondition['type']) || !OPERATORS.has(v.operator as FilterCondition['operator'])) return null;
  return {
    id: v.id,
    name: typeof v.name === 'string' ? v.name : '',
    enabled: v.enabled !== false,
    type: v.type as FilterCondition['type'],
    operator: v.operator as FilterCondition['operator'],
    field: v.field,
    value: v.value,
    description: typeof v.description === 'string' ? v.description : undefined,
    mode: v.mode === 'include' ? 'include' : 'exclude',
  };
}

function cleanContent(value: Partial<SavedFilterContent>): SavedFilterContent {
  const conditions = Array.isArray(value.customConditions) ? value.customConditions : [];
  const hidden = Array.isArray(value.hiddenServices) ? value.hiddenServices : [];
  return {
    // The map's country pick is a moment's choice, not part of a saved set.
    customConditions: conditions
      .map(cleanCondition)
      .filter((c): c is FilterCondition => c !== null && c.id !== MAP_COUNTRY_CONDITION_ID)
      .slice(0, MAX_CONDITIONS),
    hiddenServices: [...new Set(hidden.filter((s): s is string => typeof s === 'string' && s.trim() !== '').map((s) => s.trim()))],
  };
}

function cleanUser(value: unknown): UserSets {
  const v = (typeof value === 'object' && value !== null ? value : {}) as Record<string, unknown>;
  const sets = (Array.isArray(v.sets) ? v.sets : [])
    .filter((s): s is Record<string, unknown> => typeof s === 'object' && s !== null)
    .filter((s) => typeof s.id === 'string' && typeof s.name === 'string' && s.name.trim() !== '')
    .map((s) => ({
      id: s.id as string,
      name: (s.name as string).trim().slice(0, MAX_NAME_LENGTH),
      updatedAt: typeof s.updatedAt === 'string' ? s.updatedAt : '',
      ...cleanContent(s as Partial<SavedFilterContent>),
    }))
    .slice(0, MAX_SETS);
  const defaultId = typeof v.defaultId === 'string' && sets.some((s) => s.id === v.defaultId) ? v.defaultId : null;
  return { sets, defaultId };
}

const sameName = (a: string, b: string) => a.trim().toLowerCase() === b.trim().toLowerCase();

export function createSavedFilterStore(env: SavedFilterEnvironment) {
  const listeners = new Set<() => void>();
  let version = 0;
  const now = env.now ?? (() => new Date());
  const newId = env.newId ?? (() => `set-${now().getTime().toString(36)}-${Math.random().toString(36).slice(2, 8)}`);

  const read = (): Stored => {
    try {
      const parsed: unknown = JSON.parse(env.storage?.getItem(SAVED_FILTERS_STORAGE_KEY) ?? 'null');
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

  const write = (userId: string, change: (user: UserSets) => UserSets) => {
    const stored = read();
    const { [userId]: previous, ...others } = stored.users;
    // Re-inserted last, so the most recent user is the last key.
    const users: Stored['users'] = { ...others, [userId]: change(cleanUser(previous)) };
    const ids = Object.keys(users);
    for (const id of ids.slice(0, Math.max(0, ids.length - MAX_USERS))) delete users[id];
    try {
      env.storage?.setItem(SAVED_FILTERS_STORAGE_KEY, JSON.stringify({ users }));
    } catch {
      // Storage can be unavailable (private windows); nothing more to do.
    }
    notify();
  };

  const userSets = (userId: string | null | undefined): UserSets =>
    userId ? cleanUser(read().users[userId]) : { sets: [], defaultId: null };

  return {
    getVersion: () => version,
    subscribe(listener: () => void) {
      listeners.add(listener);
      return () => {
        listeners.delete(listener);
      };
    },
    /** The user's sets, in the order they were first saved. */
    list(userId: string | null | undefined): SavedFilterSet[] {
      return userSets(userId).sets;
    },
    defaultId(userId: string | null | undefined): string | null {
      return userSets(userId).defaultId;
    },
    /** Saves the content under a new name. Names are unique per user, ignoring case. */
    save(userId: string, name: string, content: Partial<SavedFilterContent>): SaveResult {
      const trimmed = name.trim().slice(0, MAX_NAME_LENGTH);
      if (!trimmed) return { ok: false, reason: 'empty-name' };
      const current = userSets(userId);
      if (current.sets.some((s) => sameName(s.name, trimmed))) return { ok: false, reason: 'name-taken' };
      if (current.sets.length >= MAX_SETS) return { ok: false, reason: 'too-many' };
      const set: SavedFilterSet = { id: newId(), name: trimmed, updatedAt: now().toISOString(), ...cleanContent(content) };
      write(userId, (user) => ({ ...user, sets: [...user.sets, set] }));
      return { ok: true, set };
    },
    /** Replaces a set's content with the current filters, keeping its name. */
    update(userId: string, id: string, content: Partial<SavedFilterContent>): SaveResult {
      const existing = userSets(userId).sets.find((s) => s.id === id);
      if (!existing) return { ok: false, reason: 'not-found' };
      const set: SavedFilterSet = { ...existing, ...cleanContent(content), updatedAt: now().toISOString() };
      write(userId, (user) => ({ ...user, sets: user.sets.map((s) => (s.id === id ? set : s)) }));
      return { ok: true, set };
    },
    rename(userId: string, id: string, name: string): SaveResult {
      const trimmed = name.trim().slice(0, MAX_NAME_LENGTH);
      if (!trimmed) return { ok: false, reason: 'empty-name' };
      const current = userSets(userId);
      const existing = current.sets.find((s) => s.id === id);
      if (!existing) return { ok: false, reason: 'not-found' };
      if (current.sets.some((s) => s.id !== id && sameName(s.name, trimmed))) return { ok: false, reason: 'name-taken' };
      const set: SavedFilterSet = { ...existing, name: trimmed, updatedAt: now().toISOString() };
      write(userId, (user) => ({ ...user, sets: user.sets.map((s) => (s.id === id ? set : s)) }));
      return { ok: true, set };
    },
    remove(userId: string, id: string) {
      write(userId, (user) => ({
        sets: user.sets.filter((s) => s.id !== id),
        defaultId: user.defaultId === id ? null : user.defaultId,
      }));
    },
    /** Makes a set the user's default, or clears the default with null. */
    setDefault(userId: string, id: string | null) {
      write(userId, (user) => ({ ...user, defaultId: id && user.sets.some((s) => s.id === id) ? id : null }));
    },
    /**
     * The user's default set the first time this is asked in this tab
     * after sign-in; null after that, so the user's own changes stay.
     */
    takeDefaultOnce(userId: string | null | undefined): SavedFilterSet | null {
      if (!userId) return null;
      const flag = `${DEFAULT_APPLIED_SESSION_KEY}:${userId}`;
      try {
        if (env.session?.getItem(flag)) return null;
        env.session?.setItem(flag, '1');
      } catch {
        // Without session storage the default applies on every visit.
      }
      const user = userSets(userId);
      return user.sets.find((s) => s.id === user.defaultId) ?? null;
    },
    /** Another tab changed the stored sets. */
    changedElsewhere: notify,
  };
}

export type SavedFilterStore = ReturnType<typeof createSavedFilterStore>;

function browserStorage(kind: 'localStorage' | 'sessionStorage'): Storage | null {
  try {
    return window[kind];
  } catch {
    return null;
  }
}

let browserStore: SavedFilterStore | undefined;
export function savedFilterStore(): SavedFilterStore {
  if (!browserStore) {
    const store = createSavedFilterStore({ storage: browserStorage('localStorage'), session: browserStorage('sessionStorage') });
    window.addEventListener('storage', (event) => {
      if (event.key === SAVED_FILTERS_STORAGE_KEY || event.key === null) store.changedElsewhere();
    });
    browserStore = store;
  }
  return browserStore;
}
