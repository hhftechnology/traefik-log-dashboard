// Country outlines (T18.4), against production builds at / and /tld/, on
// the geography table with 100 countries plus private and unknown rows:
//   - on (features.countryOutlines): each country row draws its outline,
//     private and unknown rows draw none, every row keeps its text, the
//     sprite comes in one request and scrolling the table makes none;
//   - off (the default): no outline and no sprite request.
// At the root, each width, theme and motion setting also records scroll
// frame times and visible rows with and without outlines, printed as one
// "T18.4 measure" line per case for the packet's evidence. The numbers are
// recorded, not asserted: the budget is the owner's to accept.
// The 5,000-row case is in LocationTable.outlines.test.tsx.
import { expect, test, type Page } from '@playwright/test';
import manifest from '../../src/assets/country-outlines.manifest.json';
import { mockSessions, viewerA, type FakeServer } from './support/auth';
import { mockLogStream } from './support/log-stream';
import { serveRuntimeConfig } from './support/runtime-config';

const viewer = {
  ...viewerA,
  permissions: [...viewerA.permissions, 'geography:read'],
  agentAccess: { all: true, agentIds: [] },
};

const agent = {
  id: 'agt_outline_a',
  name: 'Synthetic Outline A',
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

// 100 countries the sprite knows, largest first, then private and unknown.
const CODES = manifest.codes.slice(0, 100);
const items = CODES.map((countryCode, i) => ({ countryCode, requests: 1000 - i }));
const countryRequests = items.reduce((sum, item) => sum + item.requests, 0);
const body = {
  interval: { complete: true, from: '2026-01-02T10:00:00.000Z', granularity: 'minute', to: '2026-01-02T10:05:00.000Z' },
  items,
  locations: [],
  otherRequests: 0,
  totals: { privateRequests: 40, requests: countryRequests + 70, unknownRequests: 30 },
};

interface Seen {
  sprite: string[];
  requests: string[];
}

async function open(page: Page, outlines: boolean, theme: 'light' | 'dark' = 'light'): Promise<Seen> {
  const seen: Seen = { sprite: [], requests: [] };
  page.on('request', (r) => {
    seen.requests.push(r.url());
    if (/country-outlines/.test(r.url())) seen.sprite.push(r.url());
  });
  await page.addInitScript((t) => localStorage.setItem('tld-theme', t), theme);
  await serveRuntimeConfig(page, {
    features: { geography: true, systemMonitoring: true, alerts: true, countryOutlines: outlines },
    // No basemap: nothing in these tests reaches a tile provider.
    map: { enabled: false, lightStyleUrl: 'https://tiles.openfreemap.org/styles/positron', darkStyleUrl: 'https://tiles.openfreemap.org/styles/dark', attribution: '' },
  });
  const server: FakeServer = { signedIn: viewer };
  await mockSessions(page, server, [
    { method: 'GET', path: '/api/v1/agents', body: { items: [agent], nextCursor: null } },
    { method: 'GET', path: '/api/v1/me/agent-selection', body: { agentIds: [agent.id], updatedAt: '2026-01-02T03:04:05.678Z' } },
    { method: 'GET', path: '/api/v1/geography/countries', body },
  ]);
  await mockLogStream(page, { totals: { [agent.id]: 0 }, records: { [agent.id]: {} } });
  await page.goto('dashboard');
  await page.getByRole('tab', { name: 'Geography' }).click();
  await expect(page.getByRole('table', { name: 'Requests by location' })).toBeVisible();
  return seen;
}

/** Scrolls the table top to bottom one frame at a time and times the frames. */
async function measure(page: Page) {
  const box = page.getByTestId('location-table').locator('div.overflow-auto').first();
  return box.evaluate(async (el: HTMLElement) => {
    const frame = () => new Promise<number>((resolve) => requestAnimationFrame(resolve));
    const top = el.getBoundingClientRect();
    const visible = [...el.querySelectorAll('tbody tr')].filter((row) => {
      const r = row.getBoundingClientRect();
      return r.bottom > top.top && r.top < top.bottom;
    }).length;
    el.scrollTop = 0;
    await frame();
    const steps = 60;
    const range = el.scrollHeight - el.clientHeight;
    const deltas: number[] = [];
    let last = await frame();
    for (let i = 1; i <= steps; i += 1) {
      el.scrollTop = (range * i) / steps;
      const now = await frame();
      deltas.push(now - last);
      last = now;
    }
    deltas.sort((a, b) => a - b);
    const scripts = performance.getEntriesByType('resource') as PerformanceResourceTiming[];
    const sprite = scripts.filter((e) => /country-outlines/.test(e.name)).reduce((sum, e) => sum + e.decodedBodySize, 0);
    return {
      visibleRows: visible,
      p95FrameMs: Math.round(deltas[Math.floor(0.95 * (deltas.length - 1))] * 10) / 10,
      maxFrameMs: Math.round(deltas[deltas.length - 1] * 10) / 10,
      spriteChunkBytes: sprite,
    };
  });
}

test('with outlines on, each country row draws its outline and keeps its text, and scrolling makes no request', async ({ page }) => {
  const seen = await open(page, true);
  const table = page.getByRole('table', { name: 'Requests by location' });
  await expect(table.locator('use')).toHaveCount(CODES.length);
  for (const code of [CODES[0], CODES[50], CODES[99]]) {
    await expect(table.locator(`use[href="#cc-${code}"]`)).toHaveCount(1);
  }
  // The text is in every row, outline or not.
  const names = await table.locator('tbody tr td:first-child').allInnerTexts();
  expect(names).toHaveLength(CODES.length + 2);
  expect(names.every((name) => name.trim().length > 0)).toBe(true);
  await expect(table.getByRole('row', { name: /Private network/ }).locator('use')).toHaveCount(0);
  await expect(table.getByRole('row', { name: /Unknown location/ }).locator('use')).toHaveCount(0);
  // The outline is decoration: the button is still named by the country.
  await expect(table.getByRole('button', { name: new Intl.DisplayNames(['en'], { type: 'region' }).of(CODES[0])! })).toBeVisible();
  await expect.poll(() => page.evaluate(() => document.querySelectorAll('[data-country-outlines] symbol').length)).toBe(manifest.codes.length);
  expect(seen.sprite.length).toBe(1);

  const before = seen.requests.length;
  await measure(page);
  const during = seen.requests.slice(before).filter((url) => !/\/api\//.test(url));
  expect(during).toEqual([]);
});

test('with outlines off, no outline is drawn and the sprite is never loaded', async ({ page }) => {
  const seen = await open(page, false);
  const table = page.getByRole('table', { name: 'Requests by location' });
  await expect(table.getByRole('row')).toHaveCount(CODES.length + 3);
  await expect(table.locator('use')).toHaveCount(0);
  expect(seen.sprite).toEqual([]);
  expect(await page.evaluate(() => document.querySelectorAll('[data-country-outlines]').length)).toBe(0);
});

for (const width of [375, 1440]) {
  for (const theme of ['light', 'dark'] as const) {
    for (const motion of ['no-preference', 'reduce'] as const) {
      test(`measures scrolling with and without outlines at ${width} px, ${theme}, motion ${motion}`, async ({ page }, info) => {
        test.skip(info.project.name !== 'root', 'measured once, at the root build');
        await page.setViewportSize({ width, height: 900 });
        await page.emulateMedia({ reducedMotion: motion });
        const results: Record<string, unknown> = { width, theme, motion, rows: CODES.length + 2 };
        for (const outlines of [false, true]) {
          await open(page, outlines, theme);
          if (outlines) await expect(page.getByRole('table', { name: 'Requests by location' }).locator('use')).toHaveCount(CODES.length);
          results[outlines ? 'with' : 'without'] = await measure(page);
        }
        console.log(`T18.4 measure ${JSON.stringify(results)}`);
        info.annotations.push({ type: 'T18.4 measure', description: JSON.stringify(results) });
      });
    }
  }
}
