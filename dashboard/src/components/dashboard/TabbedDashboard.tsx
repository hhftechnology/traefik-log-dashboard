'use client';

import React, { lazy, Suspense, useMemo, useState, useEffect } from 'react'; // eslint-disable-line no-restricted-syntax
import { Tabs } from '@/yads/components/Tabs';
import { Skeleton } from '@/yads/components/Skeleton';
import { TraefikLog } from '@/utils/types';
import { useGeoLocation } from '@/hooks/useGeoLocation';
import { useSystemStats } from '@/hooks/useSystemStats';
import { useAgentStatus } from '@/hooks/useAgentStatus';
import { useConfig } from '@/utils/contexts/ConfigContext';
import { calculateMetrics, getEmptyMetrics } from '@/utils/utils/metric-calculator';
import { sortLogsByTime } from '@/utils/utils/log-utils';
import { DEFAULT_RANGE, useSummaries, type SummaryRange } from '@/hooks/useSummaries';
import { fetchDemoSummaries } from '@/utils/demo-summaries';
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
  totalLogs: number;
  filteredCount: number;
  hideInternalTraffic: boolean;
  onShowInternalTraffic?: () => void;
  demoMode?: boolean;
  agentId?: string;
}

export default function TabbedDashboard({
  logs,
  totalLogs,
  filteredCount,
  hideInternalTraffic,
  onShowInternalTraffic,
  demoMode = false,
  agentId,
}: TabbedDashboardProps) {
  const { config } = useConfig();
  const { geoLocations, isLoadingGeo, diagnostic } = useGeoLocation(logs, {
    totalLogs,
    filteredCount,
    hideInternalTraffic,
  });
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
  const summary = useSummaries({
    agentId,
    range,
    fetcher: demoMode ? fetchDemoSummaries : undefined,
    refreshMs: Math.max(config.refreshIntervalMs, 15_000),
  });
  const topItemsLimit = Math.max(3, config.trafficTopItemsLimit || 10);

  // Records for the sections that still read the browser's records
  // (clients, geography, logs) and for the live feed.
  const sortedLogs = useMemo(() => {
    // The log store already keeps only the user's row limit (T17.4).
    return sortLogsByTime(logs);
  }, [logs]);

  // Calculate metrics
  const metrics = useMemo(() => {
    if (sortedLogs.length === 0) {
      return getEmptyMetrics();
    }
    return calculateMetrics(sortedLogs, geoLocations, config.trafficTopItemsLimit);
  }, [sortedLogs, geoLocations, config.trafficTopItemsLimit]);

  const tabs = [
    { id: 'overview', label: 'Overview', icon: LayoutDashboard },
    { id: 'traffic', label: 'Traffic', icon: Route },
    { id: 'clients', label: 'Clients', icon: Users },
    { id: 'geography', label: 'Geography', icon: Globe },
    { id: 'system', label: 'System', icon: Cpu },
    { id: 'logs', label: 'Logs', icon: FileText },
  ];

  const [showGeoLoading, setShowGeoLoading] = useState(false);
 
  // eslint-disable-next-line no-restricted-syntax -- the delayed indicator follows isLoadingGeo and clears its timer
  useEffect(() => {
    let timer: ReturnType<typeof setTimeout>;
    if (isLoadingGeo) {
      timer = setTimeout(() => setShowGeoLoading(true), 500);
    } else {
      setShowGeoLoading(false);
    }
    return () => clearTimeout(timer);
  }, [isLoadingGeo]);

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
            <ClientsSection metrics={metrics} />
          </Suspense>
        </Tabs.Panel>

        <Tabs.Panel value="geography" className="mt-6">
          <Suspense fallback={<SectionSkeleton />}>
            <GeographySection
              locations={metrics.geoLocations}
              isLoading={isLoadingGeo}
              diagnostic={diagnostic}
              hideInternalTraffic={hideInternalTraffic}
              onShowInternalTraffic={onShowInternalTraffic}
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

      {showGeoLoading && (
        <div className="fixed bottom-4 right-4 bg-primary text-primary-foreground px-4 py-3 rounded-lg shadow-lg text-sm flex items-center gap-3 z-50 animate-fade-in motion-reduce:animate-none">
          <div className="w-4 h-4 border-2 border-primary-foreground border-t-transparent rounded-full animate-spin"></div>
          <span className="font-medium">Loading location data...</span>
        </div>
      )}
    </div>
  );
}
