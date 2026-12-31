// dashboard/components/dashboard/DashboardWithFilters.tsx
'use client';

import { useEffect, useMemo, useState, useSyncExternalStore } from 'react'; // eslint-disable-line no-restricted-syntax
import { useFilters } from '@/utils/contexts/FilterContext';
import { useConfig } from '@/utils/contexts/ConfigContext';
import {
  applyFilters,
  clientIPOf,
  facetValues,
  getActiveFilterSummary,
  type FilterEnvironment,
} from '@/utils/utils/filter-utils';
import { locationCache } from '@/utils/stores/location-cache';
import { hasPermission } from '@/utils/stores/session-store';
import { savedFilterStore } from '@/utils/stores/saved-filter-store';
import { useSession } from '@/hooks/useSession';
import { useMountEffect } from '@/hooks/useMountEffect';
import FilterBuilder from '@/components/filters/FilterBuilder';
import FilterChips from '@/components/filters/FilterChips';
import { TraefikLog } from '@/utils/types';
import TabbedDashboard from './TabbedDashboard';
import { Badge } from '@/yads/components/Badge';
import { Filter } from 'lucide-react';
import { Icon } from '@/yads/components/Icon';
import { Link } from '@tanstack/react-router';
import { Button } from '@/yads/components/Button';

interface DashboardWithFiltersProps {
  logs: TraefikLog[];
  demoMode?: boolean;
  agentId?: string;
  agentName?: string;
}

export default function DashboardWithFilters({ logs, demoMode = false, agentId }: DashboardWithFiltersProps) {
  const { settings, updateSettings, addCustomCondition, removeCustomCondition } = useFilters();
  const { config } = useConfig();
  const user = useSession().user;
  const [building, setBuilding] = useState(false);

  // The user's default saved set applies once per tab after sign-in; their
  // own changes after that stay.
  useMountEffect(() => {
    if (demoMode) return;
    const set = savedFilterStore().takeDefaultOnce(user?.id);
    if (set) updateSettings({ customConditions: set.customConditions, hiddenServices: set.hiddenServices });
  });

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

  // Switches and lists from the filters page; conditions show as chips.
  const filterSummary = useMemo(() => {
    return getActiveFilterSummary({ ...settings, customConditions: [], hiddenServices: [] });
  }, [settings]);

  const filteredCount = logs.length - filteredLogs.length;
  const anyOn = filterSummary.length > 0 || settings.customConditions.some((c) => c.enabled) || settings.hiddenServices.length > 0;

  return (
    <>
      <section aria-label="Filters" className="mb-4 rounded-container-inner border border-surface-border bg-surface-background-primary px-4 py-2">
        <div className="flex flex-col gap-2">
          <div className="flex flex-wrap items-center gap-3">
            <div className="flex items-center gap-2">
              <Icon icon={Filter} className="text-content-subtle" />
              <span className="text-sm font-semibold">Filters</span>
            </div>
            <FilterChips
              conditions={settings.customConditions}
              hiddenServices={settings.hiddenServices}
              onRemoveCondition={removeCustomCondition}
              onRemoveService={(service) =>
                updateSettings({ hiddenServices: settings.hiddenServices.filter((s) => s !== service) })
              }
            />
            {filterSummary.map((summary) => (
              <Badge key={summary} color="blue">
                {summary}
              </Badge>
            ))}
            <div className="ml-auto flex items-center gap-3">
              <span className="text-sm text-content-subtle" data-testid="filtered-count">
                {filteredCount > 0 && (
                  <>
                    <span className="font-semibold">{filteredCount}</span> log{filteredCount !== 1 ? 's' : ''} filtered
                  </>
                )}
              </span>
              <Button appearance="secondary" size="small" onClick={() => setBuilding(!building)} aria-expanded={building}>
                {building ? 'Close' : 'New filter'}
              </Button>
              <Button render={<Link to="/settings/filters" />}
                appearance="secondary"
                size="small"
              >Manage filters</Button>
            </div>
          </div>
          {building && (
            <FilterBuilder
              existing={settings.customConditions}
              facets={(type) => facetValues(filteredLogs, type, settings, 8, env)}
              onSubmit={(condition) => {
                addCustomCondition(condition);
                setBuilding(false);
              }}
              onCancel={() => setBuilding(false)}
            />
          )}
          {anyOn && (
            <p className="text-sm text-content-subtle">
              Filters apply to the records in this browser: Logs, the live feed and the client address list. All other figures count every request in the range.
            </p>
          )}
        </div>
      </section>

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
