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
  expect(links).toEqual(['favicon.ico', 'favicon.svg', 'apple-touch-icon.png'].map((name) => new URL(`${name}?v=4`, baseURL).toString()));
  for (const link of links) {
    const response = await request.get(link);
    expect(response.status()).toBe(200);
    expect(response.headers()['content-type']).toMatch(/^image\//);
  }
});

// The mark alone is thin lines in dark colors, which all but vanished in a
// dark tab bar, so it sits on a light tile.
for (const name of ['favicon.ico', 'favicon.svg']) {
  test(`${name} stands out on a dark tab at 16 px`, async ({ page, request }) => {
    // Read apart from the page: Playwright refuses a page's favicon.ico.
    const response = await request.get(name);
    const source = `data:${response.headers()['content-type']};base64,${(await response.body()).toString('base64')}`;
    const light = await page.evaluate(async (src) => {
      const image = new Image();
      image.src = src;
      await image.decode();
      const canvas = document.createElement('canvas');
      canvas.width = canvas.height = 16;
      const context = canvas.getContext('2d')!;
      context.fillStyle = '#202124';
      context.fillRect(0, 0, 16, 16);
      context.drawImage(image, 0, 0, 16, 16);
      const { data } = context.getImageData(0, 0, 16, 16);
      let count = 0;
      for (let i = 0; i < data.length; i += 4) if (data[i] + data[i + 1] + data[i + 2] > 600) count += 1;
      return count / 256;
    }, source);
    expect(light).toBeGreaterThan(0.5);
  });
}
