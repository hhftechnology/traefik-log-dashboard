// Drilling down, end to end: every figure that leads to requests opens the
// explorer on the right ones, each step narrows the server's query and is
// undone by Back, the view survives a reload and a shared link, and all of it
// works from the keyboard and on a phone. Records are answered by an
// in-memory log that applies the filters itself (support/access-records.ts).
import { expect, test, type Page, type Request } from '@playwright/test';
import { mockApi, type MockAnswer } from './support/api-mocks';
import { mockSessions, signIn, viewerA, type FakeServer } from './support/auth';
import { accessRecords, answerAccessLogs, matching, RECORDS } from './support/access-records';
import { EVENTS, oracle, serverAnswers, WINDOW_FROM } from './support/summary-oracle';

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
const fmt = (n: number) => n.toLocaleString('en-US');
const refusal = (status: number, error: string, message: string): MockAnswer => ({
  status,
  body: { error, message, requestId: 'synthetic-request-0003' },
});

interface Setup {
  at?: string;
  signedIn?: boolean;
  logs?: (request: Request) => MockAnswer;
}

/** Opens the dashboard and returns the query of every log read, as they come. */
async function open(page: Page, { at = 'dashboard', signedIn = true, logs = answerAccessLogs }: Setup = {}) {
  const server: FakeServer = { signedIn: signedIn ? viewerA : null };
  const reads: URLSearchParams[] = [];
  await mockSessions(page, server, [
    { method: 'GET', path: '/api/v1/agents', body: { items: [agentOne], nextCursor: null } },
    { method: 'GET', path: '/api/v1/overview', body: answers.overview },
    { method: 'GET', path: '/api/v1/metrics/traffic', body: answers.traffic },
    {
      method: 'GET',
      path: `/api/v1/agents/${agentOne.id}/logs/access`,
      respond: (request) => {
        reads.push(new URL(request.url()).searchParams);
        return logs(request);
      },
    },
  ]);
  await page.goto(at);
  return reads;
}

const explorer = (page: Page) => page.getByRole('dialog', { name: 'Explore requests' });
const trail = (page: Page) => explorer(page).getByRole('group', { name: 'Filters' });
const rows = (page: Page) => explorer(page).getByRole('list', { name: 'Requests, newest first' }).locator('button[aria-expanded]');
const tab = (page: Page, name: string) => page.getByRole('tab', { name, exact: true });
const params = (page: Page) => Object.fromEntries(new URL(page.url()).searchParams);

/** The filters of the last log read, without its interval and page. */
function lastFilters(reads: URLSearchParams[]) {
  const query = Object.fromEntries(reads.at(-1) ?? []);
  for (const name of ['from', 'to', 'limit', 'cursor']) delete query[name];
  return query;
}

/** How many rows a filter should show on the first page. */
const firstPage = (query: Record<string, string>) => Math.min(100, matching(new URLSearchParams(query)).length);

