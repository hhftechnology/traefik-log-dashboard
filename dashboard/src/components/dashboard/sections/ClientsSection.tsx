'use client';

// Clients: who sent the requests of the selected range. User agents,
// countries and hosts are ranked from the server's summaries
// (getClientMetrics, getTrafficMetrics), each with an "Other" row, so every
// list adds up to the range's requests, not only to the records this browser
// holds (issue 188).
//
// The server's summaries keep no client address (owner decision P4), so the
// address list is counted from the live records in this browser and says
// so. Each address is shown in full as the server reads it; an IPv6 address
// is never cut at its last colon (issue 232).
import { memo, useMemo, useSyncExternalStore } from 'react';
import { Globe, MapPin, Monitor, Users } from 'lucide-react';
import { Icon } from '@/yads/components/Icon';
import { Card, CardContent, CardHeader, CardTitle } from '@/components/layout/SectionCard';
import { Table, type TableColumn } from '@/yads/components/Table';
import { formatFullNumber } from '@/yads/components/Chart';
import TimeRangeControl from '@/components/dashboard/TimeRangeControl';
import SummaryStatus from '@/components/dashboard/SummaryStatus';
import CountryFlag from '@/components/geo/CountryFlag';
import ClientAddress from '@/components/dashboard/cards/ClientAddress';
import { Ranking } from '@/components/dashboard/sections/TrafficSection';
import type { ClientMetricsState } from '@/hooks/useClientMetrics';
import type { SummaryRange, SummaryState } from '@/hooks/useSummaries';
import { liveClientAddresses, namedCountries, type ClientMetrics } from '@/utils/client-metrics';
import type { ExploreFilters } from '@/utils/explore';
import type { TopList } from '@/utils/top-n';
import type { TraefikLog } from '@/utils/types';
import { selectionStore, useSelected } from '@/utils/stores/selection-store';
import { locationCache } from '@/utils/stores/location-cache';

export interface ClientsSectionProps {
  clients: ClientMetricsState;
  /** The overview and traffic summaries, for the host ranking. */
  summary: SummaryState;
  range: SummaryRange;
  onRangeChange: (range: SummaryRange) => void;
  /** Rows a ranking shows before "Other" (runtime config trafficTopItemsLimit). */
  topItemsLimit: number;
  /** The live records this browser holds, for the address list. */
  liveLogs: readonly Pick<TraefikLog, 'ClientHost' | 'ClientAddr'>[];
  /** Opens the request explorer from the host ranking. */
  onExplore?: (filters: ExploreFilters) => void;
}

interface AddressRow {
  key: string;
  address: string | null;
  label: string;
  requests: number;
}

function LiveAddresses({ logs, limit }: { logs: ClientsSectionProps['liveLogs']; limit: number }) {
  const live = useMemo(() => liveClientAddresses(logs), [logs]);
  // An address's country comes from the places the log table already looked
  // up this session; this list asks for none, so with none there is no flag.
  useSyncExternalStore(locationCache.subscribe, locationCache.getVersion, locationCache.getVersion);
  const located = live.items.some((item) => locationCache.get(item.address));
  const countryOf = (address: string) => (located ? (locationCache.get(address)?.countryCode ?? null) : undefined);
  const shown = live.items.slice(0, limit);
  const rest = live.items.slice(limit);
  const rows: AddressRow[] = shown.map((item) => ({ key: item.address, address: item.address, label: item.address, requests: item.requests }));
  if (rest.length > 0) {
    rows.push({
      key: 'other',
      address: null,
      label: `Other (${rest.length} addresses)`,
      requests: rest.reduce((sum, item) => sum + item.requests, 0),
    });
  }
  if (live.unreadable > 0) rows.push({ key: 'unreadable', address: null, label: 'No IP address', requests: live.unreadable });

  const columns: TableColumn<AddressRow>[] = [
    {
      key: 'label',
      header: 'Client address',
      renderCell: (row) => (row.address ? <ClientAddress address={row.address} countryCode={countryOf(row.address)} /> : <span className="text-content-subtle">{row.label}</span>),
    },
    { key: 'requests', header: 'Records', numeric: true, align: 'right', renderCell: (row) => formatFullNumber(row.requests) },
    {
      key: 'share',
      header: 'Share of loaded',
      numeric: true,
      align: 'right',
      renderCell: (row) => (live.records > 0 ? `${((row.requests / live.records) * 100).toFixed(1)}%` : '—'),
    },
  ];

  return (
    <Card role="group" aria-label="Client addresses">
      <CardHeader className="flex flex-row items-start justify-between space-y-0 pb-2">
        <div>
          <CardTitle>Client addresses</CardTitle>
          <p className="mt-1 text-sm text-content-subtle" data-testid="client-addresses-summary">
            Counted from the {formatFullNumber(live.records)} records loaded in this browser. The server&apos;s summaries keep no client addresses.
          </p>
        </div>
        <Icon icon={Users} size="large" className="text-action-primary-background" />
      </CardHeader>
      <CardContent>
        {rows.length === 0 ? (
          <p className="text-sm text-content-subtle text-center py-8">No records loaded yet</p>
        ) : (
          <div className="max-h-96 overflow-auto">
            <Table label="Client addresses, largest first" columns={columns} data={rows} idKey="key" density="compact" />
          </div>
        )}
      </CardContent>
    </Card>
  );
}

