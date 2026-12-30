// The dashboard's shared selection (T18.5, D#184), end to end: a service
// picked in the traffic ranking highlights its rows in the log table, a
// country picked in the geography table is selected in the clients' country
// ranking too, and switching agents clears every pick.
import { readFileSync } from 'node:fs';
import path from 'node:path';
import { expect, test, type Page } from '@playwright/test';
import { mockSessions, viewerA, type FakeServer } from './support/auth';
import { mockLogStream } from './support/log-stream';

const viewer = { ...viewerA, permissions: [...viewerA.permissions, 'geography:read'], agentAccess: { all: true, agentIds: [] } };

function agent(id: string, name: string) {
  return {
    id,
    name,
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
}

const A = agent('agt_select_a', 'Synthetic Select A');
const B = agent('agt_select_b', 'Synthetic Select B');
const fixtures = path.resolve(__dirname, '..', '..', '..', 'api', 'fixtures');
const body = (op: string, file = 'valid.json') => JSON.parse(readFileSync(path.join(fixtures, op, file), 'utf8')).response.body;

const clients = body('getClientMetrics');
clients.top.countries = { ...clients.top.countries, items: [{ key: 'DE', requests: 6 }, { key: 'FR', requests: 3 }], otherRequests: 0 };

// Records 31 to 40, the newest and so the rows on screen, are svc-00@docker,
// the first service in the traffic ranking.
const svc = Object.fromEntries(Array.from({ length: 10 }, (_, i) => [i + 31, { serviceName: 'svc-00@docker' }]));

async function open(page: Page) {
  const server: FakeServer = { signedIn: viewer };
  await mockSessions(page, server, [
    { method: 'GET', path: '/api/v1/agents', body: { items: [A, B], nextCursor: null } },
    { method: 'GET', path: '/api/v1/me/agent-selection', body: { agentIds: [A.id], updatedAt: '2026-01-02T03:04:05.678Z' } },
    { method: 'GET', path: '/api/v1/geography/countries', body: body('getGeographyCountries', 'aggregate-two-agents.json') },
    { method: 'GET', path: '/api/v1/metrics/clients', body: clients },
  ]);
  await mockLogStream(page, { totals: { [A.id]: 40, [B.id]: 5 }, records: { [A.id]: svc } });
  await page.goto('dashboard');
}

async function chooseAgent(page: Page, name: string) {
  await page.getByRole('combobox', { name: 'Agent' }).click();
  await page.getByRole('option', { name: new RegExp(name) }).click();
}

test('a service picked in traffic highlights its log rows, and an agent switch clears it', async ({ page }) => {
  await open(page);
  await page.getByRole('tab', { name: 'Traffic' }).click();
  const services = page.getByRole('group', { name: 'Top Services' });
  await services.getByRole('button', { name: /^svc-00@docker/ }).click();
  await expect(services.getByRole('button', { name: /^svc-00@docker/ })).toHaveAttribute('aria-pressed', 'true');

  await page.getByRole('tab', { name: 'Logs' }).click();
  const linked = page.getByTestId('linked-selection');
  await expect(linked).toContainText('service svc-00@docker');
  await expect(linked).toContainText('10 of 40 loaded records match');
  await expect(page.locator('[role="row"][data-linked="true"]').first()).toBeVisible();

  await chooseAgent(page, B.name);
  await expect(page.getByTestId('linked-selection')).toHaveCount(0);
  await expect(page.locator('[role="row"][data-linked="true"]')).toHaveCount(0);
  await page.getByRole('tab', { name: 'Traffic' }).click();
  await expect(page.getByRole('group', { name: 'Top Services' }).getByRole('button', { name: /^svc-00@docker/ })).toHaveAttribute('aria-pressed', 'false');
});

test('a country picked in the geography table is selected in the clients ranking, and Clear selection clears both', async ({ page }) => {
  await open(page);
  await page.getByRole('tab', { name: 'Geography' }).click();
  await page.getByRole('table', { name: 'Requests by location' }).getByRole('button', { name: 'France' }).click();

  await page.getByRole('tab', { name: 'Clients' }).click();
  const countries = page.getByRole('group', { name: 'Countries' });
  await expect(countries.getByRole('button', { name: /^France \(FR\)/ })).toHaveAttribute('aria-pressed', 'true');
  await countries.getByRole('button', { name: /^Germany \(DE\)/ }).click();

  await page.getByRole('tab', { name: 'Geography' }).click();
  const table = page.getByRole('table', { name: 'Requests by location' });
  await expect(table.getByRole('button', { name: 'Germany' })).toHaveAttribute('aria-pressed', 'true');
  await expect(table.getByRole('button', { name: 'France' })).toHaveAttribute('aria-pressed', 'false');

  await page.getByRole('tab', { name: 'Logs' }).click();
  await expect(page.getByTestId('linked-selection')).toContainText('Germany (DE)');
  await page.getByRole('button', { name: 'Clear selection' }).click();
  await page.getByRole('tab', { name: 'Geography' }).click();
  await expect(page.getByRole('table', { name: 'Requests by location' }).getByRole('button', { name: 'Germany' })).toHaveAttribute('aria-pressed', 'false');
});
