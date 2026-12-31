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
  expect(links).toEqual(['favicon.svg', 'apple-touch-icon.png'].map((name) => new URL(`${name}?v=4`, baseURL).toString()));
  for (const link of links) {
    const response = await request.get(link);
    expect(response.status()).toBe(200);
    expect(response.headers()['content-type']).toMatch(/^image\//);
  }
});

test('the manifest names the app and icons that are served', async ({ page, request, baseURL }) => {
  await mockApi(page);
  await page.goto('');
  const address = await page.locator('link[rel="manifest"]').evaluate((link) => (link as HTMLLinkElement).href);
  expect(address).toBe(new URL('manifest.json', baseURL).toString());
  const manifest = (await (await request.get(address)).json()) as { name: string; start_url: string; icons: { src: string }[] };
  expect(manifest.name).toBe('Traefik Log Dashboard');
  expect(new URL(manifest.start_url, address).toString()).toBe(new URL('', baseURL).toString());
  expect(manifest.icons).toHaveLength(2);
  for (const icon of manifest.icons) {
    const response = await request.get(new URL(icon.src, address).toString());
    expect(response.headers()['content-type']).toBe('image/png');
  }
});

// The SVG follows the browser's color scheme. favicon.ico can't, so its mark
// sits on a light tile. Each must differ clearly from the tab around it.
for (const { name, scheme, tab } of [
  { name: 'favicon.svg', scheme: 'light', tab: '#ffffff' },
  { name: 'favicon.svg', scheme: 'dark', tab: '#202124' },
  { name: 'favicon.ico', scheme: 'light', tab: '#dee1e6' },
  { name: 'favicon.ico', scheme: 'dark', tab: '#202124' },
] as const) {
  test(`${name} can be seen in a ${scheme} tab`, async ({ page, request }) => {
    await page.emulateMedia({ colorScheme: scheme });
    // Read apart from the page: Playwright refuses a page's favicon.ico.
    const response = await request.get(name);
    const source = `data:${response.headers()['content-type']};base64,${(await response.body()).toString('base64')}`;
    const strongest = await page.evaluate(
      async ({ source, tab }) => {
        const image = new Image();
        image.src = source;
        await image.decode();
        const canvas = document.createElement('canvas');
        canvas.width = canvas.height = 32;
        const context = canvas.getContext('2d')!;
        context.fillStyle = tab;
        context.fillRect(0, 0, 32, 32);
        const luminance = (d: Uint8ClampedArray, i: number) => {
          const [r, g, b] = [d[i], d[i + 1], d[i + 2]].map((v) => (v / 255 <= 0.04045 ? v / 255 / 12.92 : ((v / 255 + 0.055) / 1.055) ** 2.4));
          return 0.2126 * r + 0.7152 * g + 0.0722 * b;
        };
        const around = luminance(context.getImageData(0, 0, 1, 1).data, 0);
        context.drawImage(image, 0, 0, 32, 32);
        const { data } = context.getImageData(0, 0, 32, 32);
        const ratios: number[] = [];
        for (let i = 0; i < data.length; i += 4) {
          const own = luminance(data, i);
          ratios.push((Math.max(own, around) + 0.05) / (Math.min(own, around) + 0.05));
        }
        // The 40 clearest of 1,024 pixels: enough to make out a line drawing.
        return ratios.sort((a, b) => b - a)[39];
      },
      { source, tab },
    );
    expect(strongest).toBeGreaterThanOrEqual(3);
  });
}