test.describe('ways in', () => {
  const overview: { name: string; group: string; button: string | RegExp; filters: Record<string, string> }[] = [
    { name: 'the Requests figure', group: 'Requests', button: 'Explore all requests', filters: {} },
    { name: 'the Error rate figure', group: 'Error rate', button: 'Explore 5xx requests', filters: { status: '5xx' } },
    { name: 'a status class', group: 'Status codes', button: /^Explore 4xx Client error/, filters: { status: '4xx' } },
  ];
  for (const entry of overview) {
    test(`${entry.name} opens its requests`, async ({ page }) => {
      const reads = await open(page);
      await page.getByRole('group', { name: entry.group, exact: true }).getByRole('button', { name: entry.button }).click();
      await expect(explorer(page)).toBeVisible();
      await expect(rows(page)).toHaveCount(firstPage(entry.filters));
      expect(lastFilters(reads)).toEqual(entry.filters);
      expect(params(page)).toEqual({ explore: 'true', ...entry.filters });
    });
  }

  const traffic: { group: string; button: RegExp; filters: Record<string, string> }[] = [
    { group: 'Top services', button: /^Explore svc-01@docker, /, filters: { service: 'svc-01@docker' } },
    { group: 'Top routers', button: /^Explore router-1@docker, /, filters: { router: 'router-1@docker' } },
    { group: 'Top routes', button: /^Explore \/synthetic\/1, /, filters: { pathPrefix: '/synthetic/1' } },
    { group: 'Top hosts', button: /^Explore host-1\.example\.test, /, filters: { host: 'host-1.example.test' } },
    { group: 'Response mix', button: /3xx$/, filters: { status: '3xx' } },
  ];
  test('every traffic ranking opens the requests of its row', async ({ page }) => {
    const reads = await open(page, { at: 'dashboard?tab=traffic' });
    for (const entry of traffic) {
      await page.getByRole('group', { name: entry.group, exact: true }).getByRole('button', { name: entry.button }).click();
      await expect(explorer(page), entry.group).toBeVisible();
      await expect.poll(() => lastFilters(reads), entry.group).toEqual(entry.filters);
      await page.keyboard.press('Escape');
      await expect(explorer(page)).toBeHidden();
      expect(params(page)).toEqual({ tab: 'traffic' });
    }
  });

  test('the Active services figure leads to the service rankings', async ({ page }) => {
    await open(page);
    await page.getByRole('button', { name: 'Show services' }).click();
    await expect(tab(page, 'Traffic')).toHaveAttribute('aria-selected', 'true');
    await expect(page.getByRole('group', { name: 'Top services' })).toBeVisible();
  });

  test('a ranking lists every value on request', async ({ page }) => {
    await open(page, { at: 'dashboard?tab=traffic' });
    const card = page.getByRole('group', { name: 'Top services' });
    await expect(card.getByRole('listitem')).toHaveCount(11);
    await card.getByRole('button', { name: 'Show all 17 services' }).click();
    await expect(card.getByRole('listitem')).toHaveCount(17);
    await card.getByRole('button', { name: 'Show fewer' }).click();
    await expect(card.getByRole('listitem')).toHaveCount(11);
  });

  test('an interval picked on the timeline zooms the range or opens its requests', async ({ page }) => {
    const reads = await open(page);
    const plot = page.getByRole('group', { name: 'Request timeline' }).getByRole('application');
    await plot.focus();
    await page.keyboard.press('Home');
    await page.keyboard.press('Enter');
    const picked = page.getByRole('group', { name: 'Selected interval' });
    const interval = { from: WINDOW_FROM, to: '2026-01-02T00:05:00.000Z' };

    await picked.getByRole('button', { name: 'See requests' }).click();
    await expect(explorer(page)).toBeVisible();
    await expect.poll(() => reads.at(-1)?.get('from')).toBe(interval.from);
    expect(reads.at(-1)?.get('to')).toBe(interval.to);

    await page.goBack();
    await expect(explorer(page)).toBeHidden();
    expect(params(page)).toEqual({});
    await picked.getByRole('button', { name: 'Zoom in' }).click();
    await expect.poll(() => params(page)).toEqual(interval);
    await expect(page.getByRole('radio', { name: 'Custom' }).first()).toBeChecked();
  });

  test('picking a service still highlights it, and the pick leads to its requests from Logs', async ({ page }) => {
    const reads = await open(page, { at: 'dashboard?tab=traffic' });
    const service = page.getByRole('group', { name: 'Top services' }).getByRole('button', { name: /^svc-00@docker/ });
    await service.click();
    await expect(service).toHaveAttribute('aria-pressed', 'true');
    await expect(explorer(page)).toBeHidden();
    await tab(page, 'Logs').click();
    await page.getByTestId('linked-selection').getByRole('button', { name: 'Explore requests' }).click();
    await expect(explorer(page)).toBeVisible();
    await expect.poll(() => lastFilters(reads)).toEqual({ service: 'svc-00@docker' });
  });
});

