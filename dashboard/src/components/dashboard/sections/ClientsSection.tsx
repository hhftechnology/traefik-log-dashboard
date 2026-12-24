'use client';

// Clients: client IPs, hosts, addresses and user agents as ranked bars with
// an "Other" row, so each list adds up to the requests it was counted from.
// Until T17.3 moves this section onto server summaries, those counts come
// from the records the browser holds, and the cards say so.
import { memo, useMemo } from 'react';
import { Users, Globe, Network, Monitor } from 'lucide-react';
import { Card, CardContent, CardHeader, CardTitle } from '@/components/layout/SectionCard';
import { Tabs } from '@/yads/components/Tabs';
import BarChart, { type BarDatum } from '@/components/charts/BarChart';
import { DashboardMetrics } from '@/utils/types';

interface ClientsSectionProps {
  metrics: DashboardMetrics;
}

const SHOWN = 12;
const AGENTS_SHOWN = 10;

interface Breakdown {
  rows: BarDatum[];
  other: { label: string; value: number };
  total: number;
}

/** The first n of a list as bars, and everything after them as Other. */
function breakdown(items: { key: string; count: number }[], n: number, noun: string): Breakdown {
  const rows = items.slice(0, n).map((item) => ({ key: item.key, value: item.count }));
  const rest = items.slice(n);
  const other = rest.reduce((sum, item) => sum + item.count, 0);
  const total = items.reduce((sum, item) => sum + item.count, 0);
  return { rows, other: { label: `Other (${rest.length} ${noun})`, value: other }, total };
}

function ClientList({ data, label, keyHeader, empty, mono = false }: { data: Breakdown; label: string; keyHeader: string; empty: string; mono?: boolean }) {
  if (data.rows.length === 0) return <p className="text-sm text-muted-foreground text-center py-8">{empty}</p>;
  return (
    <BarChart
      label={label}
      rows={data.rows}
      other={data.other}
      total={data.total}
      unit="requests"
      keyHeader={keyHeader}
      mono={mono}
      testId="clients"
    />
  );
}

function ClientsSection({ metrics }: ClientsSectionProps) {
  const ips = useMemo(() => breakdown(metrics.topClientIPs.map((c) => ({ key: c.ip, count: c.count })), SHOWN, 'addresses'), [metrics.topClientIPs]);
  const hosts = useMemo(() => breakdown(metrics.topRequestHosts.map((h) => ({ key: h.host, count: h.count })), SHOWN, 'hosts'), [metrics.topRequestHosts]);
  const addresses = useMemo(
    () => breakdown(metrics.topRequestAddresses.map((a) => ({ key: a.addr, count: a.count })), SHOWN, 'addresses'),
    [metrics.topRequestAddresses],
  );
  const agents = useMemo(
    () => breakdown(metrics.userAgents.map((ua) => ({ key: ua.browser, count: ua.count })), AGENTS_SHOWN, 'user agents'),
    [metrics.userAgents],
  );

  return (
    <div className="space-y-6">
      <Card className="hover:shadow-md transition-shadow">
        <CardHeader className="pb-2">
          <CardTitle className="text-sm font-semibold uppercase tracking-wide">Client Analysis</CardTitle>
          <p className="text-xs text-muted-foreground mt-1">Counted from the records loaded in this browser.</p>
        </CardHeader>
        <CardContent>
          <Tabs defaultValue="ips" className="w-full">
            <Tabs.List className="grid w-full grid-cols-3">
              <Tabs.Tab value="ips" aria-label="Client IPs" className="gap-2">
                <Users className="h-4 w-4" />
                <span className="hidden sm:inline">Client IPs</span>
              </Tabs.Tab>
              <Tabs.Tab value="hosts" aria-label="Hosts" className="gap-2">
                <Globe className="h-4 w-4" />
                <span className="hidden sm:inline">Hosts</span>
              </Tabs.Tab>
              <Tabs.Tab value="addresses" aria-label="Addresses" className="gap-2">
                <Network className="h-4 w-4" />
                <span className="hidden sm:inline">Addresses</span>
              </Tabs.Tab>
            </Tabs.List>

            <Tabs.Panel value="ips" className="mt-4">
              <ClientList data={ips} label="Client IPs, largest first" keyHeader="Client IP" empty="No client IP data available" mono />
            </Tabs.Panel>
            <Tabs.Panel value="hosts" className="mt-4">
              <ClientList data={hosts} label="Hosts, largest first" keyHeader="Host" empty="No host data available" />
            </Tabs.Panel>
            <Tabs.Panel value="addresses" className="mt-4">
              <ClientList data={addresses} label="Addresses, largest first" keyHeader="Address" empty="No address data available" mono />
            </Tabs.Panel>
          </Tabs>
        </CardContent>
      </Card>

      <Card className="hover:shadow-md transition-shadow">
        <CardHeader className="flex flex-row items-center justify-between space-y-0 pb-2">
          <CardTitle className="text-sm font-semibold uppercase tracking-wide">User Agents</CardTitle>
          <Monitor className="h-5 w-5 text-primary" />
        </CardHeader>
        <CardContent>
          <ClientList data={agents} label="User agents, largest first" keyHeader="User agent" empty="No user agent data available" />
        </CardContent>
      </Card>
    </div>
  );
}

export default memo(ClientsSection);
