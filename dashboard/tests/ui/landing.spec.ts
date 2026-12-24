// skipIntroPage from the runtime config (#170): with it on, the landing page
// sends the user on in one redirect, to the dashboard when signed in and to
// sign-in (returning to the dashboard) when not, under either base path and
// after a hard reload, with no loop. With it off, the landing page stays.
import { expect, test } from '@playwright/test';
import { mockApi } from './support/api-mocks';
import { appPath, serveRuntimeConfig, trackPaths } from './support/runtime-config';

const signedOut = [
  {
    method: 'GET',
    path: '/api/v1/sessions/current',
    status: 401,
    body: { error: 'unauthorized', message: 'Sign in first.', requestId: 'synthetic-request-0003' },
  },
];

test.describe('skip intro on', () => {
  test('signed in: lands on the dashboard once, after a hard reload too', async ({ page, baseURL }) => {
    await mockApi(page);
    await serveRuntimeConfig(page, { skipIntroPage: true });
    for (let visit = 0; visit < 2; visit += 1) {
      const paths = trackPaths(page, baseURL!);
      await page.goto('');
      await expect(page.getByRole('heading', { name: 'Dashboard', exact: true })).toBeVisible();
      expect(appPath(page.url(), baseURL!)).toBe('dashboard');
      expect(paths()).toEqual(['', 'dashboard']);
      page.removeAllListeners('framenavigated');
    }
    await page.reload();
    await expect(page.getByRole('heading', { name: 'Dashboard', exact: true })).toBeVisible();
  });

  test('signed out: goes straight to sign-in, which returns to the dashboard', async ({ page, baseURL }) => {
    await mockApi(page, signedOut);
    await serveRuntimeConfig(page, { skipIntroPage: true });
    const paths = trackPaths(page, baseURL!);
    await page.goto('');
    await expect(page.getByRole('heading', { name: 'Sign in' })).toBeVisible();
    expect(appPath(page.url(), baseURL!)).toBe('sign-in');
    expect(new URL(page.url()).searchParams.get('next')).toBe('/dashboard');
    expect(paths()).toEqual(['', 'sign-in']);
    await page.reload();
    await expect(page.getByRole('heading', { name: 'Sign in' })).toBeVisible();
  });
});

test.describe('skip intro off', () => {
  for (const session of ['signed in', 'signed out'] as const) {
    test(`${session}: the landing page stays, after a hard reload too`, async ({ page, baseURL }) => {
      await mockApi(page, session === 'signed out' ? signedOut : []);
      await serveRuntimeConfig(page, { skipIntroPage: false });
      const paths = trackPaths(page, baseURL!);
      await page.goto('');
      await expect(page.getByRole('heading', { name: 'Traefik Log Dashboard', exact: true })).toBeVisible();
      await page.reload();
      await expect(page.getByRole('heading', { name: 'Traefik Log Dashboard', exact: true })).toBeVisible();
      expect(appPath(page.url(), baseURL!)).toBe('');
      expect(paths()).toEqual(['']);
    });
  }
});
