import { get, set, del, keys, delMany } from 'idb-keyval';
import type { TraefikLog } from '@/utils/types';

/**
 * IndexedDB persistence layer for log data.
 * Survives full page reloads (unlike module-level memory or sessionStorage
 * which has a 5MB limit too small for thousands of parsed logs).
 */

// v4 keys carry the signed-in user, so one user's cached records can never be
// read for another, and v3's 'tld:logs:<agent>' keys are never read at all.
const IDB_KEY_PREFIX = 'tld:v4:logs:';
const IDB_APP_PREFIX = 'tld:';
const DEBOUNCE_MS = 2000;
const STALENESS_MS = 5 * 60 * 1000; // 5 minutes

interface PersistedLogData {
  logs: TraefikLog[];
  position: number;
  timestamp: number;
}

// ── Debounced save ──────────────────────────────────────────────────
let saveTimer: ReturnType<typeof setTimeout> | null = null;
let pendingSave: { agentId: string; logs: TraefikLog[]; position: number } | null = null;

// The user whose records may be cached; null while nobody is signed in, and
// then nothing is saved or read.
let namespace: string | null = null;

/** Set by the session store when a user signs in (id) or out (null). */
export function setLogNamespace(userId: string | null): void {
  if (userId !== namespace) {
    pendingSave = null;
    if (saveTimer) {
      clearTimeout(saveTimer);
      saveTimer = null;
    }
  }
  namespace = userId;
}

function flushPendingSave(): void {
  if (!pendingSave || namespace === null) return;
  const { agentId, logs, position } = pendingSave;
  pendingSave = null;

  const data: PersistedLogData = {
    logs,
    position,
    timestamp: Date.now(),
  };

  set(getKey(agentId), data).catch((err) => {
    console.warn('[log-persistence] Failed to save logs to IndexedDB:', err);
  });
}

function getKey(agentId: string): string {
  return `${IDB_KEY_PREFIX}${namespace}:${agentId}`;
}

/**
 * Deletes every record this app keeps in IndexedDB, v3's included: run on
 * sign-out and when the signed-in user changes.
 */
export async function clearAllLogCaches(): Promise<void> {
  pendingSave = null;
  if (saveTimer) {
    clearTimeout(saveTimer);
    saveTimer = null;
  }
  try {
    const all = await keys();
    const ours = all.filter((key) => typeof key === 'string' && key.startsWith(IDB_APP_PREFIX));
    if (ours.length > 0) await delMany(ours);
  } catch (err) {
    console.warn('[log-persistence] Failed to clear cached logs:', err);
  }
}

// ── Public API ──────────────────────────────────────────────────────

/**
 * Schedule a debounced save of logs to IndexedDB.
 * Writes at most every DEBOUNCE_MS milliseconds.
 */
export function saveLogsToIDB(agentId: string, logs: TraefikLog[], position: number): void {
  if (namespace === null) return;
  pendingSave = { agentId, logs, position };

  if (saveTimer) return; // Already scheduled

  saveTimer = setTimeout(() => {
    saveTimer = null;
    flushPendingSave();
  }, DEBOUNCE_MS);
}

/** Force an immediate save (e.g. on page unload). */
export function flushLogsToIDB(): void {
  if (saveTimer) {
    clearTimeout(saveTimer);
    saveTimer = null;
  }
  flushPendingSave();
}

/**
 * Load cached logs from IndexedDB.
 * Returns null if no data exists or if the data is malformed.
 */
export async function loadLogsFromIDB(
  agentId: string
): Promise<{ logs: TraefikLog[]; position: number; isStale: boolean } | null> {
  if (namespace === null) return null;
  try {
    const data = await get<PersistedLogData>(getKey(agentId));
    if (!data || !Array.isArray(data.logs)) return null;

    const isStale = Date.now() - data.timestamp > STALENESS_MS;

    return {
      logs: data.logs,
      position: data.position,
      isStale,
    };
  } catch (err) {
    console.warn('[log-persistence] Failed to load logs from IndexedDB:', err);
    return null;
  }
}

/** Remove cached logs for an agent (e.g., on agent deletion). */
export async function clearLogsFromIDB(agentId: string): Promise<void> {
  if (namespace === null) return;
  try {
    await del(getKey(agentId));
  } catch (err) {
    console.warn('[log-persistence] Failed to clear logs from IndexedDB:', err);
  }
}

/** Check if cached data exists without loading it all. */
export async function hasLogsInIDB(agentId: string): Promise<boolean> {
  if (namespace === null) return false;
  try {
    const data = await get<PersistedLogData>(getKey(agentId));
    return data != null && Array.isArray(data.logs) && data.logs.length > 0;
  } catch {
    return false;
  }
}

// ── Cleanup on page unload ──────────────────────────────────────────
if (typeof window !== 'undefined') {
  window.addEventListener('beforeunload', () => {
    flushLogsToIDB();
  });
}
