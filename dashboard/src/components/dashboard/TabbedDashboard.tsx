'use client';

import { lazy, Suspense, useMemo, useState } from 'react';
import { Tabs } from '@/yads/components/Tabs';
import { Skeleton } from '@/yads/components/Skeleton';
import { TraefikLog } from '@/utils/types';
import { deriveGeoDiagnostic, loadGeoStatus, useGeoStatus } from '@/hooks/useGeoLocation';
import { useGeography } from '@/hooks/useGeography';
import { useClientMetrics } from '@/hooks/useClientMetrics';
import { useSession } from '@/hooks/useSession';
import { hasPermission } from '@/utils/stores/session-store';
import { useSystemStats } from '@/hooks/useSystemStats';
import { useAgentStatus } from '@/hooks/useAgentStatus';
import { useConfig } from '@/utils/contexts/ConfigContext';
import { recentErrors } from '@/utils/utils/metric-calculator';
import { sortLogsByTime } from '@/utils/utils/log-utils';
import { DEFAULT_RANGE, useSummaries, type SummaryRange, type SummaryState } from '@/hooks/useSummaries';
import { fetchDemoSummaries } from '@/utils/demo-summaries';
import { fetchDemoClients, fetchDemoGeography, loadDemoGeoStatus } from '@/utils/demo-geography';
import {
  LayoutDashboard,
  Route,
  Users,
  Globe,
  Cpu,
  FileText,
} from 'lucide-react';

// Lazy load section components
const OverviewSection = lazy(() => import('./sections/OverviewSection'));
const TrafficSection = lazy(() => import('./sections/TrafficSection'));
const ClientsSection = lazy(() => import('./sections/ClientsSection'));
const GeographySection = lazy(() => import('./sections/GeographySection'));
const SystemSection = lazy(() => import('./sections/SystemSection'));
const LogsSection = lazy(() => import('./sections/LogsSection'));

// Section skeleton for loading
function SectionSkeleton() {
  return (
    <div className="space-y-6">
      <div className="grid grid-cols-1 gap-6 sm:grid-cols-2 lg:grid-cols-4">
        {[...Array(4)].map((_, i) => (
          <div key={i} className="h-32 rounded-lg border bg-card p-4">
            <Skeleton className="h-4 w-24 mb-3" />
            <Skeleton className="h-8 w-16 mb-2" />
            <Skeleton className="h-3 w-20" />
          </div>
        ))}
      </div>
      <div className="h-64 rounded-lg border bg-card p-6">
        <Skeleton className="h-full w-full" />
      </div>
    </div>
  );
}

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
function ClientsPanel({ summary, topItemsLimit, logs, ...p }: RangedPanelProps & { summary: SummaryState; topItemsLimit: number; logs: TraefikLog[] }) {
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
    />
  );
}

function GeographyPanel({ featureEnabled, ...p }: RangedPanelProps & { featureEnabled: boolean }) {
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
  const diagnostic = deriveGeoDiagnostic({ featureEnabled, status: status.data ?? null, summary: geography.data });
  return (
    <GeographySection
      geography={geography}
      range={p.range}
      onRangeChange={p.onRangeChange}
      diagnostic={diagnostic}
      denied={!allowed}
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
  const {
    status: agentStatus,
    loading: isStatusLoading,
    error: statusError,
    lastUpdate: statusLastUpdate,
    parserTrend,
  } = useAgentStatus({
    agentId,
    demoMode,
    intervalMs: 15000,
    trendWindowMinutes: config.parserTrendWindowMinutes,
  });

  // Overview and traffic read the server's summaries for a time range, so
  // their totals don't depend on how many records the browser holds. The
  // demo page has no session and reads made-up summaries instead.
  const [range, setRange] = useState<SummaryRange>(DEFAULT_RANGE);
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

  return (
    <div className="space-y-4">
      <Tabs defaultValue="overview" className="w-full">
        <Tabs.List className="w-full justify-start overflow-x-auto flex-nowrap">
          {tabs.map((tab) => (
            <Tabs.Tab
              key={tab.id}
              value={tab.id}
              aria-label={tab.label}
              className="gap-2 min-w-fit"
            >
              <tab.icon className="h-4 w-4" />
              <span className="hidden sm:inline">{tab.label}</span>
            </Tabs.Tab>
          ))}
        </Tabs.List>

        <Tabs.Panel value="overview" className="mt-6">
          <Suspense fallback={<SectionSkeleton />}>
            <OverviewSection
              summary={summary}
              range={range}
              onRangeChange={setRange}
              topItemsLimit={topItemsLimit}
              liveLogs={metrics.logs}
            />
          </Suspense>
        </Tabs.Panel>

        <Tabs.Panel value="traffic" className="mt-6">
          <Suspense fallback={<SectionSkeleton />}>
            <TrafficSection summary={summary} range={range} onRangeChange={setRange} topItemsLimit={topItemsLimit} />
          </Suspense>
        </Tabs.Panel>

        <Tabs.Panel value="clients" className="mt-6">
          <Suspense fallback={<SectionSkeleton />}>
            <ClientsPanel
              agentId={agentId}
              range={range}
              onRangeChange={setRange}
              demoMode={demoMode}
              refreshMs={refreshMs}
              summary={summary}
              topItemsLimit={topItemsLimit}
              logs={metrics.logs}
            />
          </Suspense>
        </Tabs.Panel>

        <Tabs.Panel value="geography" className="mt-6">
          <Suspense fallback={<SectionSkeleton />}>
            <GeographyPanel
              agentId={agentId}
              range={range}
              onRangeChange={setRange}
              demoMode={demoMode}
              refreshMs={refreshMs}
              featureEnabled={demoMode || config.geography}
            />
          </Suspense>
        </Tabs.Panel>

        <Tabs.Panel value="system" className="mt-6">
          <Suspense fallback={<SectionSkeleton />}>
            <SystemSection
              systemStats={systemStats}
              parserMetrics={agentStatus?.parser_metrics}
              statusLoading={isStatusLoading}
              statusError={statusError}
              statusLastUpdate={statusLastUpdate}
              parserTrend={parserTrend}
            />
          </Suspense>
        </Tabs.Panel>

        <Tabs.Panel value="logs" className="mt-6">
          <Suspense fallback={<SectionSkeleton />}>
            <LogsSection logs={metrics.logs} errors={metrics.errors} />
          </Suspense>
        </Tabs.Panel>
      </Tabs>
    </div>
  );
}
