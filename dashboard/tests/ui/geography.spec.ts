// The clients and geography sections read the server's summaries (T17.3):
// the browser makes no location lookup over five refresh cycles (#232), a
// full IPv6 address stays whole in the clients view, and the geography table
// shows the totals of the T14.4 server fixture, adding up to its total.
// Addresses are documentation ranges and private ranges only.
import { readFileSync } from 'node:fs';
import path from 'node:path';
import { expect, test, type Page } from '@playwright/test';
import { mockSessions, viewerA, type FakeServer } from './support/auth';
import { mockLogStream } from './support/log-stream';

const T0 = Date.parse('2026-01-02T10:05:00.000Z');

const viewer = {
  ...viewerA,
  permissions: [...viewerA.permissions, 'geography:read'],
  agentAccess: { all: true, agentIds: [] },
};

const A = {
  id: 'agt_geo_a',
  name: 'Synthetic Geo A',
  url: 'http://127.0.0.1:9/',
  enabled: true,
  source: 'dashboard',
  description: null,
  tokenSet: false,
  status: 'online',
  lastCheckedAt: '2026-01-02T03:04:05.678Z',
  createdAt: '2026-01-02T03:04:05.678Z',
  updatedAt: '2026-01-02T03:04:05.678Z',
};

const fixtureDir = path.resolve(__dirname, '..', '..', '..', 'api', 'fixtures', 'getGeographyCountries');
const twoAgents = JSON.parse(readFileSync(path.join(fixtureDir, 'aggregate-two-agents.json'), 'utf8')).response.body;

const clientsBody = {
  interval: twoAgents.interval,
  totals: { requests: 23, uniqueClients: null },
  top: {
    clientIps: { items: [], otherRequests: 23 },
    userAgents: { items: [{ key: 'Chrome', requests: 15 }, { key: 'curl', requests: 8 }], otherRequests: 0 },
    countries: {
      items: [
        { key: 'DE', requests: 6 },
        { key: 'private', requests: 6 },
        { key: 'unknown', requests: 5 },
        { key: 'FR', requests: 3 },
        { key: 'GB', requests: 2 },
        { key: 'US', requests: 1 },
      ],
      otherRequests: 0,
    },
  },
};

// The #232 inputs: a bare IPv6 address, a bracketed one with a port, an
// IPv4 address with a port, a private address and a host name.
const records = {
  1: { clientHost: '2001:db8:1:2:3:4:5:6', clientAddr: '[2001:db8:1:2:3:4:5:6]:51000' },
  2: { clientHost: '', clientAddr: '[2001:db8::1]:443' },
  3: { clientHost: '', clientAddr: '192.0.2.10:51234' },
  4: { clientHost: '10.0.0.5', clientAddr: '10.0.0.5:40000' },
  5: { clientHost: 'client.example.test', clientAddr: '' },
};

interface Seen {
  lookups: string[];
  countries: number;
  clients: number;
}

async function open(page: Page): Promise<Seen> {
  const seen: Seen = { lookups: [], countries: 0, clients: 0 };
  page.on('request', (request) => {
    const url = new URL(request.url());
    if (/\/geography\/lookup$|\/api\/location\//.test(url.pathname)) seen.lookups.push(`${request.method()} ${url.pathname}`);
  });
  const server: FakeServer = { signedIn: viewer };
  await mockSessions(page, server, [
    { method: 'GET', path: '/api/v1/agents', body: { items: [A], nextCursor: null } },
    { method: 'GET', path: '/api/v1/me/agent-selection', body: { agentIds: [A.id], updatedAt: '2026-01-02T03:04:05.678Z' } },
    {
      method: 'GET',
      path: '/api/v1/geography/countries',
      respond: () => {
        seen.countries += 1;
        return { status: 200, body: twoAgents };
      },
    },
    {
      method: 'GET',
      path: '/api/v1/metrics/clients',
      respond: () => {
        seen.clients += 1;
        return { status: 200, body: clientsBody };
      },
    },
  ]);
  await mockLogStream(page, { totals: { [A.id]: 5 }, records: { [A.id]: records } });
  await page.goto('dashboard');
  return seen;
}

test('geography makes no location lookup over five refresh cycles and shows the server totals (#232)', async ({ page }) => {
  await page.clock.install({ time: new Date(T0) });
  const seen = await open(page);
  await page.getByRole('tab', { name: 'Geography' }).click();

  const card = page.getByRole('group', { name: 'Requests by location' });
  await expect(card.getByRole('table', { name: 'Requests by location' })).toBeVisible();
  await expect(card.getByTestId('location-table-total')).toHaveText('Total 23 requests');
  const expected: [RegExp, string][] = [
    [/Germany/, '6'],
    [/France/, '3'],
    [/United Kingdom/, '2'],
    [/United States/, '1'],
    [/Private network/, '6'],
    [/Unknown location/, '5'],
  ];
  for (const [name, count] of expected) {
    await expect(card.getByRole('row', { name })).toContainText(count);
  }
  await expect(card.getByRole('row', { name: /Private network/ })).toContainText('—');

  const before = seen.countries;
  expect(before).toBeGreaterThan(0);
  for (let cycle = 1; cycle <= 5; cycle += 1) {
    await page.clock.runFor(15_000);
    await expect.poll(() => seen.countries).toBeGreaterThanOrEqual(before + cycle);
  }
  expect(seen.lookups).toEqual([]);
});

test('the clients view shows a full IPv6 address and the server rankings (#232)', async ({ page }) => {
  const seen = await open(page);
  await page.getByRole('tab', { name: 'Clients' }).click();

  const addresses = page.getByRole('group', { name: 'Client addresses' });
  await expect(addresses.getByText('2001:db8:1:2:3:4:5:6', { exact: true })).toBeVisible();
  await expect(addresses.getByText('2001:db8::1', { exact: true })).toBeVisible();
  await expect(addresses.getByText('192.0.2.10', { exact: true })).toBeVisible();
  await expect(addresses.getByText('10.0.0.5', { exact: true })).toBeVisible();
  await expect(addresses.getByText('2001:db8:1:2:3:4:5', { exact: true })).toHaveCount(0);
  await expect(addresses.getByRole('button', { name: 'Copy 2001:db8:1:2:3:4:5:6' })).toBeVisible();

  await expect(page.getByRole('group', { name: 'Requests in range' })).toContainText('23');
  await expect(page.getByRole('group', { name: 'Countries' }).getByText('Germany (DE)', { exact: true })).toBeVisible();
  await expect.poll(() => seen.clients).toBeGreaterThan(0);
  expect(seen.lookups).toEqual([]);
});

for (const width of [375, 1440]) {
  test(`the geography table is readable at ${width} px`, async ({ page }) => {
    await page.setViewportSize({ width, height: 900 });
    await open(page);
    await page.getByRole('tab', { name: 'Geography' }).click();
    await expect(page.getByRole('button', { name: 'Germany' })).toBeVisible();
    await expect(page.getByTestId('location-table-total')).toHaveText('Total 23 requests');
  });
}
