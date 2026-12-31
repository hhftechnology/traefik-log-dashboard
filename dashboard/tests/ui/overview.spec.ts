// The overview and traffic sections show the server's totals for a 30,000
// event window while the browser keeps at most 1,000 records (the default
// display limit), so the totals equal the oracle's count (#223), 17 services
// stay 17 beside a top-10 ranking (#188), the range control is visible and
// reads a new interval (#187), and the top figures show at 375 px and
// 1440 px (#21).
import { expect, test, type Page, type Request } from '@playwright/test';
import { mockSessions, signIn, viewerA, type FakeServer } from './support/auth';
import { EVENTS, SERVICES, oracle, serverAnswers } from './support/summary-oracle';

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

const answers = serverAnswers();
const expected = oracle();

function fmt(n: number): string {
  return n.toLocaleString('en-US');
}

async function openDashboard(page: Page) {
  const server: FakeServer = { signedIn: null };
  const summaryCalls: Request[] = [];
  await mockSessions(page, server, [
    { method: 'GET', path: '/api/v1/agents', respond: () => ({ status: 200, body: { items: [agentOne], nextCursor: null } }) },
    {
      method: 'GET',
      path: '/api/v1/overview',
      respond: (request) => {
        summaryCalls.push(request);
        return { status: 200, body: answers.overview };
      },
    },
    {
      method: 'GET',
      path: '/api/v1/metrics/traffic',
      respond: (request) => {
        summaryCalls.push(request);
        return { status: 200, body: answers.traffic };
      },
    },
  ]);
  await page.goto('dashboard');
  await signIn(page, viewerA.username);
  return summaryCalls;
}

test('overview totals equal the oracle beyond the 1,000-row display limit (#223)', async ({ page }) => {
  expect(expected.total).toBe(EVENTS);
  const calls = await openDashboard(page);
  const requests = page.getByRole('group', { name: 'Requests', exact: true });
  await expect(requests).toContainText(fmt(EVENTS));
  await expect(page.getByRole('group', { name: 'Error rate', exact: true })).toContainText(`5xx ${fmt(expected.errors5xx)}`);
  await expect(page.getByRole('group', { name: 'Error rate', exact: true })).toContainText(`4xx ${fmt(expected.errors4xx)}`);
  await expect(page.getByRole('group', { name: 'Active services', exact: true })).toContainText(String(SERVICES));

  // The browser asked the server for the selected agent's summaries.
  const forAgent = () =>
    calls
      .map((r) => new URL(r.url()))
      .filter((u) => u.pathname.endsWith('/metrics/traffic') && u.searchParams.getAll('agentId').join() === agentOne.id);
  await expect.poll(() => forAgent().length).toBeGreaterThan(0);
  expect(forAgent()[0].searchParams.get('top')).toBe('100');
});

test('traffic ranking shows the top 10 and an Other row that closes the total (#188)', async ({ page }) => {
  await openDashboard(page);
  await page.getByRole('tab', { name: 'Traffic' }).click();
  const card = page.getByRole('group', { name: 'Top services' });
  await expect(card.getByTestId('ranking-summary')).toHaveText(`${fmt(EVENTS)} requests · ${SERVICES} services`);
  await expect(card.getByRole('listitem')).toHaveCount(11);

  const sorted = [...expected.services.values()].sort((a, b) => b - a);
  const other = sorted.slice(10).reduce((a, b) => a + b, 0);
  await expect(card.getByTestId('ranking-other')).toContainText(`Other (${SERVICES - 10} services)`);
  await expect(card.getByTestId('ranking-other')).toContainText(fmt(other));
  expect(sorted.slice(0, 10).reduce((a, b) => a + b, 0) + other).toBe(EVENTS);
});

test('the range control is visible and reads a new interval (#187)', async ({ page }) => {
  const calls = await openDashboard(page);
  await expect(page.getByRole('group', { name: 'Requests', exact: true })).toContainText(fmt(EVENTS));
  const range = page.getByRole('radiogroup', { name: 'Time range' }).first();
  await expect(range).toBeVisible();
  await expect(page.getByTestId('time-range').first()).toContainText('sent');

  const before = calls.length;
  await range.getByRole('radio', { name: '7 days' }).click();
  await expect.poll(() => calls.length).toBeGreaterThan(before);
  const last = new URL(calls[calls.length - 1].url());
  const span = Date.parse(last.searchParams.get('to')!) - Date.parse(last.searchParams.get('from')!);
  expect(span).toBe(7 * 24 * 60 * 60_000);
});

for (const width of [375, 1440]) {
  test(`top statistics are visible at ${width} px (#21)`, async ({ page }) => {
    await page.setViewportSize({ width, height: 900 });
    await openDashboard(page);
    const requests = page.getByRole('group', { name: 'Requests', exact: true });
    await expect(requests).toContainText(fmt(EVENTS));
    await requests.scrollIntoViewIfNeeded();
    await expect(requests).toBeInViewport();
    await expect(page.getByRole('radiogroup', { name: 'Time range' }).first()).toBeVisible();
  });
}

for (const width of [375, 1440]) {
  test(`the timeline's time labels never overlap at ${width} px`, async ({ page }) => {
    await page.setViewportSize({ width, height: 900 });
    await openDashboard(page);
    const labels = page.getByRole('group', { name: 'Request timeline' }).locator('.recharts-xAxis-tick-labels .recharts-cartesian-axis-tick-value');
    await expect(labels.first()).toBeVisible();
    const boxes = await labels.evaluateAll((all) => all.map((e) => e.getBoundingClientRect()).map(({ left, right }) => ({ left, right })));
    expect(boxes.length).toBeGreaterThan(1);
    for (let i = 1; i < boxes.length; i++) expect(boxes[i].left).toBeGreaterThan(boxes[i - 1].right);
  });
}
