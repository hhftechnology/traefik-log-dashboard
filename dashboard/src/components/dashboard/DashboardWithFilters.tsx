// dashboard/components/dashboard/DashboardWithFilters.tsx
'use client';

import { useEffect, useMemo, useSyncExternalStore } from 'react'; // eslint-disable-line no-restricted-syntax
import { useFilters } from '@/utils/contexts/FilterContext';
import { useConfig } from '@/utils/contexts/ConfigContext';
import { applyFilters, clientIPOf, getActiveFilterSummary, type FilterEnvironment } from '@/utils/utils/filter-utils';
import { locationCache } from '@/utils/stores/location-cache';
import { hasPermission } from '@/utils/stores/session-store';
import { useSession } from '@/hooks/useSession';
import { TraefikLog } from '@/utils/types';
import TabbedDashboard from './TabbedDashboard';
import { Badge } from '@/yads/components/Badge';
import { Filter } from 'lucide-react';
import { Link } from '@tanstack/react-router';
import { Button } from '@/yads/components/Button';

interface DashboardWithFiltersProps {
  logs: TraefikLog[];
  demoMode?: boolean;
  agentId?: string;
  agentName?: string;
}

export default function DashboardWithFilters({ logs, demoMode = false, agentId }: DashboardWithFiltersProps) {
  const { settings, updateSettings } = useFilters();
  const { config } = useConfig();
  const user = useSession().user;

  // A country condition needs each client's country: the shared location
  // cache asks the server once per address, and the filter runs again as
  // places arrive. Users without geography:read get no lookups, so a country
  // condition matches nothing for them.
  const canLocate = hasPermission(user, 'geography:read');
  const needsCountry = settings.customConditions.some((c) => c.enabled && c.type === 'country');
  const placesVersion = useSyncExternalStore(locationCache.subscribe, locationCache.getVersion, locationCache.getVersion);
  // eslint-disable-next-line no-restricted-syntax -- follows the loaded records into the location cache
  useEffect(() => {
    if (!canLocate || !needsCountry) return;
    const addresses = new Set<string>();
    for (const log of logs) {
      const ip = clientIPOf(log, settings);
      if (ip && ip !== 'unknown') addresses.add(ip);
    }
    void locationCache.ensure(addresses);
  }, [logs, settings, canLocate, needsCountry]);
  const env = useMemo<FilterEnvironment>(
    () => ({ countryOf: (ip) => (placesVersion >= 0 ? locationCache.get(ip)?.countryCode ?? null : null) }),
    [placesVersion],
  );

  // One filtered list feeds the clients, geography and logs sections, so
  // their counts agree (#53).
  const filteredLogs = useMemo(() => {
    return applyFilters(
      logs,
      settings,
      {
        pathPrefixes: config.internalNoisePathPrefixes,
        servicePatterns: config.internalNoiseServicePatterns,
      },
      env,
    );
  }, [config.internalNoisePathPrefixes, config.internalNoiseServicePatterns, logs, settings, env]);

  // Get active filter summary
  const filterSummary = useMemo(() => {
    return getActiveFilterSummary(settings);
  }, [settings]);

  const hasActiveFilters = filterSummary.length > 0;
  const filteredCount = logs.length - filteredLogs.length;

  return (
    <>
      {/* Filter Status Bar */}
      {hasActiveFilters && (
        <div className="bg-info-muted border-b border-info/30 px-4 py-3">
          <div className="container mx-auto flex items-center justify-between flex-wrap gap-3">
            <div className="flex items-center gap-3 flex-wrap">
              <div className="flex items-center gap-2">
                <Filter className="w-4 h-4 text-info" />
                <span className="text-sm font-semibold text-info">
                  Active Filters:
                </span>
              </div>
              <div className="flex flex-wrap gap-2">
                {filterSummary.map((summary, index) => (
                  <Badge key={index} color="blue">
                    {summary}
                  </Badge>
                ))}
              </div>
            </div>
            <div className="flex items-center gap-3">
              <span className="text-sm text-info">
                {filteredCount > 0 && (
                  <>
                    <span className="font-semibold">{filteredCount}</span> log{filteredCount !== 1 ? 's' : ''} filtered
                  </>
                )}
              </span>
              <Button render={<Link to="/settings/filters" />}
                appearance="secondary"
                size="small"
                className="border-info/30 text-info hover:bg-info/10"
              >Manage Filters</Button>
            </div>
            <p className="basis-full text-xs text-info">
              Filters apply to Clients, Geography and Logs. Overview and Traffic show the server&apos;s totals for the range.
            </p>
          </div>
        </div>
      )}

      {/* Main Dashboard */}
      <TabbedDashboard
        logs={filteredLogs}
        totalLogs={logs.length}
        filteredCount={filteredCount}
        hideInternalTraffic={settings.hideInternalTraffic}
        onShowInternalTraffic={() => updateSettings({ hideInternalTraffic: false })}
        demoMode={demoMode}
        agentId={agentId}
      />
    </>
  );
}