interface ServerFiguresProps extends Pick<ClientsSectionProps, 'topItemsLimit' | 'onExplore'> {
  data: ClientMetrics;
  hosts: TopList | null;
}

function ServerFigures({ data, hosts, topItemsLimit, onExplore }: ServerFiguresProps) {
  const total = data.totals.requests;
  const countries = useMemo(() => namedCountries(data.top.countries), [data.top.countries]);
  // The country ranking shares the dashboard's selection with the geography
  // table and map (D#184); its rows are named, so codes are looked up by row.
  const country = useSelected('country');
  const codeOf = useMemo(() => {
    const codes = new Map<string, string>();
    data.top.countries.items.forEach((item, i) => {
      if (/^[A-Z]{2}$/.test(item.key)) codes.set(countries.items[i].key, item.key);
    });
    return codes;
  }, [data.top.countries, countries]);
  const countryKey = useMemo(() => {
    for (const [key, code] of codeOf) if (code === country) return key;
    return null;
  }, [codeOf, country]);
  return (
    <>
      <div className="grid grid-cols-1 gap-4 sm:grid-cols-2" data-testid="clients-totals">
        <Card className="p-4" role="group" aria-label="Requests in range">
          <p className="text-sm text-content-subtle">Requests</p>
          <p className="text-2xl font-semibold tabular-nums">{total === null ? 'Not known' : formatFullNumber(total)}</p>
        </Card>
        <Card className="p-4" role="group" aria-label="Distinct clients">
          <p className="text-sm text-content-subtle">Distinct clients</p>
          <p className="text-2xl font-semibold tabular-nums">
            {data.totals.uniqueClients === null ? 'Not counted' : formatFullNumber(data.totals.uniqueClients)}
          </p>
        </Card>
      </div>
      <div className="grid grid-cols-1 lg:grid-cols-2 gap-4">
        <Ranking title="User agents" keyHeader="User agent" noun="user agents" icon={Monitor} list={data.top.userAgents} limit={topItemsLimit} rangeTotal={total} />
        <Ranking
          title="Countries"
          keyHeader="Country"
          noun="locations"
          icon={MapPin}
          list={countries}
          limit={topItemsLimit}
          rangeTotal={total}
          selection={countryKey}
          mark={(key) => <CountryFlag code={codeOf.get(key)} />}
          onSelect={(key) => selectionStore.select({ country: key === null ? null : codeOf.get(key) ?? null })}
        />
        {hosts && <Ranking title="Hosts" keyHeader="Host" noun="hosts" icon={Globe} list={hosts} limit={topItemsLimit} rangeTotal={total} facet="host" onExplore={onExplore} />}
        {data.top.clientIps.items.length > 0 && (
          <Ranking title="Client IPs" keyHeader="Client IP" noun="addresses" icon={Users} list={data.top.clientIps} limit={topItemsLimit} rangeTotal={total} mono />
        )}
      </div>
    </>
  );
}

function ClientsSection({ clients, summary, range, onRangeChange, topItemsLimit, liveLogs, onExplore }: ClientsSectionProps) {
  const { data, loading, error, reload } = clients;
  const hosts = summary.data?.traffic.top.hosts ?? null;
  return (
    <section className="space-y-4" aria-labelledby="clients-heading">
      <header className="flex flex-col gap-3 md:flex-row md:items-start md:justify-between">
        <h2 id="clients-heading" className="text-base font-semibold">Clients</h2>
        <TimeRangeControl value={range} onChange={onRangeChange} interval={data?.interval ?? null} />
      </header>
      {data ? <ServerFigures data={data} hosts={hosts} topItemsLimit={topItemsLimit} onExplore={onExplore} /> : <SummaryStatus tab="clients" loading={loading} error={error} onRetry={reload} />}
      <LiveAddresses logs={liveLogs} limit={topItemsLimit} />
    </section>
  );
}

export default memo(ClientsSection);
