// The geography diagnostics come from the server's answers, never from
// browser lookups, and client addresses keep every group of an IPv6 address
// (#232).
import { describe, expect, it } from 'vitest';
import { deriveGeoDiagnostic, type GeographyStatus } from './useGeoLocation';
import { liveClientAddresses, recordClientAddress } from '@/utils/client-metrics';
import type { GeographySummary } from '@/utils/geography';

const loaded: GeographyStatus = {
  available: true,
  database: 'Synthetic GeoLite',
  builtAt: '2026-01-02T03:04:05.678Z',
  maxLookupAddresses: 100,
  breakdown: 'off',
  cities: 'off',
  cache: { entries: 0, maxEntries: 10_000, hits: 0, misses: 0 },
};

function summary(over: Partial<GeographySummary> = {}): GeographySummary {
  return {
    countries: [{ code: 'DE', requests: 6 }],
    otherCountries: 0,
    private: 6,
    unknown: 5,
    total: 17,
    incomplete: false,
    interval: { from: '2026-01-02T10:00:00.000Z', to: '2026-01-02T10:05:00.000Z', complete: true, granularity: 'minute' },
    ...over,
  };
}

describe('deriveGeoDiagnostic', () => {
  it('says country counts are off when the server turned the feature off', () => {
    const result = deriveGeoDiagnostic({ featureEnabled: false, status: loaded, summary: summary() });
    expect(result?.reason).toBe('feature_off');
    expect(result?.providerHint).toContain('DASHBOARD_GEOIP_LOCAL_DB_PATH');
  });

  it('says no database is loaded from the server status, not from client lookups', () => {
    const result = deriveGeoDiagnostic({ featureEnabled: true, status: { ...loaded, available: false, database: null, builtAt: null }, summary: summary() });
    expect(result?.reason).toBe('database_missing');
  });

  it('says when the range has no requests', () => {
    const result = deriveGeoDiagnostic({
      featureEnabled: true,
      status: loaded,
      summary: summary({ countries: [], private: 0, unknown: 0, total: 0 }),
    });
    expect(result?.reason).toBe('no_requests');
  });

  it('says when every request was private or had no known country', () => {
    const result = deriveGeoDiagnostic({ featureEnabled: true, status: loaded, summary: summary({ countries: [], total: 11 }) });
    expect(result?.reason).toBe('all_private_or_unknown');
  });

  it('counts countries past the list as placed', () => {
    expect(deriveGeoDiagnostic({ featureEnabled: true, status: loaded, summary: summary({ countries: [], otherCountries: 3, total: 14 }) })).toBeNull();
  });

  it('returns null when countries are known', () => {
    expect(deriveGeoDiagnostic({ featureEnabled: true, status: loaded, summary: summary() })).toBeNull();
  });

  it('says nothing while the totals are unknown', () => {
    expect(deriveGeoDiagnostic({ featureEnabled: true, status: null, summary: summary({ total: null }) })).toBeNull();
    expect(deriveGeoDiagnostic({ featureEnabled: true, status: null, summary: null })).toBeNull();
  });
});

describe('client addresses (#232)', () => {
  it.each([
    ['2001:db8:1:2:3:4:5:6', '', '2001:db8:1:2:3:4:5:6'],
    ['', '[2001:db8::1]:443', '2001:db8::1'],
    ['', '192.0.2.10:51234', '192.0.2.10'],
    ['198.51.100.7, 10.0.0.1', '10.0.0.1:443', '198.51.100.7'],
    ['10.0.0.5', '', '10.0.0.5'],
    ['::ffff:203.0.113.9', '', '203.0.113.9'],
  ])('reads ClientHost %j / ClientAddr %j as %s', (host, addr, want) => {
    expect(recordClientAddress({ ClientHost: host, ClientAddr: addr })).toBe(want);
  });

  it('never cuts a bare IPv6 address at its last colon', () => {
    const address = recordClientAddress({ ClientHost: '2001:db8:1:2:3:4:5:6', ClientAddr: '' });
    expect(address).not.toBe('2001:db8:1:2:3:4:5');
    expect(address?.split(':')).toHaveLength(8);
  });

  it('leaves a host name or nothing unread', () => {
    expect(recordClientAddress({ ClientHost: 'client.example.test', ClientAddr: '' })).toBeNull();
    expect(recordClientAddress({ ClientHost: '', ClientAddr: '' })).toBeNull();
  });

  it('counts each address once in its normalized form', () => {
    const live = liveClientAddresses([
      { ClientHost: '2001:db8:1:2:3:4:5:6', ClientAddr: '' },
      { ClientHost: '', ClientAddr: '[2001:db8:1:2:3:4:5:6]:443' },
      { ClientHost: '192.0.2.10', ClientAddr: '192.0.2.10:51234' },
      { ClientHost: '', ClientAddr: '192.0.2.10:40000' },
      { ClientHost: '', ClientAddr: '192.0.2.10:40001' },
      { ClientHost: 'client.example.test', ClientAddr: '' },
    ]);
    expect(live.items).toEqual([
      { address: '192.0.2.10', requests: 3 },
      { address: '2001:db8:1:2:3:4:5:6', requests: 2 },
    ]);
    expect(live.unreadable).toBe(1);
    expect(live.records).toBe(6);
  });
});
