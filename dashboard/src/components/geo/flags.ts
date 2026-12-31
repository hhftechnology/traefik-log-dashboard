// The country flags (npm country-flag-icons, 3:2 SVG), in a chunk of their
// own that is fetched the first time a flag is drawn. Every flag then comes
// from memory as a data: image, so no row makes a request, nothing leaves
// the dashboard's own origin, and the ids inside one flag can't reach another.
import { useSyncExternalStore } from 'react';

type Flags = Readonly<Record<string, string>>;

let sources: Flags | null = null;
let loading: Promise<void> | null = null;
const urls = new Map<string, string>();
const listeners = new Set<() => void>();

/** Fetches the flags once; later calls share the first load, a failed one can be tried again. */
export function loadFlags(): Promise<void> {
  loading ??= import('country-flag-icons/string/3x2')
    .then((flags) => {
      sources = flags as unknown as Flags;
      for (const listener of listeners) listener();
    })
    .catch(() => {
      loading = null;
    });
  return loading;
}

/** The flag of an upper-case ISO 3166-1 alpha-2 code as an image address; null when there is none. */
export function flagUrl(code: string | null | undefined): string | null {
  if (!sources || !code || !/^[A-Z]{2}$/.test(code) || typeof sources[code] !== 'string') return null;
  const known = urls.get(code);
  if (known) return known;
  const url = `data:image/svg+xml,${encodeURIComponent(sources[code])}`;
  urls.set(code, url);
  return url;
}

function subscribe(listener: () => void): () => void {
  listeners.add(listener);
  void loadFlags();
  return () => listeners.delete(listener);
}

/** `flagUrl` for a component: null until the flags have arrived. */
export function useFlagUrl(code: string | null | undefined): string | null {
  return useSyncExternalStore(subscribe, () => flagUrl(code), () => null);
}
