import { readFileSync } from 'node:fs';
import { fileURLToPath } from 'node:url';
import { describe, expect, it } from 'vitest';
import { streamLogEvent } from '@/test/stream-fixtures';
import { fromStreamEvent } from '@/utils/utils/log-utils';
import type { TraefikLog } from '@/utils/types';
import { defaultFilterSettings, type FilterCondition, type FilterSettings } from '@/utils/types/filter';
import {
  applyFilters,
  canonicalConditionKey,
  clientIPOf,
  describeCondition,
  facetValues,
  findDuplicateCondition,
  getActiveFilterSummary,
  isInternalNoiseLog,
  matchesIPPattern,
  parseIPPattern,
  validateCondition,
  type InternalNoiseRules,
} from './filter-utils';

// The address table the Go server and ip-utils.ts are tested against (T14.3).
interface AddressTable {
  internalRanges: string[];
  rows: { input: string; normalized: string; class: string; note: string }[];
}

const table: AddressTable = JSON.parse(
  readFileSync(fileURLToPath(new URL('../../../../api/testdata/geo/addresses.json', import.meta.url)), 'utf8'),
);
const addressRows = table.rows.filter((row) => row.normalized !== 'invalid');

const noiseRules: InternalNoiseRules = {
  pathPrefixes: ['/api/system/resources', '/api/logs/status', '/api/location'],
  servicePatterns: ['dashboard', 'agent', 'traefik-log-dashboard'],
};

const makeLog = (overrides: Partial<TraefikLog> = {}): TraefikLog => ({
  ClientAddr: '203.0.113.10:443',
  ClientHost: '203.0.113.10',
  ClientPort: '443',
  ClientUsername: '-',
  DownstreamContentSize: 128,
  DownstreamStatus: 200,
  Duration: 100000000,
  OriginContentSize: 128,
  OriginDuration: 100000000,
  OriginStatus: 200,
  Overhead: 0,
  RequestAddr: 'https://example.com',
  RequestContentSize: 0,
  RequestCount: 1,
  RequestHost: 'example.com',
  RequestMethod: 'GET',
  RequestPath: '/',
  RequestPort: '443',
  RequestProtocol: 'HTTP/1.1',
  RequestScheme: 'https',
  RetryAttempts: 0,
  RouterName: 'router',
  ServiceAddr: 'service:443',
  ServiceName: 'svc',
  ServiceURL: 'https://service',
  StartLocal: '2024-01-01T00:00:00Z',
  StartUTC: '2024-01-01T00:00:00Z',
  entryPointName: 'web',
  RequestReferer: '',
  RequestUserAgent: 'Mozilla/5.0',
  ...overrides,
});

const withSettings = (overrides: Partial<FilterSettings>): FilterSettings => ({ ...defaultFilterSettings, ...overrides });

let nextId = 0;
const condition = (overrides: Partial<FilterCondition>): FilterCondition => ({
  id: `c${(nextId += 1)}`,
  name: 'test',
  enabled: true,
  type: 'custom',
  operator: 'equals',
  field: 'RequestPath',
  value: '',
  mode: 'exclude',
  ...overrides,
});

const hosts = (logs: TraefikLog[]) => logs.map((l) => l.ClientHost);

