import React, { createContext, useContext } from 'react';
import { useMountEffect } from '@/hooks/useMountEffect';
import { getRuntimeConfig, type ClientSettings } from '@/utils/config/runtime-config';

/**
 * The display settings the dashboard sections read, in the names they use.
 * They come from the checked runtime config (runtime-config.ts), which the
 * page has before the first render, so nothing waits on a fetch and no
 * section draws with a default first and the real value second.
 */
export interface DashboardConfig {
  showDemoPage: boolean;
  skipIntroPage: boolean;
  refreshIntervalMs: number;
  maxLogsDisplay: number;
  maxHistoryLoad: number;
  trafficTopItemsLimit: number;
  agentsEnvOnly: boolean;
  hideInternalTrafficDefault: boolean;
  internalNoisePathPrefixes: string[];
  internalNoiseServicePatterns: string[];
  themeTokens: Record<string, string>;
  /** The server places requests by country (features.geography). */
  geography: boolean;
  /** The basemap the geography map loads (map). */
  map: ClientSettings['map'];
  /** Country outlines before country names and client addresses (features.countryOutlines, T18.4). */
  countryOutlines: boolean;
  /** Places are counted by service and router (features.geoBreakdown, T27.4). */
  geoBreakdown: boolean;
  /** Regions and cities are counted too (features.geoCities). */
  geoCities: boolean;
}

export function toDashboardConfig(s: ClientSettings): DashboardConfig {
  return {
    showDemoPage: s.showDemoPage,
    skipIntroPage: s.skipIntroPage,
    refreshIntervalMs: s.refreshIntervalMs,
    maxLogsDisplay: s.maxLogRows,
    maxHistoryLoad: s.maxHistoryRows,
    trafficTopItemsLimit: s.topItems,
    agentsEnvOnly: s.agentsManagedByEnvironment,
    hideInternalTrafficDefault: s.internalTraffic.hiddenByDefault,
    internalNoisePathPrefixes: s.internalTraffic.pathPrefixes,
    internalNoiseServicePatterns: s.internalTraffic.servicePatterns,
    themeTokens: s.appearance.themeTokens,
    geography: s.features.geography,
    map: s.map,
    countryOutlines: s.features.countryOutlines,
    geoBreakdown: s.features.geoBreakdown,
    geoCities: s.features.geoCities,
  };
}

interface ConfigState {
  config: DashboardConfig;
  /** Always false: the config is known before the first render. Kept for existing readers. */
  loading: boolean;
  error: string | null;
}

/** Exported for tests that need another configuration. */
export const ConfigContext = createContext<ConfigState | null>(null);

// One state object per runtime config object, so readers that compare the
// config by identity see the same object on every render.
const states = new WeakMap<ClientSettings, ConfigState>();
function stateFor(settings: ClientSettings): ConfigState {
  let state = states.get(settings);
  if (!state) {
    state = { config: toDashboardConfig(settings), loading: false, error: null };
    states.set(settings, state);
  }
  return state;
}

export function ConfigProvider({ children }: { children: React.ReactNode }) {
  const settings = getRuntimeConfig();
  const tokens = settings.appearance.themeTokens;

  // Theme token overrides from the server apply to <html> once; the runtime
  // config does not change while the page is open.
  useMountEffect(() => {
    const root = document.documentElement;
    for (const [name, value] of Object.entries(tokens)) root.style.setProperty(name, value);
  });

  return <ConfigContext.Provider value={stateFor(settings)}>{children}</ConfigContext.Provider>;
}

export function useConfig(): ConfigState {
  return useContext(ConfigContext) ?? stateFor(getRuntimeConfig());
}
