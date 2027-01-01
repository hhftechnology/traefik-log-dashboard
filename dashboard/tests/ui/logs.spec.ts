// The logs section on the v1 stream (T17.4): counts from the store at each
// row limit (#223, D#110), agent switches that never send one agent's
// cursor to another, no stream left open after leaving the dashboard, pause
// and resume (#80), no "Invalid Date" (#111, D#114), and sign-out clearing
// the user's cached records.
import { expect, test, type Page } from '@playwright/test';
import { mockSessions, viewerA, type FakeServer } from './support/auth';
import type { MockOverride } from './support/api-mocks';
import { mockLogStream, type FakeStreamOptions } from './support/log-stream';

const viewer = { ...viewerA, agentAccess: { all: true, agentIds: [] } };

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

const A = agent('agt_logs_a', 'Synthetic Logs A');
const B = agent('agt_logs_b', 'Synthetic Logs B');

interface OpenOptions {
  user?: typeof viewer;
  extra?: MockOverride[];
  prefs?: Record<string, unknown>;
}

async function open(page: Page, stream: FakeStreamOptions, rowLimit?: number, options: OpenOptions = {}) {
  const user = options.user ?? viewer;
  const server: FakeServer = { signedIn: user };
  await mockSessions(page, server, [
    { method: 'GET', path: '/api/v1/agents', body: { items: [A, B], nextCursor: null } },
    { method: 'GET', path: '/api/v1/me/agent-selection', body: { agentIds: [A.id], updatedAt: '2026-01-02T03:04:05.678Z' } },
    ...(options.extra ?? []),
  ]);
  const fake = await mockLogStream(page, stream);
  const prefs = { ...(rowLimit ? { rowLimit } : {}), ...options.prefs };
  if (Object.keys(prefs).length > 0) {
    // Only on the first load, so a test can check what the app itself kept.
    await page.addInitScript(
      ([key, value]) => {
        if (!sessionStorage.getItem('tld-test-seeded')) {
          localStorage.setItem(key, value);
          sessionStorage.setItem('tld-test-seeded', '1');
        }
      },
      ['tld-table-prefs', JSON.stringify({ users: { [user.id]: { logs: prefs } } })] as const,
    );
  }
  await page.goto('dashboard');
  await page.getByRole('tab', { name: 'Logs' }).click();
  return fake;
}

const counts = (page: Page) => page.getByTestId('log-counts');

for (const limit of [1000, 2000, 5000]) {
  test(`with a row limit of ${limit.toLocaleString('en-US')}, 5,000 streamed records count as loaded and received`, async ({ page }) => {
    await open(page, { totals: { [A.id]: 5000 } }, limit);
    const n = limit.toLocaleString('en-US');
    await expect(counts(page)).toHaveText(`${n} shown · ${n} loaded · 5,000 received`, { timeout: 15_000 });
  });
}

test('a new browser and "Load recent" ask for as many recent records as the table shows', async ({ page }) => {
  const stream = await open(page, { totals: { [A.id]: 20 } }, 500);
  await expect(counts(page)).toHaveText('20 shown · 20 loaded · 20 received');
  expect(stream.requests[0]).toEqual({ agentId: A.id, lastEventId: null, tail: '500' });

  const before = stream.requests.length;
  await page.getByRole('button', { name: 'Load recent' }).click();
  await expect.poll(() => stream.requests.length).toBeGreaterThan(before);
  expect(stream.requests[before]).toEqual({ agentId: A.id, lastEventId: null, tail: '500' });
  await expect(counts(page)).toHaveText('20 shown · 20 loaded · 20 received');
});

test('the Logs section starts with a heading, and its cards come one level below', async ({ page }) => {
  await open(page, { totals: { [A.id]: 20 } });
  const section = page.getByRole('region', { name: 'Logs', exact: true });
  await expect(section.getByRole('heading', { level: 2 })).toHaveText(['Logs']);
  await expect(section.getByRole('heading', { name: 'Recent errors', level: 3 })).toBeVisible();
});

test('switching agents and back keeps each agent its own records and cursor', async ({ page }) => {
  const stream = await open(page, { totals: { [A.id]: 5000, [B.id]: 300 }, perConnection: 1000 });
  await expect(counts(page)).toContainText('5,000 received', { timeout: 15_000 });

  await page.getByRole('combobox', { name: 'Agent' }).click();
  await page.getByRole('option', { name: /Synthetic Logs B/ }).click();
  await expect(counts(page)).toHaveText('300 shown · 300 loaded · 300 received');

  await page.getByRole('combobox', { name: 'Agent' }).click();
  await page.getByRole('option', { name: /Synthetic Logs A/ }).click();
  await expect(counts(page)).toHaveText('1,000 shown · 1,000 loaded · 5,000 received');

  // Every cursor went back to the agent it came from, and A resumed from its own.
  for (const request of stream.requests) {
    if (request.lastEventId) expect(request.lastEventId.startsWith(`cur_${request.agentId}_`)).toBe(true);
  }
  await expect.poll(() => stream.requests.filter((r) => r.agentId === A.id && r.lastEventId === `cur_${A.id}_5000`).length).toBeGreaterThan(0);
});

