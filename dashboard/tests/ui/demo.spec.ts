// The demo page follows showDemoPage from the runtime config (#208, #166):
// when it is off, a direct visit answers not-found before any demo content
// renders, and no link anywhere points to it. When it is on, the landing
// page links to it under the base path.
import { expect, test, type Page } from '@playwright/test';
import { mockApi } from './support/api-mocks';
import { serveRuntimeConfig } from './support/runtime-config';

const DEMO_TEXT = /Demo mode|simulated data|demo dashboard/i;

/** Records whether demo content ever reached the page, even for one frame. */
async function watchForDemoContent(page: Page) {
  await page.addInitScript((pattern) => {
    const w = window as unknown as { __sawDemo: boolean };
    w.__sawDemo = false;
    const re = new RegExp(pattern, 'i');
    new MutationObserver(() => {
      if (re.test(document.body?.textContent ?? '')) w.__sawDemo = true;
    }).observe(document, { subtree: true, childList: true, characterData: true });
  }, DEMO_TEXT.source);
}

const sawDemo = (page: Page) => page.evaluate(() => (window as unknown as { __sawDemo: boolean }).__sawDemo);

test.describe('demo page disabled', () => {
  test.beforeEach(async ({ page }) => {
    await mockApi(page);
    await serveRuntimeConfig(page, { showDemoPage: false });
    await watchForDemoContent(page);
  });

  test('a direct visit shows not-found with no demo content, after a hard reload too', async ({ page }) => {
    await page.goto('dashboard/demo');
    await expect(page.getByRole('heading', { name: 'Page not found' })).toBeVisible();
    expect(await sawDemo(page)).toBe(false);
    await page.reload();
    await expect(page.getByRole('heading', { name: 'Page not found' })).toBeVisible();
    expect(await sawDemo(page)).toBe(false);
  });

  for (const path of ['', 'dashboard', 'settings']) {
    test(`/${path} has no link to the demo`, async ({ page }) => {
      await page.goto(path);
      await expect(page.getByRole('heading').first()).toBeVisible();
      await expect(page.locator('a[href*="dashboard/demo"]')).toHaveCount(0);
      expect(await sawDemo(page)).toBe(false);
    });
  }
});

test.describe('demo page enabled', () => {
  test('the system tab shows host resources without an agent', async ({ page }) => {
    await mockApi(page);
    await page.goto('dashboard/demo');
    await page.getByRole('tab', { name: 'System' }).click();
    for (const name of ['CPU', 'Memory', 'Disk /']) {
      await expect(page.getByRole('group', { name, exact: true })).toBeVisible();
    }
  });

  test('the landing page links to the demo under the base path', async ({ page, baseURL }) => {
    await mockApi(page);
    await serveRuntimeConfig(page, { showDemoPage: true });
    await page.goto('');
    const link = page.getByRole('link', { name: 'Try the demo' });
    await expect(link).toBeVisible();
    await link.click();
    await expect(page.getByRole('heading', { name: 'Demo mode', exact: true })).toBeVisible();
    expect(page.url()).toBe(new URL('dashboard/demo', baseURL).toString());
  });
});
