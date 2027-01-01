'use client';

import { Suspense, useCallback, useMemo, useState } from 'react';
import { lazyPart } from '@/utils/lazy-part';
import { Tabs } from '@/yads/components/Tabs';
import { SectionSkeleton } from './SectionSkeleton';
import { TraefikLog } from '@/utils/types';
import { deriveGeoDiagnostic, loadGeoStatus, useGeoStatus } from '@/hooks/useGeoLocation';
import { useGeoAddressSync, useGeoDrill } from '@/hooks/useGeoDrill';
import type { GeoBy } from '@/utils/geo-drill';
import { useGeography } from '@/hooks/useGeography';
import { useClientMetrics } from '@/hooks/useClientMetrics';
import { useSession } from '@/hooks/useSession';
import { hasPermission } from '@/utils/stores/session-store';
import { useSystemStats } from '@/hooks/useSystemStats';
import { useConfig } from '@/utils/contexts/ConfigContext';
import { recentErrors } from '@/utils/utils/metric-calculator';
import { sortLogsByTime } from '@/utils/utils/log-utils';
import { useSummaries, type SummaryRange, type SummaryState } from '@/hooks/useSummaries';
import { useDashboardView, type DashboardView } from '@/hooks/useDashboardView';
import { fetchDemoAccessLogs } from '@/utils/demo-access-logs';
import type { DashboardTab } from '@/utils/explore';
import { fetchDemoSummaries } from '@/utils/demo-summaries';
import { fetchDemoClients, fetchDemoGeography, loadDemoGeoStatus } from '@/utils/demo-geography';
import { demoDrillFetchers, demoSpreadFetcher } from '@/utils/demo-geo-drill';
import {
  LayoutDashboard,
  Route,
  Users,
  Globe,
  Cpu,
  FileText,
} from 'lucide-react';

// Lazy load section components
const OverviewSection = lazyPart(() => import('./sections/OverviewSection'));
const TrafficSection = lazyPart(() => import('./sections/TrafficSection'));
const ClientsSection = lazyPart(() => import('./sections/ClientsSection'));
const GeographySection = lazyPart(() => import('./sections/GeographySection'));
const SystemSection = lazyPart(() => import('./sections/SystemSection'));
const LogsSection = lazyPart(() => import('./sections/LogsSection'));
const ExplorePanel = lazyPart(() => import('./explore/ExplorePanel'));
const GeoWhereFrom = lazyPart(() => import('./cards/GeoWhereFrom'));

interface TabbedDashboardProps {
  logs: TraefikLog[];
  // The four below fed the browser's location lookups, which are gone
  // (T17.3); they are still passed until the filter work (T17.7) stops.
  totalLogs?: number;
  filteredCount?: number;
  hideInternalTraffic?: boolean;
  onShowInternalTraffic?: () => void;
  demoMode?: boolean;
  agentId?: string;
}

interface RangedPanelProps {
  agentId?: string;
  range: SummaryRange;
  onRangeChange: (range: SummaryRange) => void;
  demoMode: boolean;
  refreshMs: number;
}

// The clients and geography panels read their own server answers. A tab's
// panel is mounted only while the tab is open, so a closed tab reads nothing.
function ClientsPanel({ summary, topItemsLimit, logs, onExplore, ...p }: RangedPanelProps & {
  summary: SummaryState;
  topItemsLimit: number;
  logs: TraefikLog[];
  onExplore: DashboardView['explore'];
}) {
  const clients = useClientMetrics({
    agentId: p.agentId,
    range: p.range,
    refreshMs: p.refreshMs,
    fetcher: p.demoMode ? fetchDemoClients : undefined,
  });
  return (
    <ClientsSection
      clients={clients}
      summary={summary}
      range={p.range}
      onRangeChange={p.onRangeChange}
      topItemsLimit={topItemsLimit}
      liveLogs={logs}
      onExplore={onExplore}
    />
  );
}

interface GeographyPanelProps extends RangedPanelProps {
  featureEnabled: boolean;
  view: Pick<DashboardView, 'geo' | 'setGeo' | 'reach' | 'setReach' | 'explore'>;
}