test.describe('the trail', () => {
  test('each step narrows the query, and Back and Forward walk it', async ({ page }) => {
    const reads = await open(page, { at: 'dashboard?tab=traffic' });
    await page.getByRole('group', { name: 'Top services' }).getByRole('button', { name: /^Explore svc-00@docker/ }).click();
    await expect(rows(page)).toHaveCount(100);

    await explorer(page).getByRole('radio', { name: '5xx' }).click();
    await expect.poll(() => lastFilters(reads)).toEqual({ service: 'svc-00@docker', status: '5xx' });
    await expect(rows(page)).toHaveCount(firstPage({ service: 'svc-00@docker', status: '5xx' }));

    await explorer(page).getByRole('tab', { name: 'Path' }).click();
    await explorer(page).getByRole('button', { name: /^Only \/synthetic\/0, / }).click();
    const three = { service: 'svc-00@docker', status: '5xx', pathPrefix: '/synthetic/0' };
    await expect.poll(() => lastFilters(reads)).toEqual(three);
    await expect(rows(page)).toHaveCount(firstPage(three));
    await expect(trail(page)).toContainText('Path starts with /synthetic/0');

    await page.goBack();
    await expect(trail(page)).not.toContainText('Path');
    await expect(trail(page)).toContainText('Status 5xx');
    await page.goBack();
    await expect(trail(page)).not.toContainText('Status');
    await page.goForward();
    await expect(trail(page)).toContainText('Status 5xx');
    await page.goBack();
    await page.goBack();
    await expect(explorer(page)).toBeHidden();
    await expect(tab(page, 'Traffic')).toHaveAttribute('aria-selected', 'true');
  });

  test('filters come off one at a time or all at once', async ({ page }) => {
    const reads = await open(page, { at: 'dashboard?explore=true&service=svc-00%40docker&status=404&method=GET' });
    await expect.poll(() => lastFilters(reads)).toEqual({ service: 'svc-00@docker', status: '404', method: 'GET' });
    await trail(page).getByRole('button', { name: /Status 404/ }).click();
    await expect.poll(() => lastFilters(reads)).toEqual({ service: 'svc-00@docker', method: 'GET' });
    await expect(trail(page)).toBeFocused();
    await trail(page).getByRole('button', { name: 'Clear all' }).click();
    await expect.poll(() => lastFilters(reads)).toEqual({});
    await expect(trail(page)).toContainText('Every request in the range');
  });

  test('a request opens in place and any of its values narrows further', async ({ page }) => {
    const reads = await open(page, { at: 'dashboard?explore=true' });
    const first = accessRecords[0];
    await rows(page).first().click();
    await expect(rows(page).first()).toHaveAttribute('aria-expanded', 'true');
    await expect(explorer(page)).toContainText(first.clientIp!);
    await expect(explorer(page)).toContainText('websecure');
    await explorer(page).getByRole('button', { name: `Only host ${first.host}` }).click();
    await expect.poll(() => lastFilters(reads)).toEqual({ host: first.host });
    await expect(trail(page)).toContainText(`Host ${first.host}`);
  });

  test('the map opens the request behind a mark', async ({ page }) => {
    await open(page, { at: 'dashboard?explore=true' });
    await explorer(page).getByTestId('request-map').locator('svg').click({ position: { x: 3, y: 40 } });
    const opened = explorer(page).locator('button[aria-expanded="true"]');
    await expect(opened).toHaveCount(1);
    await expect(opened).toBeInViewport();
  });
});

