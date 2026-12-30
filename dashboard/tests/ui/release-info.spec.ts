// Release information in Settings (T23.3, #227), against the production build
// on 127.0.0.1 with mocked API routes:
//   (a) an administrator reads the versions, presses refresh and then sees
//       the cooldown; the page makes no request but the two release calls
//       of its own, and none leaves the machine
//   (b) someone without settings:read gets no card and no release request
// With TLD_CAPTURE_BASELINE=1 it also saves light and dark screenshots of the
// card with synthetic data to test-results/baseline/ for the README (T24.2).
// Times are set from the clock at run time, so the cooldown is real.
import { readFileSync } from 'node:fs';
import path from 'node:path';
import { expect, test, type Request } from '@playwright/test';
import type { components } from '../../src/api/schema';
import { mockSessions, viewerA, type FakeServer } from './support/auth';

type S = components['schemas'];

const admin: S['SessionUser'] = {
  ...viewerA,
  id: 'usr_synthetic_admin',
  username: 'synthetic-admin',
  displayName: 'Synthetic Admin',
  role: 'admin',
  permissions: ['account:read', 'account:write', 'agents:read', 'logs:read', 'metrics:read', 'settings:read', 'settings:write', 'system:read'],
  agentAccess: { all: true, agentIds: [] },
};

const fixture = JSON.parse(
  readFileSync(path.resolve(__dirname, '..', '..', '..', 'api', 'fixtures', 'getReleaseStatus', 'valid.json'), 'utf8'),
) as { response: { body: S['ReleaseStatus'] } };

function status(over: Partial<S['ReleaseStatus']>): S['ReleaseStatus'] {
  const now = Date.now();
  return {
    ...fixture.response.body,
    lastAttempt: new Date(now - 3 * 60_000).toISOString(),
    lastSuccess: new Date(now - 3 * 60_000).toISOString(),
    retryAt: null,
    ...over,
  };
}

test('(a) an administrator reads the versions, refreshes, and sees the cooldown', async ({ page }, info) => {
  const requests: Request[] = [];
  page.on('request', (r) => requests.push(r));
  let refreshes = 0;
  const server: FakeServer = { signedIn: admin };
  const mock = await mockSessions(page, server, [
    { method: 'GET', path: '/api/v1/releases/status', respond: () => ({ status: 200, body: status({}) }) },
    {
      method: 'POST',
      path: '/api/v1/releases/refresh',
      respond: () => {
        refreshes += 1;
        return { status: 200, body: status({ lastSuccess: new Date().toISOString(), retryAt: new Date(Date.now() + 15 * 60_000).toISOString() }) };
      },
    },
  ]);

  await page.goto('settings');
  const card = page.getByRole('region', { name: 'Releases' });
  await expect(card.getByRole('heading', { name: 'Releases' })).toBeVisible();
  const versions = card.getByRole('table', { name: 'Versions' });
  await expect(versions.getByRole('row', { name: /Dashboard/ })).toContainText('v4.0.1');
  await expect(versions.getByRole('row', { name: /Agent edge-02/ })).toContainText('Below minimum safe');
  await expect(card.getByText('Latest Traefik release:')).toBeVisible();
  await expect(card.getByText('TLD_IMAGE_TAG=v4.0.1')).toBeVisible();

  if (process.env.TLD_CAPTURE_BASELINE === '1') {
    for (const theme of ['light', 'dark'] as const) {
      await page.emulateMedia({ colorScheme: theme, reducedMotion: 'reduce' });
      await page.evaluate((t) => localStorage.setItem('tld-theme', t), theme);
      await page.reload();
      await expect(card.getByRole('table', { name: 'Versions' })).toBeVisible();
      await card.screenshot({ path: path.join(info.outputDir, '..', 'baseline', `release-info-${theme}.png`) });
    }
  }

  await card.getByRole('button', { name: 'Check for updates' }).click();
  await expect(card.getByRole('status').first()).toContainText('Checked for updates. v4.0.1 is available.');
  await expect(card.getByRole('button', { name: /^Check again in 1[45] min$/ })).toBeDisabled();
  expect(refreshes).toBe(1);

  // The card only reads the status and asks for one check; nothing is run,
  // downloaded or sent anywhere else.
  const releaseCalls = mock.calls.filter((c) => c.includes('/releases/'));
  expect(new Set(releaseCalls)).toEqual(new Set(['GET /api/v1/releases/status', 'POST /api/v1/releases/refresh']));
  expect(mock.calls.filter((c) => c.startsWith('POST') && !c.endsWith('/releases/refresh'))).toEqual([]);
  const external = requests.map((r) => new URL(r.url())).filter((u) => u.hostname !== '127.0.0.1' && u.hostname !== 'localhost');
  expect(external.map((u) => u.host)).toEqual([]);
});

test('(b) without settings:read there is no card and no release request', async ({ page }) => {
  const server: FakeServer = { signedIn: viewerA };
  const mock = await mockSessions(page, server, [
    { method: 'GET', path: '/api/v1/releases/status', respond: () => ({ status: 403, body: { error: 'forbidden', message: 'You don’t have permission for this.', requestId: 'synthetic-request-0003' } }) },
  ]);
  await page.goto('settings');
  await expect(page.getByRole('heading', { name: 'Agent Management' })).toBeVisible();
  await expect(page.getByRole('heading', { name: 'Releases' })).toHaveCount(0);
  expect(mock.calls.filter((c) => c.includes('/releases/'))).toEqual([]);
});
