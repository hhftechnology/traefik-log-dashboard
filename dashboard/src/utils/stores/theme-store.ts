// App-owned theme state. YADS components only read the theme from the DOM
// (class="dark" on <html>), and YADS ThemeControl reports the user's choice
// without touching the DOM, so the app keeps the preference, applies it and
// persists it to localStorage. "system" follows prefers-color-scheme.
import { useSyncExternalStore } from 'react';

export type ThemePreference = 'light' | 'dark' | 'system';
export type ResolvedTheme = 'light' | 'dark';

export interface ThemeSnapshot {
  theme: ThemePreference;
  resolvedTheme: ResolvedTheme;
}

// The product's YADS ramp and primary theme, set as data attributes on <html>.
// Owner approval point in T16.3: Stone with YADS's default primary until chosen.
export const THEME_NEUTRAL = 'stone';
export const THEME_PRIMARY: string | null = null;

export const THEME_STORAGE_KEY = 'tld-theme';
const DARK_QUERY = '(prefers-color-scheme: dark)';

export interface ThemeEnvironment {
  root: Pick<HTMLElement, 'classList' | 'style' | 'setAttribute' | 'removeAttribute'>;
  storage: Pick<Storage, 'getItem' | 'setItem'> | null;
  media: Pick<MediaQueryList, 'matches' | 'addEventListener' | 'removeEventListener'> | null;
}

const isPreference = (value: unknown): value is ThemePreference =>
  value === 'light' || value === 'dark' || value === 'system';

export function createThemeStore(env: ThemeEnvironment) {
  const listeners = new Set<() => void>();
  const read = (): ThemePreference => {
    try {
      const stored = env.storage?.getItem(THEME_STORAGE_KEY);
      return isPreference(stored) ? stored : 'system';
    } catch {
      return 'system';
    }
  };
  const resolve = (theme: ThemePreference): ResolvedTheme =>
    theme === 'system' ? (env.media?.matches ? 'dark' : 'light') : theme;

  let theme = read();
  let snapshot: ThemeSnapshot = { theme, resolvedTheme: resolve(theme) };

  const apply = () => {
    const next = { theme, resolvedTheme: resolve(theme) };
    if (next.theme !== snapshot.theme || next.resolvedTheme !== snapshot.resolvedTheme) snapshot = next;
    env.root.classList.toggle('dark', snapshot.resolvedTheme === 'dark');
    env.root.style.colorScheme = snapshot.resolvedTheme;
    env.root.setAttribute('data-neutral', THEME_NEUTRAL);
    if (THEME_PRIMARY) env.root.setAttribute('data-primary-theme', THEME_PRIMARY);
    else env.root.removeAttribute('data-primary-theme');
    for (const listener of listeners) listener();
  };
  const onSystemChange = () => {
    if (theme === 'system') apply();
  };

  return {
    getSnapshot: () => snapshot,
    subscribe(listener: () => void) {
      listeners.add(listener);
      return () => listeners.delete(listener);
    },
    setTheme(next: ThemePreference) {
      theme = next;
      try {
        env.storage?.setItem(THEME_STORAGE_KEY, next);
      } catch {
        // Storage can be unavailable (private windows); the choice still applies.
      }
      apply();
    },
    // Applies the stored preference and follows the system setting.
    start() {
      env.media?.addEventListener('change', onSystemChange);
      apply();
      return () => env.media?.removeEventListener('change', onSystemChange);
    },
  };
}

export type ThemeStore = ReturnType<typeof createThemeStore>;

let browserStore: ThemeStore | undefined;
export function themeStore(): ThemeStore {
  browserStore ??= createThemeStore({
    root: document.documentElement,
    storage: (() => {
      try {
        return window.localStorage;
      } catch {
        return null;
      }
    })(),
    media: typeof window.matchMedia === 'function' ? window.matchMedia(DARK_QUERY) : null,
  });
  return browserStore;
}

// Same shape as the old theme library's useTheme for the callers that still use it
// (DashboardHeader, the legacy map) until T16.4 and T18.3 move them to
// YADS ThemeControl.
export function useTheme() {
  const store = themeStore();
  const { theme, resolvedTheme } = useSyncExternalStore(store.subscribe, store.getSnapshot, store.getSnapshot);
  return { theme, resolvedTheme, setTheme: store.setTheme };
}
