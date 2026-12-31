// Log table choices per user: row limit, sort and columns, kept across a
// reload and never shared between users (#96, D#20, D#110).
import { describe, expect, it, vi } from 'vitest';
import { createTablePrefsStore, rowLimitChoices, ROW_LIMIT_MAX, TABLE_PREFS_STORAGE_KEY } from './table-prefs-store';

function memoryStorage() {
  const data = new Map<string, string>();
  return {
    data,
    getItem: (key: string) => data.get(key) ?? null,
    setItem: (key: string, value: string) => void data.set(key, value),
  };
}

describe('table prefs store', () => {
  it('keeps each user their own choices, across a new store on the same storage', () => {
    const storage = memoryStorage();
    const store = createTablePrefsStore({ storage });
    store.setLogPrefs('user-a', { rowLimit: 2000 });
    store.setLogPrefs('user-a', { sorting: [{ id: 'status', desc: true }], columns: { geoCity: true } });
    store.setLogPrefs('user-b', { rowLimit: 500 });
    const reloaded = createTablePrefsStore({ storage });
    expect(reloaded.getLogPrefs('user-a')).toEqual({ rowLimit: 2000, sorting: [{ id: 'status', desc: true }], columns: { geoCity: true } });
    expect(reloaded.getLogPrefs('user-b')).toEqual({ rowLimit: 500 });
    expect(reloaded.getLogPrefs('user-c')).toEqual({});
    expect(reloaded.getLogPrefs(null)).toEqual({});
  });

  it('ignores stored values it cannot use', () => {
    const storage = memoryStorage();
    storage.setItem(
      TABLE_PREFS_STORAGE_KEY,
      JSON.stringify({ users: { 'user-a': { logs: { rowLimit: ROW_LIMIT_MAX + 1, sorting: [{ id: 3 }], columns: { time: 'yes', path: false } } } } }),
    );
    expect(createTablePrefsStore({ storage }).getLogPrefs('user-a')).toEqual({ sorting: [], columns: { path: false } });
    storage.setItem(TABLE_PREFS_STORAGE_KEY, 'not json');
    expect(createTablePrefsStore({ storage }).getLogPrefs('user-a')).toEqual({});
  });

  it('offers the fixed row limits plus the server default', () => {
    expect(rowLimitChoices(1000)).toEqual([500, 1000, 2000, 5000, 10000]);
    expect(rowLimitChoices(750)).toEqual([500, 750, 1000, 2000, 5000, 10000]);
  });

  it('tells subscribers about a change', () => {
    const store = createTablePrefsStore({ storage: memoryStorage() });
    const listener = vi.fn();
    store.subscribe(listener);
    const before = store.getVersion();
    store.setLogPrefs('user-a', { rowLimit: 5000 });
    expect(listener).toHaveBeenCalledTimes(1);
    expect(store.getVersion()).not.toBe(before);
  });
});
