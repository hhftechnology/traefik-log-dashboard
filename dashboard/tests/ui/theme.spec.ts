// The YADS theme in the production build: fonts and stylesheets come from the
// app itself, never from another site, and the theme choice is applied as the
// "dark" class on <html> and survives a reload.
import { expect, test } from '@playwright/test';
import { mockApi } from './support/api-mocks';

test.describe('theme', () => {
  test.beforeEach(async ({ page }) => {
    await mockApi(page);
  });

  test('loads fonts and stylesheets only from the app', async ({ page, baseURL }) => {
    const origin = new URL(baseURL!).origin;
    const external: string[] = [];
    const fonts: string[] = [];
    page.on('request', (request) => {
      const url = new URL(request.url());
      if (url.origin !== origin && url.protocol !== 'data:') external.push(`${request.resourceType()} ${url.origin}`);
      if (request.resourceType() === 'font') fonts.push(url.pathname);
    });

    await page.goto('');
    await page.evaluate(() => document.fonts.ready);
    await expect(page.locator('body')).toHaveCSS('font-family', /^"?Inter"?/);

    expect(external.filter((entry) => /^(font|stylesheet) /.test(entry))).toEqual([]);
    expect(fonts.length).toBeGreaterThan(0);
  });

  test('keeps the dark choice across a reload', async ({ page }) => {
    await page.goto('');
    await page.evaluate(() => localStorage.setItem('tld-theme', 'dark'));
    await page.reload();
    await expect(page.locator('html')).toHaveClass(/(^|\s)dark(\s|$)/);
    await expect(page.locator('html')).toHaveAttribute('data-neutral', 'stone');

    await page.evaluate(() => localStorage.setItem('tld-theme', 'light'));
    await page.reload();
    await expect(page.locator('html')).not.toHaveClass(/(^|\s)dark(\s|$)/);
  });
});
