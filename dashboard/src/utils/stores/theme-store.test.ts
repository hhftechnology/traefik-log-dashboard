// @vitest-environment node
import { describe, expect, it } from 'vitest';
import { createThemeStore, THEME_STORAGE_KEY, type ThemeEnvironment } from './theme-store';

function fakeEnvironment(stored: string | null, systemDark = false) {
  const classes = new Set<string>();
  const attributes = new Map<string, string>();
  const storage = new Map<string, string>(stored === null ? [] : [[THEME_STORAGE_KEY, stored]]);
  let onChange: (() => void) | undefined;
  const media = {
    matches: systemDark,
    addEventListener: (_: string, listener: () => void) => (onChange = listener),
    removeEventListener: () => (onChange = undefined),
  };
  const env = {
    root: {
      classList: {
        toggle: (name: string, force?: boolean) => (force ? classes.add(name) : classes.delete(name), !!force),
      },
      style: { colorScheme: '' },
      setAttribute: (name: string, value: string) => attributes.set(name, value),
      removeAttribute: (name: string) => attributes.delete(name),
    },
    storage: { getItem: (key: string) => storage.get(key) ?? null, setItem: (key: string, value: string) => storage.set(key, value) },
    media,
  } as unknown as ThemeEnvironment;
  const setSystemDark = (dark: boolean) => {
    media.matches = dark;
    onChange?.();
  };
  return { env, classes, attributes, storage, setSystemDark, root: env.root as unknown as { style: { colorScheme: string } } };
}

describe('theme store', () => {
  it('follows the system setting when nothing is stored', () => {
    const fake = fakeEnvironment(null, true);
    const store = createThemeStore(fake.env);
    store.start();
    expect(store.getSnapshot()).toEqual({ theme: 'system', resolvedTheme: 'dark' });
    expect(fake.classes.has('dark')).toBe(true);
    expect(fake.root.style.colorScheme).toBe('dark');
    fake.setSystemDark(false);
    expect(store.getSnapshot().resolvedTheme).toBe('light');
    expect(fake.classes.has('dark')).toBe(false);
  });

  it('applies and persists an explicit choice, and ignores the system then', () => {
    const fake = fakeEnvironment(null, false);
    const store = createThemeStore(fake.env);
    store.start();
    let notified = 0;
    store.subscribe(() => notified++);
    store.setTheme('dark');
    expect(fake.classes.has('dark')).toBe(true);
    expect(fake.storage.get(THEME_STORAGE_KEY)).toBe('dark');
    expect(notified).toBe(1);
    fake.setSystemDark(false);
    expect(fake.classes.has('dark')).toBe(true);
  });

  it('restores the stored choice on start, as after a reload', () => {
    const fake = fakeEnvironment('dark');
    const store = createThemeStore(fake.env);
    store.start();
    expect(store.getSnapshot()).toEqual({ theme: 'dark', resolvedTheme: 'dark' });
    expect(fake.classes.has('dark')).toBe(true);
  });

  it('ignores an unknown stored value and sets the neutral ramp', () => {
    const fake = fakeEnvironment('purple');
    const store = createThemeStore(fake.env);
    store.start();
    expect(store.getSnapshot().theme).toBe('system');
    expect(fake.attributes.get('data-neutral')).toBe('stone');
  });

  it('keeps the same snapshot object while nothing changes', () => {
    const store = createThemeStore(fakeEnvironment('light').env);
    store.start();
    const first = store.getSnapshot();
    store.setTheme('light');
    expect(store.getSnapshot()).toBe(first);
  });
});
