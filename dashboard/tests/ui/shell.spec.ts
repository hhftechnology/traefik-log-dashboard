// The shell keeps one user's data from the next: sign-out and an account
// change clear every store and cache, and sign-out reaches every tab.
import { expect, test, type Page } from '@playwright/test';
import { mockSessions, signIn, viewerA, viewerB, type FakeServer } from './support/auth';

const agentOne = {
  id: 'agt_synthetic_1',
  name: 'Synthetic Agent One',
  url: 'http://127.0.0.1:9/',
  enabled: true,
  source: 'dashboard',
  description: null,
  tokenSet: false,
  status: 'unknown',
  lastCheckedAt: null,
  createdAt: '2026-01-02T03:04:05.678Z',
  updatedAt: '2026-01-02T03:04:05.678Z',
};

async function appKeys(page: Page) {
  return page.evaluate(async () => {
    const storage = [...Object.keys(localStorage), ...Object.keys(sessionStorage)].filter((k) => k.startsWith('tld') || k.startsWith('traefik-'));
    const idb: string[] = await new Promise((resolve) => {
      const open = indexedDB.open('keyval-store');
      open.onupgradeneeded = () => open.result.createObjectStore('keyval');
      open.onsuccess = () => {
        const request = open.result.transaction('keyval').objectStore('keyval').getAllKeys();
        request.onsuccess = () => {
          resolve((request.result as IDBValidKey[]).map(String));
          open.result.close();
        };
      };
    });
    return { storage, idb };
  });
}

async function signOut(page: Page) {
  await page.getByRole('button', { name: /^Account:/ }).click();
  await page.getByRole('menuitem', { name: 'Sign out' }).click();
  await expect(page.getByRole('heading', { name: 'Sign in', exact: true })).toBeVisible();
}

test('TestAccountSwitchClearsState', async ({ page }) => {
  const server: FakeServer = { signedIn: null };
  await mockSessions(page, server, [
    // The server answers only the agents the signed-in user may see.
    {
      method: 'GET',
      path: '/api/v1/agents',
      respond: () => ({ status: 200, body: { items: server.signedIn?.id === viewerA.id ? [agentOne] : [], nextCursor: null } }),
    },
  ]);

  await page.goto('dashboard');
  await signIn(page, viewerA.username);
  await expect(page.getByText('Synthetic Agent One').first()).toBeVisible();

  // Something A's session cached, as the record store does.
  await page.evaluate(async (key) => {
    await new Promise<void>((resolve) => {
      const open = indexedDB.open('keyval-store');
      open.onupgradeneeded = () => open.result.createObjectStore('keyval');
      open.onsuccess = () => {
        const tx = open.result.transaction('keyval', 'readwrite');
        tx.objectStore('keyval').put({ logs: [{ ClientHost: '192.0.2.1' }], position: 1, timestamp: Date.now() }, key);
        tx.oncomplete = () => {
          open.result.close();
          resolve();
        };
      };
    });
    localStorage.setItem('tld-alerts', '[{"id":"synthetic-a-alert"}]');
    localStorage.setItem('traefik-filter-settings', '{"marker":"synthetic-a-filter"}');
    localStorage.setItem('tld-theme', 'dark');
  }, `tld:v4:logs2:${viewerA.id}:agt_synthetic_1`);

  await signOut(page);
  const after = await appKeys(page);
  expect(after.idb.filter((k) => k.startsWith('tld:'))).toEqual([]);
  // The theme is the browser's and stays; the filter page writes its defaults
  // again when it remounts, but nothing of A's is left.
  expect(after.storage).not.toContain('tld-alerts');
  expect(after.storage).toContain('tld-theme');
  expect(await page.evaluate(() => JSON.stringify({ ...localStorage, ...sessionStorage }))).not.toMatch(/synthetic-a-/);

  await signIn(page, viewerB.username);
  await expect(page.getByRole('heading', { name: 'Dashboard', exact: true })).toBeVisible();
  await expect(page.getByRole('button', { name: /^Account: Synthetic B/ })).toBeVisible();
  await expect(page.getByText('Synthetic Agent One')).toHaveCount(0);
  expect((await appKeys(page)).idb.filter((k) => k.includes(viewerA.id))).toEqual([]);
});

test('sign-out in one tab signs out the other within a second', async ({ context }) => {
  const server: FakeServer = { signedIn: viewerA };
  await mockSessions(context, server);
  const first = await context.newPage();
  const second = await context.newPage();
  await first.goto('settings');
  await second.goto('settings/account');
  await expect(second.getByRole('heading', { name: 'Account', exact: true })).toBeVisible();

  await signOut(first);
  await expect(second.getByRole('heading', { name: 'Sign in', exact: true })).toBeVisible({ timeout: 1_000 });
  await expect(second.getByText('You signed out in another tab.')).toBeVisible();
});

test('a 401 from any call ends the client session and keeps the page to return to', async ({ page }) => {
  const server: FakeServer = { signedIn: viewerA };
  // The session list answers 401, as it would after the server ended the
  // session (expired, revoked or the password changed elsewhere).
  await mockSessions(page, server, [
    {
      method: 'GET',
      path: '/api/v1/sessions',
      status: 401,
      body: { error: 'unauthorized', message: 'Sign in first.', requestId: 'synthetic-request-0003' },
    },
  ]);
  await page.goto('settings');
  await expect(page.getByRole('heading', { name: 'Settings', exact: true })).toBeVisible();
  server.signedIn = null;
  await page.getByRole('link', { name: /Account/ }).first().click();
  await expect(page.getByRole('heading', { name: 'Sign in', exact: true })).toBeVisible();
  await expect(page.getByText('Your session ended.', { exact: false })).toBeVisible();
  expect(new URL(page.url()).searchParams.get('next')).toBe('/settings/account');
});