describe('internal noise filtering', () => {
  it('matches by path prefix', () => {
    const log = makeLog({ RequestPath: '/api/system/resources?_t=123' });
    expect(isInternalNoiseLog(log, noiseRules)).toBe(true);
  });

  it('matches by service/router patterns (case-insensitive)', () => {
    const log = makeLog({
      ServiceName: '2-Dashboard-Service@http',
      RouterName: 'dashboard-router',
    });
    expect(isInternalNoiseLog(log, noiseRules)).toBe(true);
  });

  it('keeps normal traffic when hideInternalTraffic is enabled', () => {
    const settings = { ...defaultFilterSettings, hideInternalTraffic: true };
    const logs = [
      makeLog({ RequestPath: '/api/system/resources', ServiceName: 'dashboard-service' }),
      makeLog({ RequestPath: '/checkout', ServiceName: 'payments-service' }),
    ];

    const filtered = applyFilters(logs, settings, noiseRules);
    expect(filtered).toHaveLength(1);
    expect(filtered[0].RequestPath).toBe('/checkout');
  });

  it('does not exclude internal traffic when hideInternalTraffic is disabled', () => {
    const settings = { ...defaultFilterSettings, hideInternalTraffic: false };
    const logs = [
      makeLog({ RequestPath: '/api/logs/status', ServiceName: 'dashboard-service' }),
      makeLog({ RequestPath: '/products', ServiceName: 'catalog-service' }),
    ];

    const filtered = applyFilters(logs, settings, noiseRules);
    expect(filtered).toHaveLength(2);
  });

  it('adds summary label when internal traffic toggle is enabled', () => {
    const summary = getActiveFilterSummary({
      ...defaultFilterSettings,
      hideInternalTraffic: true,
    });
    expect(summary).toContain('Internal traffic excluded');
  });

  it('hides internal IPv6 ranges too', () => {
    const settings = withSettings({ hideInternalTraffic: true, internalIPRanges: ['2001:db8:ffff::/48'] });
    const logs = [makeLog({ ClientHost: '2001:db8:ffff::42' }), makeLog({ ClientHost: '2001:db8:fffe::42' })];
    expect(hosts(applyFilters(logs, settings, noiseRules))).toEqual(['2001:db8:fffe::42']);
  });
});

describe('client addresses from the shared table (#232)', () => {
  it.each(addressRows)('$input reads as $normalized', (row) => {
    expect(clientIPOf(makeLog({ ClientHost: row.input, ClientAddr: '' }), defaultFilterSettings)).toBe(row.normalized);
  });

  it.each(addressRows)('excluding $normalized hides $input', (row) => {
    const settings = withSettings({ excludedIPs: [row.normalized] });
    expect(applyFilters([makeLog({ ClientHost: row.input, ClientAddr: '' })], settings)).toHaveLength(0);
  });

  it('excluding 2001:db8:1:2:3:4:5:6 keeps 2001:db8:1:2:3:4:5:7', () => {
    const settings = withSettings({ excludedIPs: ['2001:db8:1:2:3:4:5:6'] });
    const logs = [makeLog({ ClientHost: '2001:db8:1:2:3:4:5:6' }), makeLog({ ClientHost: '2001:db8:1:2:3:4:5:7' })];
    expect(hosts(applyFilters(logs, settings))).toEqual(['2001:db8:1:2:3:4:5:7']);
  });

  it('[2001:db8::1]:443 matches 2001:db8::1', () => {
    const settings = withSettings({ excludedIPs: ['2001:db8::1'] });
    const logs = [makeLog({ ClientHost: '', ClientAddr: '[2001:db8::1]:443' }), makeLog({ ClientHost: '2001:db8::2' })];
    expect(hosts(applyFilters(logs, settings))).toEqual(['2001:db8::2']);
  });

  it('an IPv6 CIDR exclusion hides the range and keeps the rest', () => {
    const settings = withSettings({ excludedIPs: ['2001:db8:1::/48'] });
    const logs = [
      makeLog({ ClientHost: '2001:db8:1:2:3:4:5:6' }),
      makeLog({ ClientHost: '[2001:db8:1::9]:443' }),
      makeLog({ ClientHost: '2001:db8:2::1' }),
    ];
    expect(hosts(applyFilters(logs, settings))).toEqual(['2001:db8:2::1']);
  });

  it('an IPv4 CIDR exclusion hides the range and keeps the rest', () => {
    const settings = withSettings({ excludedIPs: ['198.51.100.0/24'] });
    const logs = [makeLog({ ClientHost: '198.51.100.23' }), makeLog({ ClientHost: '198.51.101.23' })];
    expect(hosts(applyFilters(logs, settings))).toEqual(['198.51.101.23']);
  });

  it('a forwarded IPv6 client is read whole', () => {
    const settings = withSettings({ excludedIPs: ['2001:db8::7'] });
    const log = makeLog({ ClientHost: '192.0.2.1', 'request_X-Forwarded-For': '2001:db8::7, 192.0.2.1' });
    expect(applyFilters([log], settings)).toHaveLength(0);
  });

  it('replacing the client address keeps an IPv6 address whole and its port', () => {
    const settings = withSettings({ proxySettings: { ...defaultFilterSettings.proxySettings, replaceClientIP: true } });
    const log = makeLog({ ClientAddr: '192.0.2.1:51000', ClientHost: '192.0.2.1', 'request_X-Real-IP': '2001:db8::7' });
    const [out] = applyFilters([log], settings);
    expect(out.ClientHost).toBe('2001:db8::7');
    expect(out.ClientAddr).toBe('[2001:db8::7]:51000');
  });

  it('cuts no address at a colon in the filter code', () => {
    const source = readFileSync(fileURLToPath(new URL('./filter-utils.ts', import.meta.url)), 'utf8');
    expect(source.includes(".split(':')")).toBe(false);
  });
});

