// Filters on the dashboard (T17.7): the same condition twice is refused
// (#168), one filter gives the same count in the log table and the client
// chart (#53), an IPv6 address is matched whole (#232), and a saved filter
// set survives a reload.
import { expect, test, type Page } from '@playwright/test';
import { mockSessions, viewerA, type FakeServer } from './support/auth';
import { mockLogStream } from './support/log-stream';

const viewer = { ...viewerA, agentAccess: { all: true, agentIds: [] } };

const A = {
  id: 'agt_filters_a',
  name: 'Synthetic Filters A',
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

// 20 records: 1-5 answered 404, 6 and 7 from neighbouring IPv6 addresses.
const RECORDS = {
  [A.id]: {
    1: { downstreamStatus: 404 },
    2: { downstreamStatus: 404 },
    3: { downstreamStatus: 404 },
    4: { downstreamStatus: 404 },
    5: { downstreamStatus: 404 },
    6: { clientHost: '2001:db8:1:2:3:4:5:6', clientAddr: '[2001:db8:1:2:3:4:5:6]:443' },
    7: { clientHost: '2001:db8:1:2:3:4:5:7', clientAddr: '[2001:db8:1:2:3:4:5:7]:443' },
  },
};

async function open(page: Page) {
  const server: FakeServer = { signedIn: viewer };
  await mockSessions(page, server, [
    { method: 'GET', path: '/api/v1/agents', body: { items: [A], nextCursor: null } },
    { method: 'GET', path: '/api/v1/me/agent-selection', body: { agentIds: [A.id], updatedAt: '2026-01-02T03:04:05.678Z' } },
  ]);
  await mockLogStream(page, { totals: { [A.id]: 20 }, records: RECORDS });
  await page.goto('dashboard');
  await page.getByRole('tab', { name: 'Logs' }).click();
  await expect(page.getByTestId('log-counts')).toContainText('20 received', { timeout: 15_000 });
}

async function addFilter(page: Page, value: string, kind?: string) {
  const bar = page.getByRole('region', { name: 'Filters' });
  await bar.getByRole('button', { name: 'New filter' }).click();
  if (kind) {
    await bar.getByRole('combobox', { name: 'Filter by' }).click();
    await page.getByRole('option', { name: kind }).click();
  }
  await bar.getByRole('textbox', { name: 'Value' }).fill(value);
  await bar.getByRole('button', { name: 'Add filter' }).click();
}

test('creating the same condition twice is refused (#168)', async ({ page }) => {
  await open(page);
  await addFilter(page, '4xx');
  const chips = page.getByRole('list', { name: 'Filters on' });
  await expect(chips).toContainText('Hide: Status is 4xx');

  await addFilter(page, '4XX');
  await expect(page.getByText('This filter is already on: Hide: Status is 4xx.')).toBeVisible();
  await expect(chips.getByRole('listitem')).toHaveCount(1);
});

test('with one filter on, the log table and the client chart count the same requests (#53)', async ({ page }) => {
  await open(page);
  await addFilter(page, '4xx');
  await expect(page.getByTestId('log-counts')).toContainText('15 shown');
  await expect(page.getByTestId('filtered-count')).toHaveText('5 logs filtered');

  // The clients tab's address list counts the filtered live records (T17.3);
  // its server rankings come from summaries, which filters don't narrow.
  await page.getByRole('tab', { name: 'Clients' }).click();
  await expect(page.getByTestId('client-addresses-summary')).toContainText('Counted from the 15 records');

  // Removing the chip from the keyboard brings every request back.
  await page.getByRole('button', { name: 'Remove filter Hide: Status is 4xx' }).focus();
  await page.keyboard.press('Enter');
  await expect(page.getByTestId('client-addresses-summary')).toContainText('Counted from the 20 records');
});

test('an IPv6 address is matched whole, not cut at a colon (#232)', async ({ page }) => {
  await open(page);
  await addFilter(page, '2001:db8:1:2:3:4:5:6', 'Client address');
  await expect(page.getByTestId('log-counts')).toContainText('19 shown');
});

test('a saved filter set survives a reload and applies again', async ({ page }) => {
  await open(page);
  await addFilter(page, '4xx');

  await page.goto('settings/filters');
  await page.getByRole('textbox', { name: 'Save the filters on now as' }).fill('Hide client errors');
  await page.getByRole('button', { name: 'Save', exact: true }).click();
  await expect(page.getByRole('list', { name: 'Your saved filters' })).toContainText('Hide client errors');

  await page.reload();
  const saved = page.getByRole('list', { name: 'Your saved filters' });
  await expect(saved).toContainText('Hide client errors');
  await expect(saved).toContainText('1 filter');

  // Clear the filter that is on, then apply the saved set.
  await page.getByRole('button', { name: /^Delete Hide: Status is 4xx/ }).click();
  await page.getByRole('button', { name: 'Apply Hide client errors' }).click();
  await page.goto('dashboard');
  await expect(page.getByRole('list', { name: 'Filters on' })).toContainText('Hide: Status is 4xx');
});