test.describe('reading the log', () => {
  test('older requests load by cursor over the same interval until none are left', async ({ page }) => {
    const reads = await open(page, { at: 'dashboard?explore=true' });
    const more = explorer(page).getByRole('button', { name: 'Load older requests' });
    await expect(rows(page)).toHaveCount(100);
    await expect(explorer(page)).toContainText('The 100 newest matching requests');
    await more.click();
    await expect(rows(page)).toHaveCount(200);
    await more.click();
    await expect(rows(page)).toHaveCount(RECORDS);
    await expect(more).toBeHidden();
    await expect(explorer(page)).toContainText(`All ${RECORDS} matching requests`);
    const pages = reads.slice(-3);
    expect(pages.map((q) => q.get('cursor'))).toEqual([null, '100', '200']);
    expect(new Set(pages.map((q) => `${q.get('from')}|${q.get('to')}`)).size).toBe(1);
    const ids = await rows(page).evaluateAll((all) => all.map((row) => row.id));
    expect(new Set(ids).size).toBe(RECORDS);
  });

  test('a failed page keeps the loaded ones and can be tried again', async ({ page }) => {
    let broken = true;
    await open(page, {
      at: 'dashboard?explore=true',
      logs: (request) => {
        const isMore = new URL(request.url()).searchParams.has('cursor');
        return isMore && broken ? refusal(502, 'agent_unreachable', 'The agent did not answer.') : answerAccessLogs(request);
      },
    });
    const more = explorer(page).getByRole('button', { name: 'Load older requests' });
    await more.click();
    await expect(explorer(page).getByRole('alert')).toContainText('The agent did not answer.');
    await expect(rows(page)).toHaveCount(100);
    broken = false;
    await more.click();
    await expect(rows(page)).toHaveCount(200);
    await expect(explorer(page).getByRole('alert')).toHaveCount(0);
  });

  test('an agent that does not answer says so, and Try again recovers', async ({ page }) => {
    let broken = true;
    await open(page, {
      at: 'dashboard?explore=true',
      logs: (request) => (broken ? refusal(502, 'agent_unreachable', 'The agent did not answer.') : answerAccessLogs(request)),
    });
    await expect(explorer(page).getByRole('alert')).toContainText('The agent did not answer.');
    broken = false;
    await explorer(page).getByRole('button', { name: 'Try again' }).click();
    await expect(rows(page)).toHaveCount(100);
  });

  test('no permission is explained, with nothing to retry', async ({ page }) => {
    await open(page, { at: 'dashboard?explore=true', logs: () => refusal(403, 'forbidden', 'Not allowed.') });
    await expect(explorer(page)).toContainText('You don’t have permission to read this agent’s requests.');
    await expect(explorer(page).getByRole('button', { name: 'Try again' })).toHaveCount(0);
  });

  test('no matches is said plainly, and the filters stay to be changed', async ({ page }) => {
    await open(page, { at: 'dashboard?explore=true&status=1xx' });
    await expect(explorer(page)).toContainText('No matching requests in the agent’s log');
    await trail(page).getByRole('button', { name: /Status 1xx/ }).click();
    await expect(rows(page)).toHaveCount(100);
  });
});

test.describe('the address', () => {
  test('a reload keeps the tab, the range and the trail', async ({ page }) => {
    const reads = await open(page);
    await tab(page, 'Traffic').click();
    await page.getByRole('radio', { name: '7 days' }).click();
    await page.getByRole('group', { name: 'Top hosts' }).getByRole('button', { name: /^Explore host-0/ }).click();
    const view = { tab: 'traffic', range: '7d', explore: 'true', host: 'host-0.example.test' };
    await expect.poll(() => params(page)).toEqual(view);
    await page.reload();
    await expect(rows(page)).toHaveCount(100);
    expect(params(page)).toEqual(view);
    expect(lastFilters(reads)).toEqual({ host: 'host-0.example.test' });
    const last = reads.at(-1)!;
    expect(Date.parse(last.get('to')!) - Date.parse(last.get('from')!)).toBe(7 * 24 * 60 * 60_000);
    await page.keyboard.press('Escape');
    await expect(tab(page, 'Traffic')).toHaveAttribute('aria-selected', 'true');
    await expect(page.getByRole('radio', { name: '7 days' })).toBeChecked();
  });

  test('a shared link opens the same view after sign-in', async ({ page }) => {
    const reads = await open(page, { at: 'dashboard?tab=traffic&explore=true&service=svc-01%40docker&status=5xx', signedIn: false });
    await signIn(page, viewerA.username);
    await expect(trail(page)).toContainText('Service svc-01@docker');
    await expect(trail(page)).toContainText('Status 5xx');
    expect(lastFilters(reads)).toEqual({ service: 'svc-01@docker', status: '5xx' });
  });

  test('Copy link pins the interval that was read', async ({ page }) => {
    await page.addInitScript(() => {
      Object.defineProperty(navigator, 'clipboard', {
        value: { writeText: async (text: string) => void ((window as unknown as { __copied: string }).__copied = text) },
      });
    });
    const reads = await open(page, { at: 'dashboard?range=1h&explore=true&status=404' });
    await expect(rows(page)).toHaveCount(firstPage({ status: '404' }));
    await explorer(page).getByRole('button', { name: 'Copy link' }).click();
    await expect.poll(() => page.evaluate(() => (window as unknown as { __copied?: string }).__copied)).toBeTruthy();
    const link = new URL(await page.evaluate(() => (window as unknown as { __copied: string }).__copied));
    expect(Object.fromEntries(link.searchParams)).toEqual({
      explore: 'true',
      status: '404',
      from: reads.at(-1)!.get('from'),
      to: reads.at(-1)!.get('to'),
    });
  });

  test('values the server would refuse are dropped, never sent', async ({ page }) => {
    const reads = await open(page, { at: 'dashboard?tab=nope&range=99y&explore=true&status=999&method=BREW&path=relative&host=host-0.example.test' });
    await expect(rows(page)).toHaveCount(100);
    expect(lastFilters(reads)).toEqual({ host: 'host-0.example.test' });
    await expect(page.getByRole('heading', { name: 'Overview', includeHidden: true })).toBeAttached();
  });

  test('Back returns to the last tab', async ({ page }) => {
    await open(page);
    await tab(page, 'Traffic').click();
    await tab(page, 'Clients').click();
    await page.goBack();
    await expect(tab(page, 'Traffic')).toHaveAttribute('aria-selected', 'true');
    await page.goBack();
    await expect(tab(page, 'Overview')).toHaveAttribute('aria-selected', 'true');
  });
});

