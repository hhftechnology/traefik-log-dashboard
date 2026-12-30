// One reset for every piece of client state that can hold a user's data:
// module stores, browser storage and the IndexedDB record cache. Sign-out,
// a lost session and an account change run it, so the next user never sees
// the previous user's agents, records, counts or settings.
//
// The theme choice and the YADS preferences stay: they are this browser's,
// not the account's. Display preferences, log table choices and saved
// filter sets stay too: they are kept per user id, so the next user gets
// their own.
import { agentStore } from './agent-store';
import { logStore } from './log-store';
import { clearAllLogCaches } from './log-persistence';
import { locationCache } from './location-cache';
import { selectionStore } from './selection-store';
import { THEME_STORAGE_KEY } from './theme-store';
import { PREFERENCES_STORAGE_KEY } from './preferences-store';
import { TABLE_PREFS_STORAGE_KEY } from './table-prefs-store';
import { SAVED_FILTERS_STORAGE_KEY } from './saved-filter-store';

/** Browser storage keys kept on sign-out: the browser's own, and choices kept per user id. */
const KEEP_KEYS = new Set([THEME_STORAGE_KEY, PREFERENCES_STORAGE_KEY, TABLE_PREFS_STORAGE_KEY, SAVED_FILTERS_STORAGE_KEY]);

function isAppKey(key: string): boolean {
  return key.startsWith('tld') || key.startsWith('traefik-');
}

function clearStorage(storage: Storage | undefined): void {
  if (!storage) return;
  try {
    const doomed: string[] = [];
    for (let i = 0; i < storage.length; i += 1) {
      const key = storage.key(i);
      if (key && isAppKey(key) && !KEEP_KEYS.has(key)) doomed.push(key);
    }
    for (const key of doomed) storage.removeItem(key);
  } catch {
    // Storage can be unavailable (private windows); nothing was kept there.
  }
}

export async function resetClientState(): Promise<void> {
  agentStore.reset();
  logStore.forgetAll();
  locationCache.clear();
  selectionStore.reset();
  // Alert rules, webhooks and notification history live only in
  // localStorage ('tld-alerts', 'tld-webhooks', 'tld-notifications'), and the
  // filter settings under 'traefik-filter-settings'; clearStorage drops them.
  clearStorage(typeof localStorage === 'undefined' ? undefined : localStorage);
  clearStorage(typeof sessionStorage === 'undefined' ? undefined : sessionStorage);
  await clearAllLogCaches();
}
