// Every form says what is wrong before anything is sent, a dropdown opens
// below its control, countries have flags, and a part of the page whose file
// fails to load once still appears. All data is synthetic.
import { expect, test, type Page } from '@playwright/test';
import type { MockOverride } from './support/api-mocks';
import { mockApi } from './support/api-mocks';
import { mockSessions, viewerA } from './support/auth';
import { serveRuntimeConfig } from './support/runtime-config';

const T0 = '2026-01-02T03:04:05.678Z';
const admin = {
  ...viewerA,
  role: 'admin',
  permissions: [...viewerA.permissions, 'agents:write', 'alerts:read', 'alerts:write', 'notifications:read', 'notifications:write', 'geography:read', 'settings:read', 'settings:write'],
  agentAccess: { all: true, agentIds: [] },
} as typeof viewerA;

async function signedIn(page: Page, extra: MockOverride[] = []) {
  return mockSessions(page, { signedIn: admin }, [
    { method: 'GET', path: '/api/v1/agents', body: { items: [], nextCursor: null } },
    { method: 'GET', path: '/api/v1/settings/client', body: { agentsManagedByEnvironment: false } },
    { method: 'GET', path: '/api/v1/me/agent-selection', body: { agentIds: [], updatedAt: T0 } },
    ...extra,
  ]);
}

const writes = (calls: string[]) => calls.filter((call) => /^(POST|PUT|PATCH|DELETE) /.test(call));

test('setup names each missing or wrong value and send nothing', async ({ page }) => {
  const api = await mockApi(page, []);
  await page.goto('setup');
  // The username is filled in for the person, so take it out first.
  await page.getByLabel('Administrator username').fill('');
  await page.getByRole('button', { name: 'Create administrator' }).click();
  for (const text of ['Enter the setup token.', 'Enter the username.', 'Enter a new password.', 'Enter the password again.']) {
    await expect(page.getByText(text)).toBeVisible();
  }
  await expect(page.getByLabel('Setup token')).toBeFocused();
  await page.getByLabel('Setup token').fill('two words');
  await page.getByLabel('Password', { exact: true }).fill('short');
  await page.getByLabel('Confirm password').fill('other');
  await page.getByRole('button', { name: 'Create administrator' }).click();
  await expect(page.getByText('A token has no spaces or line breaks. Copy it again.')).toBeVisible();
  await expect(page.getByText(/^Use at least \d+ characters\.$/)).toBeVisible();
  await expect(page.getByText('The passwords don’t match.')).toBeVisible();
  expect(writes(api.calls)).toEqual([]);
});

test('the account forms check the token, the password and the code', async ({ page }) => {
  const api = await signedIn(page);
  await page.goto('settings/account');

  await page.getByRole('button', { name: 'Change password' }).click();
  await expect(page.getByText('Enter a new password.')).toBeVisible();
  await expect(page.getByLabel('Current password').first()).toBeFocused();

  await page.getByRole('button', { name: 'Create token' }).click();
  const dialog = page.getByRole('dialog');
  await dialog.getByLabel('Expires after (days)').fill('0');
  await dialog.getByRole('button', { name: 'Create token' }).click();
  await expect(dialog.getByText('Enter a name.')).toBeVisible();
  await expect(dialog.getByText('Enter a whole number of days from 1 to 365.')).toBeVisible();
  expect(writes(api.calls)).toEqual([]);
});

test('a new agent says what is missing', async ({ page }) => {
  const api = await signedIn(page);
  await page.goto('settings/agents');
  await page.getByRole('button', { name: 'Add an agent' }).first().click();
  await page.getByRole('textbox', { name: 'Agent URL' }).fill('traefik-agent');
  await page.getByRole('button', { name: 'Add agent' }).click();
  await expect(page.getByText('Enter a full URL, such as http://traefik-agent:5000.')).toBeVisible();
  await expect(page.getByText('Enter a name.')).toBeVisible();
  expect(writes(api.calls)).toEqual([]);
});

test('the filter settings refuse a value and say what to enter', async ({ page }) => {
  await signedIn(page);
  await page.goto('settings/filters');
  for (const [button, value, message] of [
    ['Add proxy header', 'x y', 'Use letters, numbers and dashes only, such as X-Custom-IP.'],
    ['Add path to exclude', 'health', 'A path starts with /, such as /health.'],
    ['Add status code to exclude', '999', 'Enter a status code from 100 to 599.'],
  ]) {
    const add = page.getByRole('button', { name: button });
    await add.locator('xpath=preceding::input[1]').fill(value);
    await add.click();
    await expect(page.getByText(message)).toBeVisible();
  }
});

for (const width of [1440, 390]) {
  test(`a dropdown opens below its control with its first choice in view at ${width} px`, async ({ page }) => {
    await page.setViewportSize({ width, height: 1000 });
    await signedIn(page);
    await page.goto('settings/filters');
    await page.getByRole('button', { name: 'New filter' }).click();
    const control = page.getByRole('combobox', { name: 'Filter by' });
    await control.click();
    const list = page.getByRole('listbox');
    await expect(list).toBeVisible();
    await expect(list.getByRole('option').first()).toBeInViewport({ ratio: 1 });
    const [above, below] = [await control.boundingBox(), await list.boundingBox()];
    expect(below!.y).toBeGreaterThanOrEqual(above!.y + above!.height);
    expect(below!.x + below!.width).toBeLessThanOrEqual(width);
  });
}

