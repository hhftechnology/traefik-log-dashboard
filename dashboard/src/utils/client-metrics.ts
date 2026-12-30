// Client rankings for a time range from the server's summaries
// (GET /metrics/clients, getClientMetrics), and the client addresses of the
// records this browser holds.
//
// The server's summaries keep no client address (owner decision P4), so its
// clientIps list is empty and uniqueClients is null. The addresses the
// clients section lists come from the live records, normalized the way the
// server reads them (ip-utils.ts, T14.3): a bare IPv6 address is never cut at
// its last colon (#232).
import { api, type Schemas } from '@/api/client';
import { normalizeIP } from '@/utils/utils/ip-utils';
import type { TraefikLog } from '@/utils/types';
import { countryName } from '@/utils/geography';
import type { TopList } from '@/utils/top-n';

export type ClientMetrics = Schemas['ClientMetrics'];

export interface ClientMetricsQuery {
  agentIds?: string[];
  from: string;
  to: string;
  top: number;
}

export type ClientMetricsFetcher = (query: ClientMetricsQuery, signal: AbortSignal) => Promise<ClientMetrics>;

export const fetchClientMetrics: ClientMetricsFetcher = (q, signal) => {
  const params = new URLSearchParams();
  for (const id of q.agentIds ?? []) params.append('agentId', id);
  params.set('from', q.from);
  params.set('to', q.to);
  params.set('top', String(q.top));
  return api<ClientMetrics>('GET', `/metrics/clients?${params.toString()}`, undefined, { signal });
};

/**
 * The client address of a record in its normalized form, or null. With
 * forwarded headers trusted, ClientHost can be a list; the first entry is
 * the client. ClientAddr (with its port) is the fallback.
 */
export function recordClientAddress(log: Pick<TraefikLog, 'ClientHost' | 'ClientAddr'>): string | null {
  const host = (log.ClientHost ?? '').split(',')[0];
  return normalizeIP(host) ?? normalizeIP(log.ClientAddr ?? '');
}

export interface LiveAddresses {
  /** Addresses largest first, ties in address order. */
  items: { address: string; requests: number }[];
  /** Records with no readable client address (a host name, nothing at all). */
  unreadable: number;
  /** Every record counted. */
  records: number;
}

export function liveClientAddresses(logs: readonly Pick<TraefikLog, 'ClientHost' | 'ClientAddr'>[]): LiveAddresses {
  const counts = new Map<string, number>();
  let unreadable = 0;
  for (const log of logs) {
    const address = recordClientAddress(log);
    if (address === null) {
      unreadable += 1;
      continue;
    }
    counts.set(address, (counts.get(address) ?? 0) + 1);
  }
  const items = [...counts]
    .map(([address, requests]) => ({ address, requests }))
    .sort((a, b) => b.requests - a.requests || (a.address < b.address ? -1 : a.address > b.address ? 1 : 0));
  return { items, unreadable, records: logs.length };
}

/** Country keys as names: "Germany (DE)", "Private network", "Unknown location". */
export function namedCountries(list: TopList): TopList {
  return {
    ...list,
    items: list.items.map((item) => ({
      ...item,
      key:
        item.key === 'private'
          ? 'Private network'
          : item.key === 'unknown'
            ? 'Unknown location'
            : /^[A-Z]{2}$/.test(item.key)
              ? `${countryName(item.key)} (${item.key})`
              : item.key,
    })),
  };
}
