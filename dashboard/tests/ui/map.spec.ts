// The geography map (T18.3), against production builds at / and /tld/:
//   (a) MapLibre's worker loads from the build's own assets with 200,
//   (b) the provider credit is visible at 375 px and 1440 px,
//   (c) with no WebGL2 the card shows the static map, a banner and the
//       table, with no uncaught error,
//   (d) after zooming to 5 and switching the theme, center and zoom are
//       unchanged and the countries are still drawn,
//   (e) every circle's number equals the sum of its countries in the table,
// and 20 tab switches leave at most one live WebGL context and one canvas.
// The basemap is answered from fixtures: the style, its one raster tile and
// nothing else; no test reaches a tile provider.
import { readFileSync } from 'node:fs';
import path from 'node:path';
import { expect as baseExpect, test, type Page } from '@playwright/test';
import { mockSessions, viewerA, type FakeServer } from './support/auth';
import { mockLogStream } from './support/log-stream';

// Headless Chrome on CI machines has no GPU; SwiftShader gives it WebGL2.
test.use({ launchOptions: { chromiumSandbox: true, args: ['--enable-unsafe-swiftshader', '--use-angle=swiftshader'] } });
// It also draws slowly: one redraw of the globe has taken over 5 s on a CI
// runner, longer than expect waits by default.
const expect = baseExpect.configure({ timeout: 20_000 });
test.describe.configure({ timeout: 60_000 });

const viewer = {
  ...viewerA,
  permissions: [...viewerA.permissions, 'geography:read'],
  agentAccess: { all: true, agentIds: [] },
};

const agent = {
  id: 'agt_map_a',
  name: 'Synthetic Map A',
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

const fixtureDir = path.resolve(__dirname, '..', '..', '..', 'api', 'fixtures', 'getGeographyCountries');
const twoAgents = JSON.parse(readFileSync(path.join(fixtureDir, 'aggregate-two-agents.json'), 'utf8')).response.body;
const COUNTS: Record<string, number> = { DE: 6, FR: 3, GB: 2, US: 1 };

// One grey pixel, served for every raster tile.
const PNG = Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg==', 'base64');

function style(name: string, color: string) {
  return {
    version: 8,
    name,
    sources: {
      basemap: {
        type: 'raster',
        tiles: ['https://tiles.openfreemap.org/test-tiles/{z}/{x}/{y}.png'],
        tileSize: 256,
        maxzoom: 2,
        attribution: 'Synthetic test tiles',
      },
    },
    layers: [
      { id: 'background', type: 'background', paint: { 'background-color': color } },
      { id: 'basemap', type: 'raster', source: 'basemap' },
    ],
  };
}

interface Seen {
  styles: string[];
  workers: { url: string; status: number }[];
  errors: string[];
  outside: string[];
}

async function open(page: Page, options: { webgl2?: boolean } = {}): Promise<Seen> {
  const seen: Seen = { styles: [], workers: [], errors: [], outside: [] };
  page.on('pageerror', (e) => seen.errors.push(e.message));
  page.on('console', (m) => {
    if (/Too many active WebGL contexts/.test(m.text())) seen.errors.push(m.text());
  });
  page.on('response', (r) => {
    if (/maplibre-gl-worker[^/]*\.m?js/.test(r.url())) seen.workers.push({ url: r.url(), status: r.status() });
  });
  if (options.webgl2 === false) {
    await page.addInitScript(() => {
      const original = HTMLCanvasElement.prototype.getContext;
      HTMLCanvasElement.prototype.getContext = function (this: HTMLCanvasElement, kind: string, ...rest: unknown[]) {
        if (kind === 'webgl2') return null;
        return (original as (...args: unknown[]) => RenderingContext | null).call(this, kind, ...rest);
      } as typeof original;
    });
  }
  await page.addInitScript(() => {
    const live = { created: 0, lost: 0 };
    const seenContexts = new WeakSet<object>();
    (window as unknown as { __webgl: typeof live }).__webgl = live;
    const original = HTMLCanvasElement.prototype.getContext;
    HTMLCanvasElement.prototype.getContext = function (this: HTMLCanvasElement, kind: string, ...rest: unknown[]) {
      const ctx = (original as (...args: unknown[]) => RenderingContext | null).call(this, kind, ...rest);
      if (kind === 'webgl2' && ctx && !seenContexts.has(ctx)) {
        seenContexts.add(ctx);
        live.created += 1;
        const gl = ctx as WebGL2RenderingContext;
        const getExtension = gl.getExtension.bind(gl);
        gl.getExtension = ((name: string) => {
          const ext = getExtension(name);
          if (name === 'WEBGL_lose_context' && ext) {
            const lose = ext.loseContext.bind(ext);
            ext.loseContext = () => {
              live.lost += 1;
              lose();
            };
          }
          return ext;
        }) as typeof gl.getExtension;
      }
      return ctx;
    } as typeof original;
  });
  const server: FakeServer = { signedIn: viewer };
  await mockSessions(page, server, [
    { method: 'GET', path: '/api/v1/agents', body: { items: [agent], nextCursor: null } },
    { method: 'GET', path: '/api/v1/me/agent-selection', body: { agentIds: [agent.id], updatedAt: '2026-01-02T03:04:05.678Z' } },
    { method: 'GET', path: '/api/v1/geography/countries', body: twoAgents },
  ]);
  await mockLogStream(page, { totals: { [agent.id]: 0 }, records: { [agent.id]: {} } });
  await page.route('https://tiles.openfreemap.org/**', async (route) => {
    const url = new URL(route.request().url());
    if (url.pathname.startsWith('/styles/')) {
      seen.styles.push(url.pathname);
      const dark = url.pathname.endsWith('/dark');
      await route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(style(dark ? 'test-dark' : 'test-light', dark ? '#202020' : '#eeeeee')) });
      return;
    }
    if (url.pathname.startsWith('/test-tiles/')) {
      await route.fulfill({ status: 200, contentType: 'image/png', body: PNG });
      return;
    }
    seen.outside.push(url.href);
    await route.abort('blockedbyclient');
  });
  await page.goto('dashboard');
  await page.getByRole('tab', { name: 'Geography' }).click();
  return seen;
}