test('a part of the dashboard whose file fails once still appears', async ({ page }) => {
  await signedIn(page);
  await serveRuntimeConfig(page, { showDemoPage: true });
  let failed = 0;
  await page.route(/\/assets\/GeographySection-[^/]+\.js$/, (route) => {
    failed += 1;
    return failed === 1 ? route.abort('connectionreset') : route.fallback();
  });
  await page.goto('dashboard/demo');
  await page.getByRole('tab', { name: 'Geography' }).click();
  await expect(page.getByRole('table', { name: 'Requests by location' })).toBeVisible({ timeout: 15_000 });
  await expect(page.getByText('Something went wrong')).toHaveCount(0);
  expect(failed).toBeGreaterThan(0);
});

// Safari answers a failed file from memory, also after a reload, until it is
// downloaded past the cache. Chromium does not, so the route acts it out.
test('a part whose failure the browser remembers appears after one reload', async ({ page }) => {
  await signedIn(page);
  await serveRuntimeConfig(page, { showDemoPage: true });
  let fresh = false;
  await page.route(/\/assets\/GeographySection-[^/]+\.js$/, (route) => {
    if (route.request().resourceType() === 'fetch') fresh = true;
    return fresh ? route.fallback() : route.abort('connectionreset');
  });
  let loads = 0;
  page.on('load', () => (loads += 1));
  await page.goto('dashboard/demo');
  await page.getByRole('tab', { name: 'Geography' }).click();
  await expect(page.getByRole('table', { name: 'Requests by location' })).toBeVisible({ timeout: 15_000 });
  await expect(page.getByText('Something went wrong')).toHaveCount(0);
  expect(loads).toBe(2);
});

test('a part that never arrives says so, after one reload and no more', async ({ page }) => {
  await signedIn(page);
  await serveRuntimeConfig(page, { showDemoPage: true });
  let down = true;
  await page.route(/\/assets\/GeographySection-[^/]+\.js$/, (route) => (down ? route.abort('connectionreset') : route.fallback()));
  let loads = 0;
  page.on('load', () => (loads += 1));
  await page.goto('dashboard/demo');
  await page.getByRole('tab', { name: 'Geography' }).click();
  await expect(page.getByText('A part of this page could not be downloaded.')).toBeVisible({ timeout: 15_000 });
  await page.waitForTimeout(1500);
  expect(loads).toBe(2);
  // Once the network is back, "Try again" is enough.
  down = false;
  await page.getByRole('button', { name: 'Try again' }).click();
  await expect(page.getByRole('table', { name: 'Requests by location' })).toBeVisible({ timeout: 15_000 });
});

test('a flag sits beside each country, and none beside an unknown place', async ({ page }) => {
  await signedIn(page);
  await serveRuntimeConfig(page, { showDemoPage: true });
  await page.goto('dashboard/demo');
  await page.getByRole('tab', { name: 'Geography' }).click();
  const table = page.getByRole('table', { name: 'Requests by location' });
  await expect(table.getByRole('row', { name: /United States/ }).locator('img')).toBeVisible();
  await expect(table.getByRole('row', { name: /Unknown location/ }).locator('img')).toHaveCount(0);
});

test('an agent’s name and labels stay inside their column at every width', async ({ page }) => {
  const agent = {
    id: 'agt_synthetic_1', name: 'Synthetic edge proxy agent', url: 'http://synthetic-agent.example.test:5000', enabled: true,
    source: 'environment', description: null, tokenSet: true, status: 'online', lastCheckedAt: T0, createdAt: T0, updatedAt: T0,
  };
  await signedIn(page, [
    { method: 'GET', path: '/api/v1/agents', body: { items: [agent, { ...agent, id: 'agt_synthetic_2', name: 'x'.repeat(80) }], nextCursor: null } },
    { method: 'GET', path: '/api/v1/me/agent-selection', body: { agentIds: [agent.id], updatedAt: T0 } },
  ]);
  await page.goto('settings/agents');
  const table = page.getByRole('table', { name: 'Agents' });
  await expect(table.getByText('Selected', { exact: true })).toBeVisible();
  for (const width of [390, 768, 1024, 1280, 1440]) {
    await page.setViewportSize({ width, height: 900 });
    const spill = await table.locator('tbody tr').evaluateAll((rows) =>
      rows.map((row) => {
        const cell = row.querySelector('td')!.getBoundingClientRect();
        return Math.max(...[...row.querySelectorAll('td:first-child *')].map((part) => part.getBoundingClientRect().right)) - cell.right;
      }),
    );
    for (const past of spill) expect(past, `at ${width} px`).toBeLessThanOrEqual(0);
  }
});
