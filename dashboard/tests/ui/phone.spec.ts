// The dashboard at phone width: nothing on the page runs past its right edge
// unless it scrolls on its own, the account menu (and so sign-out) can be
// reached, and the navigation bar shows the page's whole name.
import { expect, test, type Page } from '@playwright/test';
import { mockApi } from './support/api-mocks';
import { mockSessions, viewerA } from './support/auth';

const admin = {
  ...viewerA,
  role: 'admin' as const,
  permissions: [...viewerA.permissions, 'agents:write', 'alerts:read', 'alerts:write', 'notifications:read', 'settings:read', 'settings:write'],
  agentAccess: { all: true, agentIds: [] },
};

const agent = {
  id: 'agt_phone_1',
  name: 'Synthetic agent with a long name',
  url: 'http://agent-one.example.test:5000',
  enabled: true,
  source: 'dashboard',
  description: null,
  tokenSet: true,
  status: 'offline',
  lastCheckedAt: '2026-01-02T03:04:05.678Z',
  createdAt: '2026-01-02T03:04:05.678Z',
  updatedAt: '2026-01-02T03:04:05.678Z',
};

/** Controls past the right edge that no box of their own scrolls into view. */
function controlsOffScreen(page: Page): Promise<string[]> {
  return page.evaluate(() =>
    [...document.querySelectorAll('a, button, input, [role="tab"]')]
      .filter((element) => {
        const box = element.getBoundingClientRect();
        if (box.width < 2 || box.right <= window.innerWidth) return false;
        for (let parent = element.parentElement; parent; parent = parent.parentElement) {
          if (parent.matches('main')) break;
          const { overflowX } = getComputedStyle(parent);
          if ((overflowX === 'auto' || overflowX === 'scroll') && parent.getBoundingClientRect().right <= window.innerWidth) return false;
        }
        return true;
      })
      .map((element) => element.getAttribute('aria-label') ?? element.textContent ?? element.tagName),
  );
}

test.use({ viewport: { width: 375, height: 812 } });

const pages = [
  { path: 'dashboard', heading: 'Dashboard', nav: 'Dashboard' },
  { path: 'settings', heading: 'Settings', nav: 'General' },
  { path: 'settings/agents', heading: 'Agent management', nav: 'Agents' },
  { path: 'settings/alerts', heading: 'Alert configuration', nav: 'Alerts' },
  { path: 'settings/filters', heading: 'Log filters and settings', nav: 'Filters' },
  { path: 'settings/account', heading: 'Account', nav: 'Account' },
];

for (const { path, heading, nav } of pages) {
  test(`/${path} fits a phone and keeps the account menu in reach`, async ({ page }) => {
    await mockSessions(page, { signedIn: admin }, [
      { method: 'GET', path: '/api/v1/agents', body: { items: [agent], nextCursor: null } },
    ]);
    await page.goto(path);
    await expect(page.getByRole('heading', { name: heading, exact: true, level: 1 })).toBeVisible();
    await expect(page.getByRole('combobox', { name: 'Agent' })).toBeVisible();

    await expect.poll(() => controlsOffScreen(page)).toEqual([]);
    expect(await page.evaluate(() => { const main = document.querySelector('main')!; return main.scrollWidth - main.clientWidth; })).toBeLessThanOrEqual(0);

    const label = page.getByRole('navigation', { name: 'Main' }).getByRole('button').getByText(nav, { exact: true });
    expect(await label.evaluate((element) => element.scrollWidth - element.clientWidth)).toBeLessThanOrEqual(0);

    await page.getByRole('button', { name: /^Account:/ }).click();
    await expect(page.getByRole('menuitem', { name: 'Sign out' })).toBeInViewport();
  });
}

test('the menu sheet has the project links and the version', async ({ page }) => {
  await mockSessions(page, { signedIn: admin });
  await page.goto('settings');
  await page.getByRole('navigation', { name: 'Main' }).getByRole('button').click();
  const sheet = page.getByRole('dialog', { name: 'Main' });
  await expect(sheet.getByRole('link', { name: 'Discord (opens in new tab)' })).toBeVisible();
  await expect(sheet.getByRole('link', { name: /^Version v\d/ })).toBeVisible();
});

test('the landing page does not scroll sideways', async ({ page }) => {
  await mockApi(page);
  await page.goto('');
  await expect(page.getByRole('link', { name: 'View dashboard' })).toBeInViewport();
  expect(await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth)).toBeLessThanOrEqual(0);
});

// The demo has rows in every table, which the mocked pages above do not.
for (const width of [360, 412, 768, 820]) {
  test(`no demo tab scrolls the page sideways at ${width} px`, async ({ page }) => {
    await page.setViewportSize({ width, height: 900 });
    await mockApi(page);
    await page.goto('dashboard/demo?tab=overview');
    const feed = page.getByRole('region', { name: 'Event feed' });
    await expect(feed.getByRole('row').nth(1)).toBeVisible();

    for (const tab of await page.getByRole('tab').all()) {
      await tab.click();
      await expect(tab).toHaveAttribute('aria-selected', 'true');
      await expect(page.getByRole('tabpanel')).toBeVisible();
      await expect
        .poll(() => page.evaluate(() => { const main = document.querySelector('main')!; return main.scrollWidth - main.clientWidth; }), { message: (await tab.textContent()) ?? '' })
        .toBeLessThanOrEqual(0);
    }
  });
}

test('the event feed scrolls on its own, and with the keyboard', async ({ page }) => {
  await mockApi(page);
  await page.goto('dashboard/demo?tab=overview');
  const feed = page.getByRole('region', { name: 'Event feed' });
  await expect(feed.getByRole('row').nth(1)).toBeVisible();
  await feed.focus();
  await page.keyboard.press('ArrowRight');
  await expect.poll(() => feed.evaluate((element) => element.scrollLeft)).toBeGreaterThan(0);
  expect(await page.evaluate(() => document.querySelector('main')!.scrollLeft)).toBe(0);
});

test('the log table’s column menu stays on screen', async ({ page }) => {
  await mockApi(page);
  await page.goto('dashboard/demo');
  await page.getByRole('tab', { name: 'Logs' }).click();
  await expect(page.getByRole('button', { name: 'Columns' })).toBeVisible();
  await expect.poll(() => controlsOffScreen(page)).toEqual([]);
});