/** The places the map draws now, from its list for screen readers. */
async function places(page: Page) {
  return page.getByTestId('map-places').locator('li').evaluateAll((items) =>
    items.map((li) => ({ codes: (li as HTMLElement).dataset.codes!.split(','), requests: Number((li as HTMLElement).dataset.requests) })),
  );
}

async function camera(page: Page) {
  const map = page.getByTestId('geo-map');
  return { center: await map.getAttribute('data-center'), zoom: Number(await map.getAttribute('data-zoom')) };
}

test.beforeEach(async ({ page }) => {
  await page.emulateMedia({ reducedMotion: 'reduce' });
});

test('the map worker loads from the build with 200 and the credit is visible (#234, #229)', async ({ page, baseURL }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  const seen = await open(page);
  await expect(page.getByTestId('geo-map').locator('canvas.maplibregl-canvas')).toBeVisible();
  await expect.poll(() => seen.workers.length).toBeGreaterThan(0);
  const base = new URL(baseURL!).pathname;
  for (const w of seen.workers) {
    expect(w.status).toBe(200);
    expect(new URL(w.url).pathname.startsWith(`${base}assets/`)).toBe(true);
  }
  const credit = page.locator('.maplibregl-ctrl-attrib');
  await expect(credit).toBeVisible();
  await expect(credit).toContainText('OpenFreeMap');
  await expect(credit).toContainText('Synthetic test tiles');
  expect(seen.outside).toEqual([]);
  expect(seen.errors).toEqual([]);
});

for (const [width, least] of [[1440, 600], [390, 400]]) {
  test(`the globe has room at ${width} px`, async ({ page }) => {
    await page.setViewportSize({ width, height: 1000 });
    await open(page);
    const frame = page.getByTestId('map-frame');
    await expect(frame).toBeVisible();
    expect((await frame.boundingBox())!.height).toBeGreaterThanOrEqual(least);
  });
}

test('the credit stays visible at 375 px', async ({ page }) => {
  await page.setViewportSize({ width: 375, height: 800 });
  const seen = await open(page);
  const credit = page.locator('.maplibregl-ctrl-attrib');
  await credit.scrollIntoViewIfNeeded();
  await expect(credit).toBeVisible();
  await expect(credit).toContainText('OpenFreeMap');
  expect(seen.errors).toEqual([]);
});

test('without WebGL2 the card shows the static map, a banner and the table', async ({ page }) => {
  const seen = await open(page, { webgl2: false });
  const fallback = page.getByTestId('map-fallback');
  await expect(fallback).toHaveAttribute('data-reason', 'webgl');
  await expect(page.getByText('Interactive map unavailable in this browser')).toBeVisible();
  await expect(page.getByTestId('static-map')).toBeVisible();
  await expect(page.getByRole('table', { name: 'Requests by location' })).toBeVisible();
  const dots = await page.getByTestId('static-map').locator('circle').evaluateAll((c) =>
    c.map((d) => [(d as SVGElement).dataset.code, Number((d as SVGElement).dataset.requests)]),
  );
  expect(Object.fromEntries(dots)).toEqual(COUNTS);
  expect(seen.workers).toEqual([]);
  expect(seen.styles).toEqual([]);
  expect(seen.errors).toEqual([]);
});

