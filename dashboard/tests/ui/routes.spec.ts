// Every route of the dashboard opens on its page heading, at the root and
// under a path prefix, from a production build with the API answered from
// the contract fixtures. Signed-in pages use the fixture's session; sign-in
// and setup are checked signed out.
import { expect, test, type Page } from '@playwright/test';
import { mockApi } from './support/api-mocks';

interface RouteCase {
  /** Path relative to the app's base path. */
  path: string;
  heading: string | RegExp;
  signedOut?: boolean;
}

const routes: RouteCase[] = [
  { path: '', heading: 'Traefik Log Dashboard' },
  { path: 'dashboard', heading: 'Dashboard' },
  { path: 'dashboard/demo', heading: 'Demo mode' },
  { path: 'settings', heading: 'Settings' },
  { path: 'settings/agents', heading: 'Agent management' },
  { path: 'settings/alerts', heading: 'Alert configuration' },
  { path: 'settings/filters', heading: 'Log filters and settings' },
  { path: 'settings/account', heading: 'Account' },
  { path: 'sign-in', heading: 'Sign in', signedOut: true },
  { path: 'setup', heading: 'Set up the dashboard', signedOut: true },
];

const invalidRoute: RouteCase = { path: 'synthetic-missing-page', heading: 'Page not found' };

const signedOutOverrides = [
  {
    method: 'GET',
    path: '/api/v1/sessions/current',
    status: 401,
    body: { error: 'unauthorized', message: 'Sign in first.', requestId: 'synthetic-request-0002' },
  },
];

async function expectHeading(page: Page, heading: string | RegExp) {
  await expect(page.getByRole('heading', { name: heading, exact: typeof heading === 'string' })).toBeVisible();
}

test.describe('routes', () => {
  for (const route of routes) {
    test(`/${route.path} shows "${route.heading}" and survives a hard reload`, async ({ page }) => {
      await mockApi(page, route.signedOut ? signedOutOverrides : []);
      await page.goto(route.path);
      await expectHeading(page, route.heading);
      await page.reload();
      await expectHeading(page, route.heading);
    });
  }

  test('an unknown path shows the not-found page with a way home', async ({ page }) => {
    await mockApi(page);
    await page.goto(invalidRoute.path);
    await expectHeading(page, invalidRoute.heading);
    await page.getByRole('link', { name: 'Go to the dashboard' }).click();
    await expectHeading(page, 'Dashboard');
  });

  test('links inside the app keep the base path', async ({ page, baseURL }) => {
    await mockApi(page);
    await page.goto('settings');
    await page.getByRole('link', { name: /Account/ }).first().click();
    await expectHeading(page, 'Account');
    expect(page.url()).toBe(new URL('settings/account', baseURL).toString());
  });
});