describe('client addresses from the headers of a v4 record', () => {
  // As the server sends them: names in Go's canonical form, not as typed.
  const record = (n: number, request: Record<string, string>) =>
    fromStreamEvent(streamLogEvent('agt-a', n, n, { clientHost: '203.0.113.200', clientAddr: '203.0.113.200:51000', headers: { request, origin: {}, downstream: {} } }).data);
  const log = record(1, {
    'Cf-Connecting-Ip': '198.51.100.101',
    'X-Real-Ip': '203.0.113.11',
    'X-Forwarded-For': '192.0.2.50, 10.0.0.1',
    'X-Example-Client-Ip': '192.0.2.201',
  });
  const off = { enableCFHeaders: false, enableXRealIP: false, enableXForwardedFor: false, customHeaders: [], replaceClientIP: false };
  const proxy = (changes: Partial<FilterSettings['proxySettings']>) => withSettings({ proxySettings: { ...off, ...changes } });

  it.each([
    ['Cloudflare', { enableCFHeaders: true }, '198.51.100.101'],
    ['X-Real-IP', { enableXRealIP: true }, '203.0.113.11'],
    ['X-Forwarded-For', { enableXForwardedFor: true }, '192.0.2.50'],
    ['a custom header', { customHeaders: ['X-Example-Client-IP'] }, '192.0.2.201'],
    ['a custom header in small letters', { customHeaders: ['x-example-client-ip'] }, '192.0.2.201'],
    ['every header, Cloudflare first', { enableCFHeaders: true, enableXRealIP: true, enableXForwardedFor: true }, '198.51.100.101'],
    ['no header', {}, '203.0.113.200'],
  ])('%s', (_, changes, want) => {
    expect(clientIPOf(log, proxy(changes))).toBe(want);
    // The same address is filtered on and, when asked for, shown.
    expect(applyFilters([log], { ...proxy(changes), excludedIPs: [want] })).toHaveLength(0);
    expect(applyFilters([log], { ...proxy(changes), excludedIPs: ['198.51.100.1'] })).toHaveLength(1);
    const [shown] = applyFilters([log], proxy({ ...changes, replaceClientIP: true }));
    expect(shown.ClientHost).toBe(want);
  });

  it.each([['REDACTED'], ['unknown'], [''], ['198.51.100.999']])('passes over %j for the next header, then the logged client', (value) => {
    const settings = proxy({ enableCFHeaders: true, enableXRealIP: true });
    expect(clientIPOf(record(2, { 'Cf-Connecting-Ip': value, 'X-Real-Ip': '2001:db8::7' }), settings)).toBe('2001:db8::7');
    expect(clientIPOf(record(3, { 'Cf-Connecting-Ip': value }), settings)).toBe('203.0.113.200');
  });

  it('reads the browser and referrer whatever case they were logged in', () => {
    const read = record(4, { 'user-agent': 'ExampleBrowser/1.0', REFERER: 'https://app.example.com/' });
    expect(read).toMatchObject({ RequestUserAgent: 'ExampleBrowser/1.0', RequestReferer: 'https://app.example.com/' });
  });
});

describe('address patterns', () => {
  it('stores a range as its network', () => {
    expect(parseIPPattern('198.51.100.9/24')?.canonical).toBe('198.51.100.0/24');
    expect(parseIPPattern('2001:db8:1:2::5/32')?.canonical).toBe('2001:db8::/32');
    expect(parseIPPattern('[2001:db8::1]:443')?.canonical).toBe('2001:db8::1');
  });

  it('refuses text that is not an address or range', () => {
    for (const bad of ['', 'unknown', '198.51.100.0/33', '2001:db8::/129', '198.51.100.0/x', '2001:db8::1::2']) {
      expect(parseIPPattern(bad)).toBeNull();
    }
  });

  it('never mixes IPv4 and IPv6', () => {
    expect(matchesIPPattern('192.0.2.1', parseIPPattern('::/0'))).toBe(false);
    expect(matchesIPPattern('2001:db8::1', parseIPPattern('0.0.0.0/0'))).toBe(false);
  });
});