function GeographyPanel({ featureEnabled, view, ...p }: GeographyPanelProps) {
  const user = useSession().user;
  const allowed = p.demoMode || hasPermission(user, 'geography:read');
  const geography = useGeography({
    agentId: p.agentId,
    range: p.range,
    refreshMs: p.refreshMs,
    fetcher: p.demoMode ? fetchDemoGeography : undefined,
    enabled: allowed,
  });
  const status = useGeoStatus(p.demoMode ? loadDemoGeoStatus : loadGeoStatus, allowed);
  const { config } = useConfig();
  const drill = useGeoDrill({
    agentId: p.agentId,
    range: p.range,
    refreshMs: p.refreshMs,
    // The demo page shows the drill-down with made-up places (T27.8).
    breakdown: p.demoMode || config.geoBreakdown,
    cities: p.demoMode || config.geoCities,
    enabled: allowed,
    fetchers: p.demoMode ? demoDrillFetchers : undefined,
    urlKey: view.geo,
    setUrlKey: view.setGeo,
  });
  const { setReach, explore } = view;
  const onWhereFrom = useCallback((by: GeoBy, name: string) => setReach({ by, name }), [setReach]);
  const closeWhereFrom = useCallback(() => setReach(null), [setReach]);
  const openRequests = useCallback((by: GeoBy, name: string) => explore({ [by]: name }), [explore]);
  const { setPath } = drill;
  const pickCountry = useCallback((code: string | null) => setPath(code ? { country: code } : {}), [setPath]);
  const whereFrom =
    allowed && view.reach && drill.breakdown ? (
      <Suspense fallback={null}>
        <GeoWhereFrom
          reach={view.reach}
          agentId={p.agentId}
          range={p.range}
          refreshMs={p.refreshMs}
          cities={drill.cities}
          fetcher={p.demoMode ? demoSpreadFetcher : undefined}
          onClose={closeWhereFrom}
          onSelectCountry={pickCountry}
          onOpenRequests={openRequests}
        />
      </Suspense>
    ) : null;
  const diagnostic = deriveGeoDiagnostic({ featureEnabled, status: status.data ?? null, summary: geography.data });
  return (
    <GeographySection
      geography={geography}
      range={p.range}
      onRangeChange={p.onRangeChange}
      diagnostic={diagnostic}
      denied={!allowed}
      drill={drill}
      onWhereFrom={onWhereFrom}
      whereFrom={whereFrom}
    />
  );
}