test('the whole path works from the keyboard, and closing gives focus back', async ({ page }) => {
  const reads = await open(page);
  const figure = page.getByRole('button', { name: 'Explore 5xx requests' });
  await figure.focus();
  await page.keyboard.press('Enter');
  await expect(rows(page)).toHaveCount(firstPage({ status: '5xx' }));
  await rows(page).first().focus();
  await page.keyboard.press('Enter');
  await expect(rows(page).first()).toHaveAttribute('aria-expanded', 'true');
  await page.keyboard.press('Tab');
  await expect(explorer(page).getByRole('button', { name: 'Only service svc-00@docker' })).toBeFocused();
  await page.keyboard.press('Enter');
  await expect(trail(page)).toBeFocused();
  await expect.poll(() => lastFilters(reads)).toEqual({ status: '5xx', service: 'svc-00@docker' });
  await page.keyboard.press('Escape');
  await expect(explorer(page)).toBeHidden();
  await expect(figure).toBeFocused();
});

for (const width of [320, 390]) {
  test(`everything fits a ${width} px phone, with every section named`, async ({ page }) => {
    await page.setViewportSize({ width, height: 844 });
    await open(page, { at: 'dashboard?tab=logs' });
    const overflow = () => page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth);
    // The tab opened by the address is scrolled into view, with its name.
    await expect(tab(page, 'Logs').getByText('Logs').first()).toBeInViewport();
    for (const name of ['Overview', 'Traffic']) {
      await tab(page, name).click();
      await expect(page.getByRole('heading', { name, exact: true })).toBeVisible();
      await expect(tab(page, name).getByText(name).first()).toBeVisible();
      expect(await overflow(), name).toBeLessThanOrEqual(0);
    }
    await page.getByRole('group', { name: 'Top services' }).getByRole('button', { name: /^Explore svc-00@docker/ }).click();
    await expect(rows(page)).toHaveCount(100);
    await rows(page).first().click();
    const inside = await explorer(page).evaluate((dialog) => {
      const wide = [...dialog.querySelectorAll('*')].filter((e) => e.scrollWidth > e.clientWidth && getComputedStyle(e).overflowX === 'auto');
      return { right: dialog.getBoundingClientRect().right - window.innerWidth, wide: wide.map((e) => e.className) };
    });
    expect(inside).toEqual({ right: 0, wide: [] });
    expect(await overflow()).toBeLessThanOrEqual(0);
  });
}

test('the figures behind the ways in are the server’s', async ({ page }) => {
  await open(page);
  await expect(page.getByRole('group', { name: 'Requests', exact: true })).toContainText(fmt(EVENTS));
  await expect(page.getByRole('group', { name: 'Status codes' }).getByRole('button', { name: /^Explore 5xx/ })).toHaveAccessibleName(
    `Explore 5xx Server error, ${fmt(expected.errors5xx)} requests`,
  );
});

test('the demo page drills down on made-up records, with no call to the server', async ({ page }) => {
  const api = await mockApi(page);
  await page.goto('dashboard/demo');
  await page.getByRole('button', { name: 'Explore 5xx requests' }).click();
  await expect(rows(page)).toHaveCount(100);
  await expect(rows(page).first()).toContainText(/50\d/);
  await rows(page).first().click();
  await explorer(page).getByRole('button', { name: /^Only service / }).click();
  await expect(trail(page)).toContainText('Service demo-svc-');
  await page.goBack();
  await expect(trail(page)).not.toContainText('Service');
  expect(api.calls.filter((call) => call.includes('/logs/access'))).toEqual([]);
});