describe('conditions', () => {
  it('response time: more than hides slow requests (#171, D#175)', () => {
    const settings = withSettings({
      customConditions: [condition({ type: 'response-time', operator: 'greater_than', value: '500' })],
    });
    const logs = [makeLog({ Duration: 900_000_000, ClientHost: '203.0.113.1' }), makeLog({ Duration: 20_000_000, ClientHost: '203.0.113.2' })];
    expect(hosts(applyFilters(logs, settings))).toEqual(['203.0.113.2']);
  });

  it('response time: a record that logged none is neither fast nor slow', () => {
    const settings = withSettings({
      customConditions: [condition({ type: 'response-time', operator: 'less_than', value: '50', mode: 'include' })],
    });
    const notLogged = { ...makeLog({ Duration: 0 }), record: { durationMs: null } } as TraefikLog;
    expect(applyFilters([notLogged], settings)).toHaveLength(0);
  });

  it('missing router or service: only shows requests Traefik routed nowhere (#119, D#179)', () => {
    const settings = withSettings({ customConditions: [condition({ type: 'missing-route', value: '', mode: 'include' })] });
    const logs = [
      makeLog({ ClientHost: '203.0.113.1', RouterName: '', ServiceName: '' }),
      makeLog({ ClientHost: '203.0.113.2', RouterName: 'web@docker', ServiceName: '-' }),
      makeLog({ ClientHost: '203.0.113.3', RouterName: 'web@docker', ServiceName: 'web@docker' }),
    ];
    expect(hosts(applyFilters(logs, settings))).toEqual(['203.0.113.1', '203.0.113.2']);
  });

  it('hidden services disappear from every view (#60, D#61)', () => {
    const settings = withSettings({ hiddenServices: ['Uptime-Probe@docker'] });
    const logs = [makeLog({ ServiceName: 'uptime-probe@docker', ClientHost: '203.0.113.1' }), makeLog({ ClientHost: '203.0.113.2' })];
    expect(hosts(applyFilters(logs, settings))).toEqual(['203.0.113.2']);
    expect(getActiveFilterSummary(settings)).toContain('1 service hidden');
  });

  it('private addresses are hidden when asked, IPv6 included (#9)', () => {
    const settings = withSettings({ excludePrivateIPs: true });
    const logs = ['10.0.0.12', 'fd12:3456:789a::1', '[fe80::1%eth0]:80', '203.0.113.7', '2001:db8::1'].map((h) => makeLog({ ClientHost: h }));
    expect(hosts(applyFilters(logs, settings))).toEqual(['203.0.113.7', '2001:db8::1']);
  });

  it("own network: the session's network as a range hides my requests (D#44)", () => {
    const settings = withSettings({ customConditions: [condition({ type: 'ip', operator: 'equals', value: '2001:db8:abcd::/48' })] });
    const logs = [makeLog({ ClientHost: '2001:db8:abcd:12::7' }), makeLog({ ClientHost: '2001:db8:abce::7' })];
    expect(hosts(applyFilters(logs, settings))).toEqual(['2001:db8:abce::7']);
  });

  it('status class and single codes', () => {
    const settings = withSettings({ customConditions: [condition({ type: 'status', value: '4xx', mode: 'include' })] });
    const logs = [404, 429, 500, 200].map((s, i) => makeLog({ DownstreamStatus: s, ClientHost: `203.0.113.${i + 1}` }));
    expect(applyFilters(logs, settings).map((l) => l.DownstreamStatus)).toEqual([404, 429]);
  });

  it('path prefix, user agent, service and router', () => {
    const settings = withSettings({
      customConditions: [
        condition({ type: 'path', operator: 'starts_with', value: '/health' }),
        condition({ type: 'user-agent', operator: 'contains', value: 'probe' }),
        condition({ type: 'router', operator: 'equals', value: 'Admin@file' }),
      ],
    });
    const logs = [
      makeLog({ RequestPath: '/healthz', ClientHost: '203.0.113.1' }),
      makeLog({ RequestUserAgent: 'Uptime-Probe/2', ClientHost: '203.0.113.2' }),
      makeLog({ RouterName: 'admin@file', ClientHost: '203.0.113.3' }),
      makeLog({ RequestPath: '/shop/health', ClientHost: '203.0.113.4' }),
    ];
    expect(hosts(applyFilters(logs, settings))).toEqual(['203.0.113.4']);
  });

  it('country: reads the lookup, and an address not looked up yet is neither in nor out', () => {
    const settings = withSettings({ customConditions: [condition({ type: 'country', value: 'de', mode: 'include' })] });
    const places: Record<string, string> = { '203.0.113.1': 'DE', '2001:db8::1': 'DE', '203.0.113.2': 'FR' };
    const logs = ['203.0.113.1', '[2001:db8::1]:443', '203.0.113.2', '203.0.113.3'].map((h) => makeLog({ ClientHost: h }));
    const out = applyFilters(logs, settings, undefined, { countryOf: (ip) => places[ip] ?? null });
    expect(hosts(out)).toEqual(['203.0.113.1', '[2001:db8::1]:443']);
  });

  it('a disabled condition does nothing', () => {
    const settings = withSettings({ customConditions: [condition({ type: 'status', value: '200', enabled: false })] });
    expect(applyFilters([makeLog()], settings)).toHaveLength(1);
  });
});

