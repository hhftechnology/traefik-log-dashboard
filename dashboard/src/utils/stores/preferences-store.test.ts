import { describe, expect, it, vi } from 'vitest';
import { createPreferencesStore, hourCycleFor, PREFERENCES_STORAGE_KEY } from './preferences-store';

function memoryStorage() {
  const data = new Map<string, string>();
  return {
    data,
    getItem: (key: string) => data.get(key) ?? null,
    setItem: (key: string, value: string) => void data.set(key, value),
  };
}

describe('preferences store', () => {
  it('starts on auto, which follows the browser language', () => {
    const store = createPreferencesStore({ storage: memoryStorage() });
    expect(store.getTimeFormat('user-a')).toBe('auto');
    expect(store.getTimeFormat(null)).toBe('auto');
    expect(hourCycleFor('auto')).toBeUndefined();
    expect(hourCycleFor('h23')).toBe('h23');
  });

  it('keeps each user their own choice, across a new store on the same storage', () => {
    const storage = memoryStorage();
    const store = createPreferencesStore({ storage });
    store.setTimeFormat('user-a', 'h23');
    store.setTimeFormat('user-b', 'h12');
    const reloaded = createPreferencesStore({ storage });
    expect(reloaded.getTimeFormat('user-a')).toBe('h23');
    expect(reloaded.getTimeFormat('user-b')).toBe('h12');
    expect(reloaded.getTimeFormat('user-c')).toBe('auto');
  });

  it('tells subscribers about a change', () => {
    const store = createPreferencesStore({ storage: memoryStorage() });
    const listener = vi.fn();
    store.subscribe(listener);
    const before = store.getVersion();
    store.setTimeFormat('user-a', 'h12');
    expect(listener).toHaveBeenCalledTimes(1);
    expect(store.getVersion()).not.toBe(before);
  });

  it('ignores a malformed stored value', () => {
    const storage = memoryStorage();
    storage.setItem(PREFERENCES_STORAGE_KEY, '{"users":{"user-a":{"timeFormat":"h24"}}}');
    expect(createPreferencesStore({ storage }).getTimeFormat('user-a')).toBe('auto');
    storage.setItem(PREFERENCES_STORAGE_KEY, 'not json');
    expect(createPreferencesStore({ storage }).getTimeFormat('user-a')).toBe('auto');
  });

  it('keeps at most twenty users, dropping the least recent', () => {
    const storage = memoryStorage();
    const store = createPreferencesStore({ storage });
    for (let i = 0; i < 22; i += 1) store.setTimeFormat(`user-${i}`, 'h23');
    expect(store.getTimeFormat('user-0')).toBe('auto');
    expect(store.getTimeFormat('user-1')).toBe('auto');
    expect(store.getTimeFormat('user-21')).toBe('h23');
    expect(Object.keys(JSON.parse(storage.data.get(PREFERENCES_STORAGE_KEY)!).users)).toHaveLength(20);
  });

  it('does not fail when storage is unavailable', () => {
    const store = createPreferencesStore({ storage: null });
    expect(() => store.setTimeFormat('user-a', 'h23')).not.toThrow();
    expect(store.getTimeFormat('user-a')).toBe('auto');
  });
});