test('every circle shows the sum of its countries in the table', async ({ page }) => {
  const seen = await open(page);
  await expect.poll(async () => (await places(page)).length).toBeGreaterThan(0);
  const table = page.getByRole('table', { name: 'Requests by location' });
  const drawn = new Set<string>();
  const check = async () => {
    for (const place of await places(page)) {
      let sum = 0;
      for (const code of place.codes) {
        const row = table.getByRole('row').filter({ has: page.getByText(code, { exact: true }) });
        sum += Number((await row.getByRole('cell').nth(1).innerText()).replace(/,/g, ''));
        drawn.add(code);
      }
      expect(place.requests).toBe(sum);
    }
  };
  await check();
  // The far side of the globe is out of sight until it is turned to.
  await page.getByRole('button', { name: /^United States ·/ }).click();
  await expect.poll(async () => (await places(page)).flatMap((p) => p.codes)).toContain('US');
  await check();
  expect([...drawn].sort()).toEqual(Object.keys(COUNTS).sort());
  expect(seen.errors).toEqual([]);
});

test('zoom and centre survive a theme switch and the countries stay drawn', async ({ page }) => {
  const seen = await open(page);
  const map = page.getByTestId('geo-map');
  await expect(map).toHaveAttribute('data-theme', 'light');
  for (let i = 0; i < 8 && (await camera(page)).zoom < 5; i += 1) {
    await page.getByRole('button', { name: 'Zoom in' }).click();
    await expect.poll(async () => (await camera(page)).zoom).toBeGreaterThan(0);
  }
  await expect.poll(async () => (await camera(page)).zoom).toBeGreaterThanOrEqual(5);
  const before = await camera(page);

  await page.getByRole('button', { name: 'Switch to dark theme' }).click();
  await expect(map).toHaveAttribute('data-theme', 'dark');
  await expect.poll(() => seen.styles).toContain('/styles/dark');
  expect(await camera(page)).toEqual(before);

  await page.getByRole('button', { name: 'Switch to light theme' }).click();
  await expect(map).toHaveAttribute('data-theme', 'light');
  expect(await camera(page)).toEqual(before);
  const layers = await map.getAttribute('data-app-layers');
  expect(Number(layers)).toBeGreaterThanOrEqual(3);
  expect(seen.errors).toEqual([]);
});

test('selecting a country on the map selects it in the table', async ({ page }) => {
  await open(page);
  const table = page.getByRole('table', { name: 'Requests by location' });
  await table.getByRole('button', { name: 'France' }).click();
  await expect(table.getByRole('button', { name: 'France' })).toHaveAttribute('aria-pressed', 'true');
  await expect(page.getByTestId('geo-map')).toHaveAttribute('data-selected', 'FR');
  await table.getByRole('button', { name: 'France' }).click();
  await expect(page.getByTestId('geo-map')).toHaveAttribute('data-selected', '');
});

test('20 mounts and unmounts leave no WebGL context or canvas behind', async ({ page }) => {
  // Drawing the map 21 times takes 23 to 30 s on a CI runner without a GPU,
  // at the edge of the default 30 s limit.
  test.slow();
  const seen = await open(page);
  await expect(page.getByTestId('geo-map').locator('canvas.maplibregl-canvas')).toBeVisible();
  for (let i = 0; i < 20; i += 1) {
    await page.getByRole('tab', { name: 'Clients' }).click();
    await expect(page.locator('canvas.maplibregl-canvas')).toHaveCount(0);
    await page.getByRole('tab', { name: 'Geography' }).click();
    await expect(page.getByTestId('geo-map').locator('canvas.maplibregl-canvas')).toHaveCount(1);
  }
  await page.getByRole('tab', { name: 'Clients' }).click();
  await expect(page.locator('canvas.maplibregl-canvas')).toHaveCount(0);
  const live = await page.evaluate(() => (window as unknown as { __webgl: { created: number; lost: number } }).__webgl);
  expect(live.created).toBeGreaterThanOrEqual(21);
  expect(live.created - live.lost).toBeLessThanOrEqual(1);
  expect(seen.errors).toEqual([]);
});
