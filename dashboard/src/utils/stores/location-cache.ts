// The place of each client address, from the server's GeoIP lookup
// (POST /geography/lookup, lookupGeography): asked once per address,
// up to 100 addresses a call and one call at a time, and kept for the
// session so the country and city columns of the log table (#97) don't
// ask again on every render. Cleared on sign-out.
import { api, type Schemas } from '@/api/client';

type LookupItem = Schemas['GeoLookupResult']['items'][number];

export interface Place {
  kind: LookupItem['kind'];
  countryCode: string | null;
  city: string | null;
}

const BATCH = 100;
/** Addresses kept; the oldest go first. */
const MAX_ENTRIES = 20_000;

/**
 * The client address of a record, without a port or brackets, or null. With
 * forwarded headers trusted, clientHost can be a list; the first is the client.
 */
export function clientAddressOf(clientHost: string | null | undefined, clientAddr?: string | null): string | null {
  const host = (clientHost ?? '').split(',')[0].trim();
  let value = host || (clientAddr ?? '').trim();
  if (!value) return null;
  const bracketed = /^\[([^\]]+)\](?::\d+)?$/.exec(value);
  if (bracketed) value = bracketed[1];
  else if (/^\d{1,3}(\.\d{1,3}){3}:\d+$/.test(value)) value = value.replace(/:\d+$/, '');
  if (/^\d{1,3}(\.\d{1,3}){3}$/.test(value) || (value.includes(':') && /^[0-9a-fA-F:.]+$/.test(value))) return value;
  return null;
}

export interface LocationCacheEnv {
  lookup: (addresses: string[]) => Promise<LookupItem[]>;
}

export function createLocationCache(env: LocationCacheEnv) {
  const places = new Map<string, Place>();
  const asked = new Set<string>();
  const queue: string[] = [];
  const listeners = new Set<() => void>();
  let version = 0;
  let running = false;
  let generation = 0;

  const notify = () => {
    version += 1;
    for (const listener of listeners) listener();
  };

  async function drain() {
    if (running) return;
    running = true;
    const mine = generation;
    try {
      while (queue.length > 0 && mine === generation) {
        const batch = queue.splice(0, BATCH);
        try {
          const items = await env.lookup(batch);
          if (mine !== generation) return;
          for (const item of items) {
            places.set(item.address, { kind: item.kind, countryCode: item.countryCode, city: item.city });
          }
          while (places.size > MAX_ENTRIES) {
            const oldest = places.keys().next().value as string;
            places.delete(oldest);
            asked.delete(oldest);
          }
          notify();
        } catch {
          // Lookups are a nicety: a failure leaves those addresses unknown,
          // and they are not asked for again this session.
        }
      }
    } finally {
      running = false;
    }
  }

  return {
    getVersion: () => version,
    subscribe(listener: () => void) {
      listeners.add(listener);
      return () => {
        listeners.delete(listener);
      };
    },
    get: (address: string | null): Place | undefined => (address ? places.get(address) : undefined),
    /** Queues the addresses never asked for; resolves when the queue is empty. */
    ensure(addresses: Iterable<string>): Promise<void> {
      for (const address of addresses) {
        if (asked.has(address)) continue;
        asked.add(address);
        queue.push(address);
      }
      return drain();
    },
    clear() {
      generation += 1;
      places.clear();
      asked.clear();
      queue.length = 0;
      notify();
    },
  };
}

export type LocationCache = ReturnType<typeof createLocationCache>;

export const locationCache = createLocationCache({
  lookup: async (addresses) => (await api<Schemas['GeoLookupResult']>('POST', '/geography/lookup', { addresses })).items,
});