describe('duplicates and editing (#168, #121)', () => {
  it('the same condition written twice is a duplicate', () => {
    const pairs: [Partial<FilterCondition>, Partial<FilterCondition>][] = [
      [{ type: 'ip', value: '2001:DB8::1' }, { type: 'ip', value: '[2001:db8:0::1]:443', name: 'other name' }],
      [{ type: 'ip', value: '198.51.100.9/24' }, { type: 'ip', value: '198.51.100.0/24' }],
      [{ type: 'status', value: '4XX' }, { type: 'status', value: '4xx' }],
      [{ type: 'service', value: 'Web@Docker' }, { type: 'service', value: ' web@docker ' }],
      [{ type: 'custom', field: 'ServiceName', value: 'web' }, { type: 'service', value: 'web' }],
      [{ type: 'response-time', operator: 'greater_than', value: '500' }, { type: 'response-time', operator: 'greater_than', value: '500.0' }],
      [{ type: 'missing-route', value: '' }, { type: 'missing-route', value: 'anything' }],
    ];
    for (const [a, b] of pairs) {
      expect(canonicalConditionKey(condition(a))).toBe(canonicalConditionKey(condition(b)));
    }
  });

  it('different mode, operator or value is not a duplicate', () => {
    const base = condition({ type: 'status', value: '404' });
    expect(canonicalConditionKey(base)).not.toBe(canonicalConditionKey(condition({ type: 'status', value: '404', mode: 'include' })));
    expect(canonicalConditionKey(base)).not.toBe(canonicalConditionKey(condition({ type: 'status', value: '405' })));
    expect(canonicalConditionKey(base)).not.toBe(canonicalConditionKey(condition({ type: 'status', value: '404', operator: 'not_equals' })));
  });

  it('editing a condition does not count itself as its duplicate', () => {
    const existing = condition({ id: 'a', type: 'status', value: '404' });
    const other = condition({ id: 'b', type: 'status', value: '500' });
    const edited = { ...existing, name: 'renamed' };
    expect(findDuplicateCondition([existing, other], edited, 'a')).toBeUndefined();
    expect(findDuplicateCondition([existing, other], { ...existing, value: '500' }, 'a')?.id).toBe('b');
  });
});

