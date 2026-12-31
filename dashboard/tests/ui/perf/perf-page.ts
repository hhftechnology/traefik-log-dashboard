// The page the performance tests (T18.5) work on: a signed-in viewer with
// two agents, the geography answer the map draws (DE 6, FR 3, GB 2, US 1),
// a fixture basemap, and the log stream from a RateStream. It also counts,
// from the start of the page, long tasks (PerformanceObserver) and dropped
// frames (gaps between animation frames), for the soak test to read.
import { readFileSync } from 'node:fs';
import path from 'node:path';
import { expect, type Page } from '@playwright/test';
import { mockSessions, viewerA, type FakeServer } from '../support/auth';
import type { RateStream } from '../support/stream-fixture';

/** Headless Chrome on CI machines has no GPU; SwiftShader gives it WebGL2 for the map. */
export const PERF_LAUNCH = { chromiumSandbox: true, args: ['--enable-unsafe-swiftshader', '--use-angle=swiftshader'] };

export const viewer = {
  ...viewerA,
  permissions: [...viewerA.permissions, 'geography:read'],
  agentAccess: { all: true, agentIds: [] as string[] },
};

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

export const AGENT_A = agent('agt_perf_a', 'Synthetic Perf A');
export const AGENT_B = agent('agt_perf_b', 'Synthetic Perf B');

const fixtureDir = path.resolve(__dirname, '..', '..', '..', '..', 'api', 'fixtures', 'getGeographyCountries');
const geography = JSON.parse(readFileSync(path.join(fixtureDir, 'aggregate-two-agents.json'), 'utf8')).response.body;

const PNG = Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg==', 'base64');

function style(name: string, color: string) {
  return {
    version: 8,
    name,
    sources: {
      basemap: { type: 'raster', tiles: ['https://tiles.openfreemap.org/test-tiles/{z}/{x}/{y}.png'], tileSize: 256, maxzoom: 2, attribution: 'Synthetic test tiles' },
    },
    layers: [
      { id: 'background', type: 'background', paint: { 'background-color': color } },
      { id: 'basemap', type: 'raster', source: 'basemap' },
    ],
  };
}

export interface PageCounters {
  longTasks: number;
  longTaskMs: number;
  frames: number;
  droppedFrames: number;
}

declare global {
  interface Window {
    __tldPerf?: PageCounters;
  }
}

export async function openDashboard(page: Page, stream: RateStream, reducedMotion: 'reduce' | 'no-preference'): Promise<string[]> {
  const errors: string[] = [];
  page.on('pageerror', (e) => errors.push(e.message));
  await page.emulateMedia({ reducedMotion });
  await page.addInitScript(() => {
    const counters = { longTasks: 0, longTaskMs: 0, frames: 0, droppedFrames: 0 };
    window.__tldPerf = counters;
    try {
      new PerformanceObserver((list) => {
        for (const entry of list.getEntries()) {
          counters.longTasks += 1;
          counters.longTaskMs += entry.duration;
        }
      }).observe({ type: 'longtask', buffered: true });
    } catch {
      // No long task timing in this browser: the counts stay 0.
    }
    // A frame budget of 1/60 s; a gap of n budgets means n - 1 frames not drawn.
    let last = 0;
    const tick = (now: number) => {
      if (last > 0) {
        counters.frames += 1;
        const missed = Math.round((now - last) / (1000 / 60)) - 1;
        if (missed > 0) counters.droppedFrames += missed;
      }
      last = now;
      requestAnimationFrame(tick);
    };
    requestAnimationFrame(tick);
  });
  const server: FakeServer = { signedIn: viewer };
  await mockSessions(page, server, [
    { method: 'GET', path: '/api/v1/agents', body: { items: [AGENT_A, AGENT_B], nextCursor: null } },
    { method: 'GET', path: '/api/v1/me/agent-selection', body: { agentIds: [AGENT_A.id], updatedAt: '2026-01-02T03:04:05.678Z' } },
    { method: 'GET', path: '/api/v1/geography/countries', body: geography },
  ]);
  await stream.attach(page);
  await page.route('https://tiles.openfreemap.org/**', async (route) => {
    const url = new URL(route.request().url());
    if (url.pathname.startsWith('/styles/')) {
      const dark = url.pathname.endsWith('/dark');
      await route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(style(dark ? 'test-dark' : 'test-light', dark ? '#202020' : '#eeeeee')) });
      return;
    }
    if (url.pathname.startsWith('/test-tiles/')) {
      await route.fulfill({ status: 200, contentType: 'image/png', body: PNG });
      return;
    }
    await route.abort('blockedbyclient');
  });
  await page.goto('dashboard');
  // The stream is live before any measurement starts.
  await expect.poll(() => stream.sent[AGENT_A.id] ?? 0, { timeout: 20_000 }).toBeGreaterThan(0);
  return errors;
}

/** Picks an agent in the header's agent menu. */
export async function chooseAgent(page: Page, name: string): Promise<void> {
  await page.getByRole('combobox', { name: 'Agent' }).click();
  await page.getByRole('option', { name: new RegExp(name) }).click();
}

export const counters = (page: Page): Promise<PageCounters> => page.evaluate(() => ({ ...window.__tldPerf! }));
