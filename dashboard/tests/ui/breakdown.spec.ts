// Breakdown charts and gauges in a production build, under / and /tld/,
// against the 30,000-event oracle with a few unknown (0) and 1xx statuses
// mixed in: the status card's classes and the Top Services table both add
// up to the oracle's total, unknown statuses included (#188), and the
// latency meters show the server's percentiles exactly, "No data" for a
// missing one. With reduced motion nothing in these cards animates.
import { expect, test, type Page } from '@playwright/test';
import { mockSessions, signIn, viewerA, type FakeServer } from './support/auth';
import { EVENTS, SERVICES, events, serverAnswers } from './support/summary-oracle';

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

// The oracle's events with 30 answered without a status (0) and 12 with 101.
const list = events().map((e, i) => (i < 30 ? { ...e, status: 0 } : i < 42 ? { ...e, status: 101 } : e));

function classOf(status: number): string {
  if (status >= 100 && status < 600) return `${Math.floor(status / 100)}xx`;
  return 'unknown';
}

const expectedClasses = list.reduce<Record<string, number>>((acc, e) => {
  const cls = classOf(e.status);
  acc[cls] = (acc[cls] ?? 0) + 1;
  return acc;
}, {});

const num = (text: string | null | undefined) => Number((text ?? '').replace(/[^0-9]/g, ''));

type Latency = { p50Ms: number | null; p95Ms: number | null; p99Ms: number | null; averageMs: number | null };

async function open(page: Page, latency?: Latency) {
  const server: FakeServer = { signedIn: null };
  const body = serverAnswers(list);
  if (latency) body.overview.latency = latency;
  await mockSessions(page, server, [
    { method: 'GET', path: '/api/v1/agents', respond: () => ({ status: 200, body: { items: [agentOne], nextCursor: null } }) },
    { method: 'GET', path: '/api/v1/overview', respond: () => ({ status: 200, body: body.overview }) },
    { method: 'GET', path: '/api/v1/metrics/traffic', respond: () => ({ status: 200, body: body.traffic }) },
  ]);
  await page.goto('dashboard');
  await signIn(page, viewerA.username);
  return body;
}

test('the status card lists every class, unknown included, and adds up to the total (#188)', async ({ page }) => {
  await open(page);
  const card = page.getByRole('group', { name: 'Status codes', exact: true });
  await expect(card.getByTestId('status-total')).toContainText(`${EVENTS.toLocaleString('en-US')} requests`);
  const items = card.getByRole('listitem');
  await expect(items).toHaveCount(6);
  const texts = await items.allTextContents();
  const shown = Object.fromEntries(texts.map((t) => [t.startsWith('Unknown') ? 'unknown' : t.slice(0, 3), num(t.match(/[\d,]+$/)?.[0])]));
  expect(shown).toEqual({
    '1xx': 12,
    '2xx': expectedClasses['2xx'],
    '3xx': expectedClasses['3xx'],
    '4xx': expectedClasses['4xx'],
    '5xx': expectedClasses['5xx'],
    unknown: 30,
  });
  expect(Object.values(shown).reduce((a, b) => a + b, 0)).toBe(EVENTS);

  await card.getByRole('radio', { name: 'Table' }).click();
  const rows = card.getByTestId('status-table').locator('tbody tr');
  await expect(rows).toHaveCount(7);
  await expect(rows.last()).toContainText(EVENTS.toLocaleString('en-US'));
  await expect(rows.last()).toContainText('100.0%');
});

test('the Top Services table view adds up to the total with an Other row (#188)', async ({ page }) => {
  await open(page);
  await page.getByRole('tab', { name: 'Traffic' }).click();
  const card = page.getByRole('group', { name: 'Top Services' });
  await card.getByRole('radio', { name: 'Table' }).click();
  const rows = card.getByTestId('ranking-table').locator('tbody tr');
  await expect(rows).toHaveCount(12); // 10 services, Other, Total
  const cells = await rows.evaluateAll((trs) => trs.map((tr) => [...tr.querySelectorAll('th, td')].map((c) => c.textContent?.trim() ?? '')));
  expect(cells[10][0]).toBe(`Other (${SERVICES - 10} services)`);
  expect(cells[11][0]).toBe('Total');
  expect(num(cells[11][1])).toBe(EVENTS);
  expect(cells.slice(0, 11).reduce((a, c) => a + num(c[1]), 0)).toBe(EVENTS);
});

test('the latency meters show the server percentiles, and No data for a missing one', async ({ page }) => {
  await open(page, { p50Ms: 40, p95Ms: 120, p99Ms: null, averageMs: 55 });
  const card = page.getByRole('group', { name: 'Response time percentiles', exact: true });
  await expect(card.getByTestId('meter-value')).toHaveText(['40 ms', '120 ms', 'No data']);
  await expect(card.getByRole('meter')).toHaveCount(2);
  await expect(card.getByTestId('latency-mean')).toHaveText('Mean 55 ms');
});

test('with reduced motion, the breakdown cards have no transitions or animations', async ({ page }) => {
  await page.emulateMedia({ reducedMotion: 'reduce' });
  await open(page);
  for (const name of ['Status codes', 'Response time percentiles']) {
    const card = page.getByRole('group', { name, exact: true });
    await expect(card).toBeVisible();
    // The design system's reduced-motion rule sets every duration to 1 ms,
    // so anything longer than that is motion the cards added themselves.
    const moving = await card.evaluate((root) => {
      const seconds = (list: string) => list.split(',').map((d) => (d.trim().endsWith('ms') ? parseFloat(d) / 1000 : parseFloat(d)));
      return [...root.querySelectorAll('[data-bar-fill], [data-tone]')].filter((el) => {
        const s = getComputedStyle(el);
        const animated = s.animationName !== 'none' && seconds(s.animationDuration).some((d) => d > 0.001);
        return animated || seconds(s.transitionDuration).some((d) => d > 0.001);
      }).length;
    });
    expect(moving).toBe(0);
  }
});
