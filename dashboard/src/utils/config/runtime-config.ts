// The settings the dashboard server writes to runtime-config.js as
// window.__DASHBOARD_CONFIG__: the contract's ClientSettings, the same values
// GET /api/v1/settings/client returns. Read before the first render, so the
// router, the demo guard and the landing redirect agree from the start.
//
// Every value is checked against the contract. A missing value takes its
// default; a malformed or unknown one also takes its default and is named in
// one console warning. Environment variable names and v3 aliases are the
// dashboard server's business: the client reads contract names only.
import type { components } from '@api/schema';

export type ClientSettings = components['schemas']['ClientSettings'];

/** The dashboard server's own defaults, used for anything missing or malformed. */
export const DEFAULT_CLIENT_SETTINGS: ClientSettings = {
  apiVersion: '1.0.0-draft',
  basePath: '/',
  showDemoPage: true,
  skipIntroPage: false,
  refreshIntervalMs: 5000,
  maxLogRows: 1000,
  maxHistoryRows: 5000,
  topItems: 10,
  parserTrendWindowMs: 30 * 60_000,
  agentsManagedByEnvironment: false,
  internalTraffic: {
    hiddenByDefault: true,
    pathPrefixes: [
      '/api/v1/',
      '/api/system/resources',
      '/api/logs/status',
      '/api/location',
      '/api/dashboard/agents/check-status',
    ],
    servicePatterns: ['dashboard', 'agent', 'traefik-log-dashboard', 'log-dashboard'],
  },
  appearance: { density: 'comfortable', chartPalette: null, themeTokens: {} },
  features: {
    geography: true,
    systemMonitoring: true,
    alerts: true,
    countryOutlines: false,
    geoBreakdown: false,
    geoCities: false,
  },
  map: {
    enabled: true,
    lightStyleUrl: 'https://tiles.openfreemap.org/styles/positron',
    darkStyleUrl: 'https://tiles.openfreemap.org/styles/dark',
    attribution: 'OpenFreeMap',
  },
};

type Check<T> = (value: unknown) => value is T;

const isRecord = (v: unknown): v is Record<string, unknown> =>
  typeof v === 'object' && v !== null && !Array.isArray(v);
const isBool: Check<boolean> = (v): v is boolean => typeof v === 'boolean';
const str =
  (min: number, max: number): Check<string> =>
  (v): v is string =>
    typeof v === 'string' && v.length >= min && v.length <= max;
const int =
  (min: number, max: number): Check<number> =>
  (v): v is number =>
    typeof v === 'number' && Number.isInteger(v) && v >= min && v <= max;
const strList: Check<string[]> = (v): v is string[] => Array.isArray(v) && v.length <= 100 && v.every(str(1, 256));
const BASE_PATH = /^(\/[A-Za-z0-9._~-]+)*\/?$/;
const isBasePath: Check<string> = (v): v is string => str(0, 256)(v) && BASE_PATH.test(v);
const isDensity: Check<'comfortable' | 'compact'> = (v): v is 'comfortable' | 'compact' =>
  v === 'comfortable' || v === 'compact';
const isPalette: Check<string | null> = (v): v is string | null => v === null || str(0, 64)(v);
const isStyleUrl: Check<string> = (v): v is string => str(8, 2048)(v) && /^https?:\/\//.test(v);
const isTokens: Check<Record<string, string>> = (v): v is Record<string, string> =>
  isRecord(v) && Object.keys(v).length <= 200 && Object.values(v).every(str(0, 256));

const field =
  <T>(check: Check<T>) =>
  (value: unknown): T | undefined =>
    check(value) ? value : undefined;

/** Copies the fields of `raw` that pass their check and names the rest in `bad`. */
function pick<T extends object>(
  raw: unknown,
  defaults: T,
  checks: { [K in keyof T]: (value: unknown) => T[K] | undefined },
  prefix: string,
  bad: string[],
): T {
  const out = { ...defaults };
  if (raw === undefined) return out;
  if (!isRecord(raw)) {
    bad.push(prefix ? prefix.slice(0, -1) : '(the whole config)');
    return out;
  }
  for (const name of Object.keys(raw)) {
    if (!Object.prototype.hasOwnProperty.call(checks, name)) bad.push(`${prefix}${name}`);
  }
  for (const name of Object.keys(checks) as (keyof T & string)[]) {
    if (raw[name] === undefined) continue;
    const value = checks[name](raw[name]);
    if (value === undefined) bad.push(`${prefix}${name}`);
    else out[name] = value;
  }
  return out;
}

export interface ParsedClientSettings {
  settings: ClientSettings;
  /** Names of the values that were unknown or malformed and fell back. */
  rejected: string[];
}

/**
 * Checks a runtime config object against the contract. `fallbackBasePath`
 * stands in when the config gives no base path (the build's VITE_BASE_PATH).
 */
export function parseClientSettings(raw: unknown, fallbackBasePath = '/'): ParsedClientSettings {
  const bad: string[] = [];
  const d = DEFAULT_CLIENT_SETTINGS;
  const settings = pick<ClientSettings>(
    raw,
    { ...d, basePath: fallbackBasePath },
    {
      apiVersion: field(str(1, 32)),
      basePath: field(isBasePath),
      showDemoPage: field(isBool),
      skipIntroPage: field(isBool),
      refreshIntervalMs: field(int(1000, 3_600_000)),
      maxLogRows: field(int(100, 100_000)),
      maxHistoryRows: field(int(100, 1_000_000)),
      topItems: field(int(1, 100)),
      parserTrendWindowMs: field(int(0, 2_147_483_647)),
      agentsManagedByEnvironment: field(isBool),
      internalTraffic: (v) =>
        pick(
          v,
          d.internalTraffic,
          { hiddenByDefault: field(isBool), pathPrefixes: field(strList), servicePatterns: field(strList) },
          'internalTraffic.',
          bad,
        ),
      appearance: (v) =>
        pick(
          v,
          d.appearance,
          { density: field(isDensity), chartPalette: field(isPalette), themeTokens: field(isTokens) },
          'appearance.',
          bad,
        ),
      features: (v) =>
        pick(
          v,
          d.features,
          {
            geography: field(isBool),
            systemMonitoring: field(isBool),
            alerts: field(isBool),
            countryOutlines: field(isBool),
            geoBreakdown: field(isBool),
            geoCities: field(isBool),
          },
          'features.',
          bad,
        ),
      map: (v) =>
        pick(
          v,
          d.map,
          {
            enabled: field(isBool),
            lightStyleUrl: field(isStyleUrl),
            darkStyleUrl: field(isStyleUrl),
            attribution: field(str(0, 512)),
          },
          'map.',
          bad,
        ),
    },
    '',
    bad,
  );
  return { settings, rejected: bad };
}

let cached: { raw: unknown; settings: ClientSettings } | undefined;

/** The runtime config, checked once per config object, with one warning about bad values. */
export function getRuntimeConfig(): ClientSettings {
  const raw = typeof window === 'undefined' ? undefined : window.__DASHBOARD_CONFIG__;
  if (cached && cached.raw === raw) return cached.settings;
  const { settings, rejected } = parseClientSettings(raw, import.meta.env.VITE_BASE_PATH || '/');
  if (rejected.length > 0) {
    console.warn(`Runtime config: ignored unknown or malformed ${rejected.join(', ')}; using their defaults.`);
  }
  cached = { raw, settings };
  return settings;
}