test('after 20 switches between pages no stream is left open', async ({ page }) => {
  // The idle stream asks to be resumed every 300 ms, so a stream left running
  // would keep asking.
  const stream = await open(page, { totals: { [A.id]: 50 }, idleRetryMs: 300 });
  await expect(counts(page)).toContainText('50 received');
  const nav = (name: string) => page.getByRole('link', { name, exact: true }).filter({ visible: true }).first();
  for (let i = 0; i < 20; i += 1) {
    await nav(i % 2 === 0 ? 'General' : 'Dashboard').click();
  }
  await nav('General').click();
  await expect(page.getByRole('heading', { name: 'Settings', exact: true })).toBeVisible();
  const before = stream.requests.length;
  await page.waitForTimeout(1_500);
  expect(stream.requests.length).toBe(before);

  // Coming back resumes from the agent's own cursor.
  await nav('Dashboard').click();
  await expect.poll(() => stream.requests.at(-1)?.lastEventId).toBe(`cur_${A.id}_50`);
});

test('pause holds the view and resume shows what arrived, in order', async ({ page }) => {
  const stream = await open(page, { totals: { [A.id]: 3 }, idleRetryMs: 300 });
  await expect(counts(page)).toHaveText('3 shown · 3 loaded · 3 received');

  await page.getByRole('button', { name: 'Pause', exact: true }).click();
  stream.totals[A.id] = 8;
  await expect(counts(page)).toHaveText('3 shown · 3 loaded · 8 received · 5 waiting');
  await expect(page.getByText('/items/8', { exact: true })).toHaveCount(0);

  await page.getByRole('button', { name: 'Resume', exact: true }).click();
  await expect(counts(page)).toHaveText('8 shown · 8 loaded · 8 received');
  await expect(page.getByText('/items/8', { exact: true })).toBeVisible();
});

test('a record without a readable time says so, never "Invalid Date"', async ({ page }) => {
  await open(page, { totals: { [A.id]: 3 }, records: { [A.id]: { 2: { timestamp: null } } } });
  await expect(counts(page)).toContainText('3 received');
  await expect(page.getByText('Unknown time')).toBeVisible();
  await expect(page.getByText('Invalid Date')).toHaveCount(0);
});

test('sign-out clears the signed-in user’s cached records', async ({ page }) => {
  await open(page, { totals: { [A.id]: 20 } });
  await expect(counts(page)).toContainText('20 received');
  // The same read of the app's IndexedDB store as the shell tests.
  const cacheKeys = () =>
    page.evaluate(async () => {
      const keys: string[] = await new Promise((resolve) => {
        const request = indexedDB.open('keyval-store');
        request.onupgradeneeded = () => request.result.createObjectStore('keyval');
        request.onsuccess = () => {
          const db = request.result;
          if (!db.objectStoreNames.contains('keyval')) {
            db.close();
            resolve([]);
            return;
          }
          const all = db.transaction('keyval').objectStore('keyval').getAllKeys();
          all.onsuccess = () => {
            resolve((all.result as IDBValidKey[]).map(String));
            db.close();
          };
          all.onerror = () => {
            resolve([]);
            db.close();
          };
        };
        request.onerror = () => resolve([]);
      });
      return keys;
    });

  await test.step('the records are cached under the user and agent', async () => {
    // Saves are debounced by 2 s.
    await expect.poll(cacheKeys, { timeout: 10_000 }).toContain(`tld:v4:logs2:${viewer.id}:${A.id}`);
  });

  await test.step('sign out', async () => {
    const account = page.getByRole('button', { name: /^Account:/ });
    // Every header control is shown here; the account menu must still fit.
    const box = await account.boundingBox();
    const view = page.viewportSize();
    expect(box && view && box.x >= 0 && box.x + box.width <= view.width, JSON.stringify({ box, view })).toBe(true);
    await account.click({ timeout: 10_000 });
    await page.getByRole('menuitem', { name: 'Sign out' }).click({ timeout: 10_000 });
    await expect(page.getByRole('heading', { name: 'Sign in', exact: true })).toBeVisible();
  });

  await test.step('nothing of the user’s is cached', async () => {
    expect((await cacheKeys()).filter((key) => key.startsWith('tld:'))).toEqual([]);
  });
});

test('sorting and the column choice are kept for the user across a reload (#96, D#20)', async ({ page }) => {
  await open(page, { totals: { [A.id]: 5 }, records: { [A.id]: { 3: { downstreamStatus: 503 } } } });
  await expect(counts(page)).toContainText('5 received');

  const status = page.getByRole('columnheader', { name: 'Status' });
  await status.click();
  await expect(status).toHaveAttribute('aria-sort', /ascending|descending/);
  const direction = await status.getAttribute('aria-sort');
  await page.getByRole('button', { name: 'Columns' }).click();
  await page.getByRole('menuitemcheckbox', { name: 'Host' }).click();
  await page.keyboard.press('Escape');
  await expect(page.getByRole('columnheader', { name: 'Host' })).toBeVisible();

  await page.reload();
  await page.getByRole('tab', { name: 'Logs' }).click();
  await expect(status).toHaveAttribute('aria-sort', direction ?? '');
  await expect(page.getByRole('columnheader', { name: 'Host' })).toBeVisible();
});

