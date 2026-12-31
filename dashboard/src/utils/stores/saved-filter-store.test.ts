// Saved filter sets per user: save, apply, rename, delete and a default,
// kept across a reload and never shared between users.
import { describe, expect, it } from 'vitest';
import type { FilterCondition } from '../types/filter';
import { MAP_COUNTRY_CONDITION_ID } from '../utils/filter-utils';
import { createSavedFilterStore, MAX_NAME_LENGTH, MAX_SETS, SAVED_FILTERS_STORAGE_KEY } from './saved-filter-store';

function memoryStorage() {
  const data = new Map<string, string>();
  return {
    data,
    getItem: (key: string) => data.get(key) ?? null,
    setItem: (key: string, value: string) => void data.set(key, value),
  };
}

const status4xx: FilterCondition = {
  id: 'c1',
  name: 'Client errors',
  enabled: true,
  type: 'status',
  operator: 'equals',
  field: 'DownstreamStatus',
  value: '4xx',
  description: undefined,
  mode: 'include',
};

function setup() {
  const storage = memoryStorage();
  const session = memoryStorage();
  let n = 0;
  const env = { storage, session, now: () => new Date('2026-12-24T20:00:00Z'), newId: () => `set-${(n += 1)}` };
  return { storage, session, env, store: createSavedFilterStore(env) };
}

describe('saved filter store', () => {
  it('starts empty', () => {
    const { store } = setup();
    expect(store.list('user-a')).toEqual([]);
    expect(store.list(null)).toEqual([]);
    expect(store.defaultId('user-a')).toBeNull();
  });

  it('keeps each user their own sets, across a new store on the same storage (reload)', () => {
    const { store, env } = setup();
    expect(store.save('user-a', ' Errors ', { customConditions: [status4xx], hiddenServices: ['probe@docker'] })).toMatchObject({ ok: true });
    store.save('user-b', 'Everything', { customConditions: [], hiddenServices: [] });
    const reloaded = createSavedFilterStore(env);
    expect(reloaded.list('user-a')).toEqual([
      { id: 'set-1', name: 'Errors', updatedAt: '2026-12-24T20:00:00.000Z', customConditions: [status4xx], hiddenServices: ['probe@docker'] },
    ]);
    expect(reloaded.list('user-b').map((s) => s.name)).toEqual(['Everything']);
    expect(reloaded.list('user-c')).toEqual([]);
  });

  it('refuses an empty name, a name in use (any case) and more than the limit', () => {
    const { store } = setup();
    expect(store.save('user-a', '   ', {})).toEqual({ ok: false, reason: 'empty-name' });
    store.save('user-a', 'Errors', {});
    expect(store.save('user-a', 'errors', {})).toEqual({ ok: false, reason: 'name-taken' });
    for (let i = store.list('user-a').length; i < MAX_SETS; i += 1) store.save('user-a', `Set ${i}`, {});
    expect(store.save('user-a', 'One more', {})).toEqual({ ok: false, reason: 'too-many' });
  });

  it('cuts a long name to the limit', () => {
    const { store } = setup();
    store.save('user-a', 'x'.repeat(MAX_NAME_LENGTH + 10), {});
    expect(store.list('user-a')[0].name).toHaveLength(MAX_NAME_LENGTH);
  });

  it('renames, refusing a name another set has', () => {
    const { store } = setup();
    store.save('user-a', 'Errors', {});
    store.save('user-a', 'Slow', {});
    expect(store.rename('user-a', 'set-1', 'SLOW')).toEqual({ ok: false, reason: 'name-taken' });
    expect(store.rename('user-a', 'set-1', 'Client errors')).toMatchObject({ ok: true });
    expect(store.rename('user-a', 'missing', 'X')).toEqual({ ok: false, reason: 'not-found' });
    expect(store.list('user-a').map((s) => s.name)).toEqual(['Client errors', 'Slow']);
  });

  it('updates a set with the current filters', () => {
    const { store } = setup();
    store.save('user-a', 'Errors', { customConditions: [] });
    store.update('user-a', 'set-1', { customConditions: [status4xx], hiddenServices: ['a', 'a', ' '] });
    expect(store.list('user-a')[0]).toMatchObject({ customConditions: [status4xx], hiddenServices: ['a'] });
  });

  it("never saves the map's country pick", () => {
    const { store } = setup();
    const picked = { ...status4xx, id: MAP_COUNTRY_CONDITION_ID, type: 'country' as const, value: 'DE' };
    store.save('user-a', 'Errors', { customConditions: [status4xx, picked] });
    expect(store.list('user-a')[0].customConditions).toEqual([status4xx]);
  });

  it('deletes a set and clears the default when it was the default', () => {
    const { store } = setup();
    store.save('user-a', 'Errors', {});
    store.save('user-a', 'Slow', {});
    store.setDefault('user-a', 'set-1');
    expect(store.defaultId('user-a')).toBe('set-1');
    store.remove('user-a', 'set-1');
    expect(store.list('user-a').map((s) => s.id)).toEqual(['set-2']);
    expect(store.defaultId('user-a')).toBeNull();
  });

  it('applies the default once per tab after sign-in', () => {
    const { store, session } = setup();
    store.save('user-a', 'Errors', { customConditions: [status4xx] });
    store.setDefault('user-a', 'set-1');
    expect(store.takeDefaultOnce('user-a')?.name).toBe('Errors');
    expect(store.takeDefaultOnce('user-a')).toBeNull();
    // Sign-out clears session storage, so the next sign-in applies it again.
    session.data.clear();
    expect(store.takeDefaultOnce('user-a')?.name).toBe('Errors');
    expect(store.takeDefaultOnce('user-b')).toBeNull();
    expect(store.takeDefaultOnce(null)).toBeNull();
  });

  it('refuses an unknown set as default', () => {
    const { store } = setup();
    store.setDefault('user-a', 'nope');
    expect(store.defaultId('user-a')).toBeNull();
  });

  it('ignores stored values it cannot use', () => {
    const { storage, env } = setup();
    storage.setItem(
      SAVED_FILTERS_STORAGE_KEY,
      JSON.stringify({
        users: {
          'user-a': {
            sets: [
              { id: 's1', name: 'Good', customConditions: [status4xx, { id: 'bad', type: 'nope' }], hiddenServices: [3, 'web'] },
              { id: 's2', name: '   ' },
              'junk',
            ],
            defaultId: 'gone',
          },
        },
      }),
    );
    const store = createSavedFilterStore(env);
    expect(store.list('user-a')).toEqual([{ id: 's1', name: 'Good', updatedAt: '', customConditions: [status4xx], hiddenServices: ['web'] }]);
    expect(store.defaultId('user-a')).toBeNull();
    storage.setItem(SAVED_FILTERS_STORAGE_KEY, 'not json');
    expect(createSavedFilterStore(env).list('user-a')).toEqual([]);
  });

  it('tells listeners about every change', () => {
    const { store } = setup();
    let calls = 0;
    const stop = store.subscribe(() => {
      calls += 1;
    });
    store.save('user-a', 'Errors', {});
    store.setDefault('user-a', 'set-1');
    stop();
    store.remove('user-a', 'set-1');
    expect(calls).toBe(2);
    expect(store.getVersion()).toBe(3);
  });

  it('works without storage', () => {
    const store = createSavedFilterStore({ storage: null, session: null });
    expect(store.save('user-a', 'Errors', {})).toMatchObject({ ok: true });
    expect(store.list('user-a')).toEqual([]);
  });
});
