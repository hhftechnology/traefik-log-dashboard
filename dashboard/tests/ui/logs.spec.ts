// The logs section on the v1 stream (T17.4): counts from the store at each
// row limit (#223, D#110), agent switches that never send one agent's
// cursor to another, no stream left open after leaving the dashboard, pause
// and resume (#80), no "Invalid Date" (#111, D#114), and sign-out clearing
// the user's cached records.
import { expect, test, type Page } from '@playwright/test';
import { mockSessions, viewerA, type FakeServer } from './support/auth';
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

async function open(page: Page, stream: FakeStreamOptions, rowLimit?: number) {
  const server: FakeServer = { signedIn: viewer };
  await mockSessions(page, server, [
    { method: 'GET', path: '/api/v1/agents', body: { items: [A, B], nextCursor: null } },
    { method: 'GET', path: '/api/v1/me/agent-selection', body: { agentIds: [A.id], updatedAt: '2026-01-02T03:04:05.678Z' } },
  ]);
  const fake = await mockLogStream(page, stream);
  if (rowLimit) {
    await page.addInitScript(
      ([key, value]) => localStorage.setItem(key, value),
      ['tld-table-prefs', JSON.stringify({ users: { [viewer.id]: { logs: { rowLimit } } } })] as const,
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
    await expect.poll(cacheKeys, { timeout: 10_000 }).toContain(`tld:v4:logs:${viewer.id}:${A.id}`);
  });

  await test.step('sign out', async () => {
    const account = page.getByRole('button', { name: /^Account:/ });
    const where = await account.evaluate((el) => {
      const box = el.getBoundingClientRect();
      const chain: string[] = [];
      for (let node: HTMLElement | null = el.parentElement; node; node = node.parentElement) {
        const style = getComputedStyle(node);
        if (node.scrollWidth > node.clientWidth + 1 || node.scrollHeight > node.clientHeight + 1 || style.overflow !== 'visible') {
          chain.push(
            `${node.tagName}.${String(node.className).slice(0, 40)} ov=${style.overflowX}/${style.overflowY} ` +
              `sw=${node.scrollWidth} cw=${node.clientWidth} sh=${node.scrollHeight} ch=${node.clientHeight} st=${node.scrollTop} sl=${node.scrollLeft}`,
          );
        }
      }
      return {
        box: [box.x, box.y, box.width, box.height].map(Math.round),
        view: [innerWidth, innerHeight, scrollX, scrollY],
        doc: [document.documentElement.scrollWidth, document.documentElement.scrollHeight],
        chain,
      };
    });
    const inView = where.box[0] >= 0 && where.box[1] >= 0 && where.box[0] < where.view[0] && where.box[1] < where.view[1];
    expect(inView, JSON.stringify(where)).toBe(true);
    await account.click({ timeout: 10_000 });
    await page.getByRole('menuitem', { name: 'Sign out' }).click({ timeout: 10_000 });
    await expect(page.getByRole('heading', { name: 'Sign in', exact: true })).toBeVisible();
  });

  await test.step('nothing of the user’s is cached', async () => {
    expect((await cacheKeys()).filter((key) => key.startsWith('tld:'))).toEqual([]);
  });
});