test('a long path is cut short on screen but kept whole for hover and screen readers (#98, #18)', async ({ page }) => {
  const long = `/reports/${'segment/'.repeat(40)}end?page=2`;
  await open(page, { totals: { [A.id]: 1 }, records: { [A.id]: { 1: { requestPath: long } } } });
  const cell = page.getByTitle(long, { exact: true }).first();
  await expect(cell).toBeVisible();
  await expect(cell).toHaveText(long);
});

test('country and city come from the server’s lookup (#97)', async ({ page }) => {
  await open(page, { totals: { [A.id]: 2 } }, undefined, {
    user: { ...viewer, permissions: [...viewer.permissions, 'geography:read'] },
    prefs: { columns: { geoCountry: true, geoCity: true } },
    extra: [
      {
        method: 'POST',
        path: '/api/v1/geography/lookup',
        body: { items: [{ address: '203.0.113.10', kind: 'public', countryCode: 'FR', city: 'Paris', latitude: null, longitude: null }] },
      },
    ],
  });
  await expect(page.getByRole('columnheader', { name: 'Country' })).toBeVisible();
  await expect(page.getByRole('cell', { name: 'FR' }).first()).toBeVisible();
  await expect(page.getByRole('cell', { name: 'Paris' }).first()).toBeVisible();
});

const archiveRecord = (id: string) => ({
  id,
  time: '2026-01-02T03:04:05.678Z',
  clientIp: '203.0.113.0',
  method: 'GET',
  host: 'app.example.test',
  path: `/orders/${id}`,
  queryString: null,
  status: 502,
  durationMs: 125,
  sizeBytes: 5120,
  service: 'orders@docker',
  router: 'orders@docker',
  entryPoint: 'websecure',
});

test('archive search shows only with the permission, and pages with the server’s token', async ({ page }) => {
  const seen: string[] = [];
  await open(page, { totals: { [A.id]: 1 } }, undefined, {
    user: { ...viewer, permissions: [...viewer.permissions, 'logs:read-sensitive'] },
    extra: [
      {
        method: 'GET',
        path: `/api/v1/agents/${A.id}/archive/records`,
        respond: (request) => {
          const query = new URL(request.url()).searchParams;
          seen.push(query.toString());
          const second = query.get('cursor') === 'tok_2';
          return {
            status: 200,
            body: {
              items: second ? [archiveRecord('2')] : [archiveRecord('1')],
              nextCursor: second ? null : 'tok_2',
              range: { oldest: '2026-01-01T12:00:00.000Z', newest: '2026-01-02T03:10:00.000Z' },
              status: 'recording',
            },
          };
        },
      },
    ],
  });
  const region = page.getByRole('region', { name: 'Search archived requests' });
  await expect(region.getByText('/orders/1')).toBeVisible();
  await expect(region.getByTestId('archive-range')).toContainText('The archive holds requests from');

  // On a phone the results scroll inside their card, not the page with them.
  const size = page.viewportSize()!;
  await page.setViewportSize({ width: 375, height: 812 });
  await expect.poll(() => region.getByRole('region', { name: 'Archived requests' }).evaluate((element) => element.scrollWidth - element.clientWidth)).toBeGreaterThan(0);
  expect(await page.evaluate(() => { const main = document.querySelector('main')!; return main.scrollWidth - main.clientWidth; })).toBeLessThanOrEqual(0);
  await page.setViewportSize(size);

  await region.getByRole('button', { name: 'Load more' }).click();
  await expect(region.getByText('/orders/2')).toBeVisible();
  await expect(region.getByRole('button', { name: 'Load more' })).toHaveCount(0);

  await region.getByRole('textbox', { name: 'Status' }).fill('5xx');
  await region.getByRole('button', { name: 'Search archive' }).click();
  await expect.poll(() => seen.at(-1)).toBe('status=5xx&limit=100');
});

test('without the permission there is no archive search, only where past traffic is', async ({ page }) => {
  const api = await open(page, { totals: { [A.id]: 1 } });
  await expect(page.getByTestId('archive-note')).toBeVisible();
  await expect(page.getByRole('region', { name: 'Search archived requests' })).toHaveCount(0);
  expect(api.requests.length).toBeGreaterThan(0);
});

test('with the archive off the section says past requests exist only as summaries', async ({ page }) => {
  await open(page, { totals: { [A.id]: 1 } }, undefined, {
    user: { ...viewer, permissions: [...viewer.permissions, 'logs:read-sensitive'] },
    extra: [
      {
        method: 'GET',
        path: `/api/v1/agents/${A.id}/archive/records`,
        body: { items: [], nextCursor: null, range: { oldest: null, newest: null }, status: 'off' },
      },
    ],
  });
  await expect(page.getByTestId('archive-range')).toHaveText(
    'The raw archive is off, so past requests exist only as summaries on Overview and Traffic.',
  );
  await expect(page.getByRole('button', { name: 'Search archive' })).toHaveCount(0);
});
