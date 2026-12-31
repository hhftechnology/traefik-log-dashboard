import { readFileSync } from 'node:fs';
import path from 'node:path';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { DEFAULT_CLIENT_SETTINGS, getRuntimeConfig, parseClientSettings } from './runtime-config';

// The contract's own example of GET /settings/client, which runtime-config.js mirrors.
const fixture = JSON.parse(
  readFileSync(path.resolve(__dirname, '../../../../api/fixtures/getClientSettings/valid.json'), 'utf8'),
).response.body;

describe('parseClientSettings', () => {
  it('takes every value of a valid config', () => {
    const { settings, rejected } = parseClientSettings(fixture);
    expect(rejected).toEqual([]);
    expect(settings).toEqual(fixture);
  });

  it('uses the defaults for a missing config, with the build base path', () => {
    const { settings, rejected } = parseClientSettings(undefined, '/tld');
    expect(rejected).toEqual([]);
    expect(settings).toEqual({ ...DEFAULT_CLIENT_SETTINGS, basePath: '/tld' });
  });

  it('fills missing values with defaults without complaint', () => {
    const { settings, rejected } = parseClientSettings({ showDemoPage: false, internalTraffic: {} });
    expect(rejected).toEqual([]);
    expect(settings.showDemoPage).toBe(false);
    expect(settings.skipIntroPage).toBe(DEFAULT_CLIENT_SETTINGS.skipIntroPage);
    expect(settings.internalTraffic).toEqual(DEFAULT_CLIENT_SETTINGS.internalTraffic);
  });

  it('replaces malformed and unknown values with defaults and names them', () => {
    const { settings, rejected } = parseClientSettings({
      showDemoPage: 'false',
      skipIntroPage: true,
      basePath: 'https://elsewhere.example/',
      refreshIntervalMs: 10,
      maxLogRows: 1.5,
      topItems: 7,
      internalTraffic: { hiddenByDefault: 0, pathPrefixes: [''] },
      appearance: { density: 'tiny' },
      features: 'all',
      maxLogsDisplay: 500,
      NEXT_PUBLIC_SHOW_DEMO_PAGE: 'false',
    });
    expect(settings.showDemoPage).toBe(true);
    expect(settings.skipIntroPage).toBe(true);
    expect(settings.basePath).toBe('/');
    expect(settings.refreshIntervalMs).toBe(DEFAULT_CLIENT_SETTINGS.refreshIntervalMs);
    expect(settings.maxLogRows).toBe(DEFAULT_CLIENT_SETTINGS.maxLogRows);
    expect(settings.topItems).toBe(7);
    expect(settings.internalTraffic).toEqual(DEFAULT_CLIENT_SETTINGS.internalTraffic);
    expect(settings.appearance.density).toBe('comfortable');
    expect(settings.features).toEqual(DEFAULT_CLIENT_SETTINGS.features);
    expect(rejected.sort()).toEqual(
      [
        'NEXT_PUBLIC_SHOW_DEMO_PAGE',
        'appearance.density',
        'basePath',
        'features',
        'internalTraffic.hiddenByDefault',
        'internalTraffic.pathPrefixes',
        'maxLogRows',
        'maxLogsDisplay',
        'refreshIntervalMs',
        'showDemoPage',
      ].sort(),
    );
  });

  it.each([null, 'config', 42, []])('treats a config of %j as all defaults', (raw) => {
    const { settings, rejected } = parseClientSettings(raw);
    expect(settings).toEqual(DEFAULT_CLIENT_SETTINGS);
    expect(rejected).toEqual(['(the whole config)']);
  });
});

describe('getRuntimeConfig', () => {
  const warn = vi.spyOn(console, 'warn').mockImplementation(() => {});

  beforeEach(() => {
    warn.mockClear();
    Object.defineProperty(globalThis, 'window', { value: {}, configurable: true, writable: true });
  });
  afterEach(() => {
    Reflect.deleteProperty(globalThis, 'window');
  });

  it('reads window.__DASHBOARD_CONFIG__ written by runtime-config.js', () => {
    window.__DASHBOARD_CONFIG__ = { ...fixture, showDemoPage: false, basePath: '/tld/' };
    const cfg = getRuntimeConfig();
    expect(cfg.showDemoPage).toBe(false);
    expect(cfg.basePath).toBe('/tld/');
    expect(cfg.maxLogRows).toBe(fixture.maxLogRows);
    expect(warn).not.toHaveBeenCalled();
  });

  it('warns once about bad values, however often it is read', () => {
    window.__DASHBOARD_CONFIG__ = { showDemoPage: 'no', density: 'compact' };
    getRuntimeConfig();
    getRuntimeConfig();
    expect(getRuntimeConfig().showDemoPage).toBe(true);
    expect(warn).toHaveBeenCalledTimes(1);
    expect(String(warn.mock.calls[0][0])).toContain('showDemoPage');
    expect(String(warn.mock.calls[0][0])).toContain('density');
  });

  it('uses the defaults when runtime-config.js did not load', () => {
    expect(getRuntimeConfig().showDemoPage).toBe(DEFAULT_CLIENT_SETTINGS.showDemoPage);
    expect(warn).not.toHaveBeenCalled();
  });
});
