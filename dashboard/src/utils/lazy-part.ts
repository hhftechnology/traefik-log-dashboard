// `React.lazy` for the parts of the dashboard that load on their own, made
// steady against two ways such a load fails with nothing wrong in the page:
//
// - The person is already leaving. Firefox and Safari then stop the download
//   and report it as an error, so the old page flashed "Something went wrong"
//   on its way out. Nothing is said while the page is being left.
// - The dashboard was updated while the page was open, so the file it asks
//   for is gone. The page reloads itself, once, to get the new version.
//
// Any other failure is tried once more and then reaches the error boundary.
// Safari needs more than that: it remembers that a file failed and answers
// the next import of the same address from memory, even after a reload,
// without asking the server. So what failed is downloaded afresh, past the
// browser's cache, before the page reloads itself.
import { lazy, type ComponentType, type LazyExoticComponent } from 'react';

const RETRY_MS = 400;
/** Long enough for the next page to take over; a page that stays tries again after it. */
const LEAVING_MS = 10_000;
/** A second failure this soon after a reload is not cured by another one. */
const RELOAD_AGAIN_MS = 60_000;
const RELOADED_AT = 'tld-part-reload';

let leaving = false;
if (typeof window !== 'undefined') {
  window.addEventListener('beforeunload', () => (leaving = true));
  window.addEventListener('pagehide', () => (leaving = true));
  window.addEventListener('pageshow', () => (leaving = false));
}

const wait = (ms: number) => new Promise<void>((resolve) => setTimeout(resolve, ms));

/** Whether a reload may help: online, and not already tried just now. */
function mayReload(now: number): boolean {
  if (navigator.onLine === false) return false;
  try {
    if (now - Number(sessionStorage.getItem(RELOADED_AT) ?? 0) < RELOAD_AGAIN_MS) return false;
    sessionStorage.setItem(RELOADED_AT, String(now));
    return true;
  } catch {
    // Without storage a reload could repeat for ever.
    return false;
  }
}

/** Long enough to download a part again; a reload does not wait longer. */
const REPAIR_MS = 5_000;

/**
 * The address of the file a dynamic import asks for, read from the import
 * itself: Safari's error does not name it. Null when it can't be told.
 */
export function partAddress(load: () => Promise<unknown>, from: string = import.meta.url): string | null {
  const name = /\bimport\(\s*["'`]([^"'`$]+)["'`]/.exec(String(load))?.[1];
  if (!name || !/^[./]/.test(name)) return null;
  try {
    return new URL(name, from).href;
  } catch {
    return null;
  }
}

/** Downloads a part, and the files the page asked for with it, past the browser's cache. */
async function repair(address: string | null, pause: (ms: number) => Promise<void>): Promise<void> {
  if (typeof document === 'undefined') return;
  const files = new Set(address ? [address] : []);
  for (const link of document.querySelectorAll<HTMLLinkElement>('link[rel="modulepreload"], link[rel="preload"][as="script"]')) files.add(link.href);
  const downloads = [...files].map(async (file) => (await fetch(file, { cache: 'reload' })).arrayBuffer());
  await Promise.race([Promise.allSettled(downloads), pause(REPAIR_MS)]);
}

const failures = new WeakSet<object>();

/** Whether an error is a part that could not be downloaded: only a reload helps then. */
export function isPartFailure(error: unknown): boolean {
  return typeof error === 'object' && error !== null && failures.has(error);
}

/** The page is on its way to a reload, so a second failed part waits for it too. */
let reloading = false;

export interface LoadPartOptions {
  reload?: () => void;
  isLeaving?: () => boolean;
  pause?: (ms: number) => Promise<void>;
  refresh?: (address: string | null, pause: (ms: number) => Promise<void>) => Promise<void>;
}

/** Runs a dynamic import, waits out a page change, retries once, then reloads the page once. */
export async function loadPart<T>(
  load: () => Promise<T>,
  {
    reload = () => window.location.reload(),
    isLeaving = () => leaving,
    pause = wait,
    refresh = repair,
  }: LoadPartOptions = {},
): Promise<T> {
  try {
    return await load();
  } catch {
    // The retry below decides.
  }
  if (isLeaving()) {
    await pause(LEAVING_MS);
    // Still here, so the page was not left after all (a download, say).
    leaving = false;
  } else {
    await pause(RETRY_MS);
  }
  try {
    return await load();
  } catch (error) {
    if (!reloading) {
      await refresh(partAddress(load), pause);
    }
    if (!reloading) {
      if (!mayReload(Date.now())) {
        if (typeof error === 'object' && error !== null) failures.add(error);
        throw error;
      }
      reloading = true;
      reload();
    }
    return new Promise<T>(() => {});
  }
}

// eslint-disable-next-line @typescript-eslint/no-explicit-any -- the same bound React.lazy has
export function lazyPart<C extends ComponentType<any>>(load: () => Promise<{ default: C }>): LazyExoticComponent<C> {
  return lazy(() => loadPart(load));
}
