// Every route of the dashboard opens on its page heading, at the root and
// under a path prefix, from a production build with the API answered from
// the contract fixtures.
//
// KNOWN_GAPS lists what the current (pre-v4) UI does not do yet. Those tests
// run and are expected to fail; when the owning change fixes one, Playwright
// reports it as an unexpected pass and the entry has to be removed.
import { expect, test, type Page } from '@playwright/test';
import { mockApi } from './support/api-mocks';

interface RouteCase {
  /** Path relative to the app's base path. */
  path: string;
  heading: string | RegExp;
}

const routes: RouteCase[] = [
  { path: '', heading: 'Traefik Log Dashboard' },
  { path: 'dashboard', heading: 'Dashboard' },
  { path: 'dashboard/demo', heading: 'Demo Mode' },
  { path: 'settings', heading: 'Settings' },
  { path: 'settings/agents', heading: 'Agent Management' },
  { path: 'settings/alerts', heading: 'Alert Configuration' },
  { path: 'settings/filters', heading: 'Log Filters & Settings' },
];

const invalidRoute: RouteCase = { path: 'synthetic-missing-page', heading: 'Page Not Found' };
const reloadRoute = routes.find((r) => r.path === 'settings/agents')!;

// "<project> <path>" -> why it fails today and which change fixes it.
const NO_HEADING = 'T17.1: the page shows its title only in the breadcrumb, with no heading';
const NO_BASEPATH = 'T17.1: the router ignores the base path, so every route under /tld/ is not found';
const KNOWN_GAPS: Record<string, string> = {
  'root dashboard': NO_HEADING,
  'root dashboard/demo': NO_HEADING,
  ...Object.fromEntries(routes.map((r) => [`subpath ${r.path}`, NO_BASEPATH])),
  'subpath reload settings/agents': NO_BASEPATH,
};

function expectGap(project: string, name: string) {
  const reason = KNOWN_GAPS[`${project} ${name}`];
  test.fail(reason !== undefined, reason);
}

async function expectHeading(page: Page, heading: string | RegExp) {
  await expect(page.getByRole('heading', { name: heading, exact: typeof heading === 'string' })).toBeVisible();
}

test.describe('routes', () => {
  test.beforeEach(async ({ page }) => {
    await mockApi(page);
  });

  for (const route of routes) {
    test(`/${route.path} shows "${route.heading}"`, async ({ page }, info) => {
      expectGap(info.project.name, route.path);
      await page.goto(route.path);
      await expectHeading(page, route.heading);
    });
  }

  test('an unknown path shows the not-found page', async ({ page }, info) => {
    expectGap(info.project.name, invalidRoute.path);
    await page.goto(invalidRoute.path);
    await expectHeading(page, invalidRoute.heading);
  });

  test(`a hard reload of /${reloadRoute.path} shows the same page`, async ({ page }, info) => {
    expectGap(info.project.name, `reload ${reloadRoute.path}`);
    await page.goto(reloadRoute.path);
    await expectHeading(page, reloadRoute.heading);
    await page.reload();
    await expectHeading(page, reloadRoute.heading);
  });
});