describe('validation', () => {
  it.each([
    [{ type: 'ip', value: '2001:db8::/129' }, /IPv4 or IPv6/],
    [{ type: 'ip', value: 'unknown' }, /IPv4 or IPv6/],
    [{ type: 'status', value: '42' }, /100 to 599/],
    [{ type: 'status', value: '4xx', operator: 'greater_than' }, /"is"/],
    [{ type: 'response-time', operator: 'greater_than', value: 'slow' }, /milliseconds/],
    [{ type: 'response-time', operator: 'equals', value: '5' }, /more than/],
    [{ type: 'country', value: 'Germany' }, /two-letter/],
    [{ type: 'path', operator: 'regex', value: '(' }, /regular expression/],
    [{ type: 'path', value: '   ' }, /Enter a value/],
    [{ type: 'path', operator: 'equals', value: 'health' }, /starts with \//],
    [{ type: 'path', operator: 'contains', value: 'a b' }, /can’t contain spaces/],
    [{ type: 'path', operator: 'contains', value: 'a'.repeat(501) }, /at most 500/],
    [{ type: 'service', value: 'web app' }, /has no spaces/],
    [{ type: 'router', value: 'web app' }, /has no spaces/],
    [{ type: 'response-time', operator: 'greater_than', value: '86400001' }, /one day/],
    [{ type: 'response-time', operator: 'less_than', value: '0' }, /less than 0 ms/],
  ] as [Partial<FilterCondition>, RegExp][])('refuses %o', (overrides, message) => {
    expect(validateCondition(condition(overrides))).toMatch(message);
  });

  it('accepts good conditions', () => {
    expect(validateCondition(condition({ type: 'ip', value: '[2001:db8::1]:443' }))).toBeNull();
    expect(validateCondition(condition({ type: 'status', value: '5xx' }))).toBeNull();
    expect(validateCondition(condition({ type: 'response-time', operator: 'less_than', value: '12.5' }))).toBeNull();
    expect(validateCondition(condition({ type: 'missing-route', value: '' }))).toBeNull();
    expect(validateCondition(condition({ type: 'path', operator: 'ends_with', value: '.js' }))).toBeNull();
    expect(validateCondition(condition({ type: 'path', operator: 'regex', value: '^/a b' }))).toBeNull();
    expect(validateCondition(condition({ type: 'service', value: 'web@docker' }))).toBeNull();
  });
});

describe('descriptions and facets', () => {
  it('describes a condition in a few words', () => {
    expect(describeCondition(condition({ type: 'status', value: '4xx', mode: 'include' }))).toBe('Only: Status is 4xx');
    expect(describeCondition(condition({ type: 'response-time', operator: 'greater_than', value: '500' }))).toBe(
      'Hide: Response time more than 500 ms',
    );
  });

  it('counts the most common values on screen (#54, D#55)', () => {
    const logs = [
      makeLog({ ServiceName: 'web' }),
      makeLog({ ServiceName: 'api' }),
      makeLog({ ServiceName: 'web' }),
      makeLog({ ServiceName: '' }),
    ];
    expect(facetValues(logs, 'service', defaultFilterSettings)).toEqual([
      { value: 'web', count: 2 },
      { value: 'api', count: 1 },
    ]);
    expect(facetValues([makeLog({ ClientHost: '[2001:db8::1]:443' })], 'ip', defaultFilterSettings)).toEqual([
      { value: '2001:db8::1', count: 1 },
    ]);
  });
});

describe('speed', () => {
  it('filters 5,000 records with every kind of condition', () => {
    const logs = Array.from({ length: 5000 }, (_, i) =>
      makeLog({
        ClientHost: i % 2 ? `2001:db8:${(i % 300).toString(16)}::${i.toString(16)}` : `203.0.113.${i % 250}`,
        DownstreamStatus: 200 + (i % 4) * 100,
      }),
    );
    const settings = withSettings({
      excludedIPs: ['2001:db8:1::/48', '203.0.113.0/28'],
      excludePrivateIPs: true,
      hiddenServices: ['probe'],
      customConditions: [
        condition({ type: 'status', value: '5xx' }),
        condition({ type: 'response-time', operator: 'greater_than', value: '1000' }),
        condition({ type: 'path', operator: 'starts_with', value: '/health' }),
      ],
    });
    const started = performance.now();
    const out = applyFilters(logs, settings);
    const elapsed = performance.now() - started;
    expect(out.length).toBeGreaterThan(0);
    expect(out.length).toBeLessThan(logs.length);
    // Generous ceiling for slow CI machines; the measured time goes in the evidence.
    expect(elapsed).toBeLessThan(1000);
  });
});
