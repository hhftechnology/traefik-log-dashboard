// The overview's request timeline in a production build, under / and /tld/,
// against a series with a 10-minute gap, real zeros, a spike and an
// unfinished trailing bucket: the chart's table view equals the API fixture
// row for row, the line breaks at the gap, and with reduced motion nothing
// animates. Fixtures: src/test/fixtures/series (expected tables by hand).
import { expect, test, type Page } from '@playwright/test';
import { mockSessions, signIn, viewerA, type FakeServer } from './support/auth';
import { serverAnswers } from './support/summary-oracle';
import { hourWithGap } from '../../src/test/fixtures/series';

const agentOne = {
  id: 'agt_synthetic_1',
  name: 'Synthetic Agent One',
  url: 'http://127.0.0.1:9/',
  enabled: true,
  source: 'dashboard',
  description: null,
  tokenSet: false,
  status: 'online',
  lastCheckedAt: null,
  createdAt: '2026-01-02T03:04:05.678Z',
  updatedAt: '2026-01-02T03:04:05.678Z',
};

const STATE = { complete: 'Complete', incomplete: 'Not fully summarized', missing: 'No data' } as const;

function answers() {
  const base = serverAnswers();
  const interval = { from: hourWithGap.from, to: hourWithGap.to, complete: false, granularity: 'minute' as const };
  return {
    overview: { ...base.overview, interval },
    traffic: { ...base.traffic, interval, bucketMs: hourWithGap.bucketMs, series: hourWithGap.series },
  };
}

async function openOverview(page: Page) {
  const server: FakeServer = { signedIn: null };
  const body = answers();
  await mockSessions(page, server, [
    { method: 'GET', path: '/api/v1/agents', respond: () => ({ status: 200, body: { items: [agentOne], nextCursor: null } }) },
    { method: 'GET', path: '/api/v1/overview', respond: () => ({ status: 200, body: body.overview }) },
    { method: 'GET', path: '/api/v1/metrics/traffic', respond: () => ({ status: 200, body: body.traffic }) },
  ]);
  await page.goto('dashboard');
  await signIn(page, viewerA.username);
  const timeline = page.getByRole('group', { name: 'Request timeline', exact: true });
  await expect(timeline).toBeVisible();
  return timeline;
}

test('the timeline table view equals the API fixture, gaps as No data and zeros as 0', async ({ page }) => {
  const timeline = await openOverview(page);
  await timeline.getByRole('radio', { name: 'Table' }).click();
  const rows = timeline.getByTestId('chart-table').locator('tbody tr');
  await expect(rows).toHaveCount(hourWithGap.expected.length);
  const shown = await rows.evaluateAll((trs) =>
    trs.map((tr) => [tr.querySelector('time')?.getAttribute('datetime'), ...[...tr.querySelectorAll('th, td')].slice(1).map((c) => c.textContent?.trim())]),
  );
  const show = (v: number | null) => (v === null ? 'No data' : v.toLocaleString('en-US'));
  expect(shown).toEqual(hourWithGap.expected.map(([start, requests, errors, state]) => [start, show(requests), show(errors), STATE[state]]));
});

test('the timeline breaks at the gap and marks the unfinished bucket', async ({ page }) => {
  const timeline = await openOverview(page);
  const curves = timeline.locator('.recharts-area-curve');
  await expect(curves).toHaveCount(2);
  for (const d of await curves.evaluateAll((paths) => paths.map((p) => p.getAttribute('d') ?? ''))) {
    expect(d.match(/M/g)).toHaveLength(2);
  }
  await expect(timeline.locator('[data-incomplete="true"]')).toHaveCount(2);
  await expect(timeline.getByTestId('chart-summary')).toContainText('2 of 12 intervals have no data');
});

test('nothing in the timeline animates under reduced motion', async ({ page }) => {
  await page.emulateMedia({ reducedMotion: 'reduce' });
  const timeline = await openOverview(page);
  await expect(timeline.locator('[data-reduced-motion="true"]')).toHaveCount(1);
  await expect(timeline.locator('.recharts-area-curve')).toHaveCount(2);
  await timeline.locator('.recharts-surface').first().hover();
  const running = await timeline.evaluate((el) => document.getAnimations().filter((a) => el.contains((a.effect as KeyframeEffect | null)?.target as Node)).length);
  expect(running).toBe(0);
});