export default function TabbedDashboard({
  logs,
  demoMode = false,
  agentId,
}: TabbedDashboardProps) {
  const { config } = useConfig();
  const systemStats = useSystemStats(demoMode);

  // Overview and traffic read the server's summaries for a time range, so
  // their totals don't depend on how many records the browser holds. The
  // demo page has no session and reads made-up summaries instead.
  const view = useDashboardView();
  const { tab, range, exploring, filters, setTab, setRange, explore, setReach } = view;
  // The Geography place in the address follows the shared country
  // selection, and the other way round, whichever tab is open.
  useGeoAddressSync(view.geo, view.setGeo);
  // Where-from on the Traffic rankings needs the geography breakdown and
  // the permission to read it, or the link would lead to a locked tab.
  const sessionUser = useSession().user;
  const canReadGeography = demoMode || hasPermission(sessionUser, 'geography:read');
  const whereFrom = canReadGeography && (demoMode || (config.geography && config.geoBreakdown)) ? setReach : undefined;
  // Kept mounted once opened, so it can slide away before it goes.
  const [explored, setExplored] = useState(exploring);
  if (exploring && !explored) setExplored(true);
  const refreshMs = Math.max(config.refreshIntervalMs, 15_000);
  const summary = useSummaries({
    agentId,
    range,
    fetcher: demoMode ? fetchDemoSummaries : undefined,
    refreshMs,
  });
  const topItemsLimit = Math.max(3, config.trafficTopItemsLimit || 10);

  // Records for the sections that read the browser's records (the clients
  // section's address list, logs) and for the live feed.
  const sortedLogs = useMemo(() => {
    // The log store already keeps only the user's row limit (T17.4).
    return sortLogsByTime(logs);
  }, [logs]);

  // The sections read only the records and the recent errors; the other
  // figures come from the server's summaries. This runs on every stream
  // update, so nothing else is derived here (T18.5).
  const recent = useMemo(() => recentErrors(sortedLogs), [sortedLogs]);
  const metrics = { logs: sortedLogs, errors: recent };

  const tabs = [
    { id: 'overview', label: 'Overview', icon: LayoutDashboard },
    { id: 'traffic', label: 'Traffic', icon: Route },
    { id: 'clients', label: 'Clients', icon: Users },
    { id: 'geography', label: 'Geography', icon: Globe },
    { id: 'system', label: 'System', icon: Cpu },
    { id: 'logs', label: 'Logs', icon: FileText },
  ];

  const showServices = useCallback(() => setTab('traffic'), [setTab]);
  // On a phone the strip scrolls; a tab opened from the URL may start out of view.
  const showActiveTab = useCallback(
    (list: HTMLDivElement | null) => {
      const active = list?.querySelector<HTMLElement>(`[role="tab"][aria-selected="true"]`);
      if (list && active) list.scrollLeft = active.offsetLeft - (list.clientWidth - active.offsetWidth) / 2;
    },
    // tab isn't read, but a new callback runs again when it changes.
    [tab],
  );

  return (
    <div className="space-y-4">
      <Tabs value={tab} onValueChange={(next) => setTab(next as DashboardTab)} className="w-full">
        <Tabs.List ref={showActiveTab} aria-label="Dashboard sections" className="w-full justify-start overflow-x-auto flex-nowrap">
          {tabs.map((item) => (
            <Tabs.Tab key={item.id} value={item.id} startIcon={item.icon}>
              {item.label}
            </Tabs.Tab>
          ))}
        </Tabs.List>

        <Tabs.Panel value="overview" className="mt-4">
          <Suspense fallback={<SectionSkeleton tab="overview" />}>
            <OverviewSection
              summary={summary}
              range={range}
              onRangeChange={setRange}
              topItemsLimit={topItemsLimit}
              liveLogs={metrics.logs}
              onExplore={explore}
              onShowServices={showServices}
            />
          </Suspense>
        </Tabs.Panel>

        <Tabs.Panel value="traffic" className="mt-4">
          <Suspense fallback={<SectionSkeleton tab="traffic" />}>
            <TrafficSection summary={summary} range={range} onRangeChange={setRange} topItemsLimit={topItemsLimit} onExplore={explore} onWhereFrom={whereFrom} />
          </Suspense>
        </Tabs.Panel>

        <Tabs.Panel value="clients" className="mt-4">
          <Suspense fallback={<SectionSkeleton tab="clients" />}>
            <ClientsPanel
              agentId={agentId}
              range={range}
              onRangeChange={setRange}
              demoMode={demoMode}
              refreshMs={refreshMs}
              summary={summary}
              topItemsLimit={topItemsLimit}
              logs={metrics.logs}
              onExplore={explore}
            />
          </Suspense>
        </Tabs.Panel>

        <Tabs.Panel value="geography" className="mt-4">
          <Suspense fallback={<SectionSkeleton tab="geography" />}>
            <GeographyPanel
              agentId={agentId}
              range={range}
              onRangeChange={setRange}
              demoMode={demoMode}
              refreshMs={refreshMs}
              featureEnabled={demoMode || config.geography}
              view={view}
            />
          </Suspense>
        </Tabs.Panel>

        <Tabs.Panel value="system" className="mt-4">
          <Suspense fallback={<SectionSkeleton tab="system" />}>
            <SystemSection systemStats={systemStats} />
          </Suspense>
        </Tabs.Panel>

        <Tabs.Panel value="logs" className="mt-4">
          <Suspense fallback={<SectionSkeleton tab="logs" />}>
            <LogsSection logs={metrics.logs} errors={metrics.errors} onExplore={explore} />
          </Suspense>
        </Tabs.Panel>
      </Tabs>

      {explored && (
        <Suspense fallback={null}>
          <ExplorePanel
            open={exploring}
            agentId={agentId ?? ''}
            filters={filters}
            range={range}
            onExplore={explore}
            fetcher={demoMode ? fetchDemoAccessLogs : undefined}
          />
        </Suspense>
      )}
    </div>
  );
}
