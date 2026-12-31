// The favicon (#59): the production build links it from index.html under the
// base path and serves a real icon with an image content type, at the root
// and under a path prefix. The dashboard server's own content type for .ico
// is checked by its Go tests (TestFaviconContentType).
import { expect, test } from '@playwright/test';
import { mockApi } from './support/api-mocks';

test('favicon.ico is served as an image under the base path', async ({ request, baseURL }) => {
  const response = await request.get('favicon.ico');
  expect(response.url()).toBe(new URL('favicon.ico', baseURL).toString());
  expect(response.status()).toBe(200);
  expect(response.headers()['content-type']).toMatch(/^image\//);
  const body = await response.body();
  // An ICO file starts with reserved 0, type 1 (icon) and at least one image.
  expect(body.length).toBeGreaterThan(22);
  expect([...body.subarray(0, 4)]).toEqual([0, 0, 1, 0]);
  expect(body.readUInt16LE(4)).toBeGreaterThan(0);
});

test('index.html links every icon under the base path, and each is served', async ({ page, request, baseURL }) => {
  await mockApi(page);
  await page.goto('');
  const links = await page.locator('link[rel="icon"], link[rel="apple-touch-icon"]').evaluateAll((all) => all.map((link) => (link as HTMLLinkElement).href));
  expect(links).toEqual(['favicon.ico', 'favicon.svg', 'apple-touch-icon.png'].map((name) => new URL(name, baseURL).toString()));
  for (const link of links) {
    const response = await request.get(link);
    expect(response.status()).toBe(200);
    expect(response.headers()['content-type']).toMatch(/^image\//);
  }
});
