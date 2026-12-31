// Sign-in, first-admin setup and the account page, against synthetic
// accounts answered by the mocks.
import { expect, test } from '@playwright/test';
import { mockApi } from './support/api-mocks';
import { PASSWORD, mockSessions, sessionBody, signIn, viewerA, type FakeServer } from './support/auth';

test.describe('sign-in', () => {
  test('a deep link while signed out goes to sign-in and back, with no loop', async ({ page, baseURL }) => {
    const server: FakeServer = { signedIn: null };
    await mockSessions(page, server);
    await page.goto('settings/filters');
    await expect(page.getByRole('heading', { name: 'Sign in', exact: true })).toBeVisible();
    expect(new URL(page.url()).searchParams.get('next')).toBe('/settings/filters');

    await signIn(page, viewerA.username);
    await expect(page.getByRole('heading', { name: 'Log filters and settings' })).toBeVisible();
    expect(page.url()).toBe(new URL('settings/filters', baseURL).toString());

    // Signed in, the sign-in page sends the user on instead of showing itself.
    await page.goto('sign-in?next=/settings');
    await expect(page.getByRole('heading', { name: 'Settings', exact: true })).toBeVisible();
  });

  test('a wrong password and an unknown user get the same answer', async ({ page }) => {
    await mockSessions(page, { signedIn: null });
    await page.goto('sign-in');
    await signIn(page, viewerA.username, 'synthetic-wrong-password');
    const message = page.getByText('That username and password don’t match an account.');
    await expect(message).toBeVisible();
    await signIn(page, 'synthetic-nobody', PASSWORD);
    await expect(message).toBeVisible();
  });

  test('an account with an authenticator asks for its code', async ({ page }) => {
    const server: FakeServer = { signedIn: null };
    await mockSessions(page, server, [
      {
        method: 'POST',
        path: '/api/v1/sessions',
        status: 202,
        body: { secondFactor: 'required', methods: ['totp', 'recoveryCode'], expiresAt: '2026-01-02T03:09:05.678Z' },
      },
      {
        method: 'POST',
        path: '/api/v1/sessions/second-factor',
        respond: (request) => {
          const body = request.postDataJSON() as { totpCode?: string };
          if (body.totpCode !== '123456') {
            return { status: 401, body: { error: 'second_factor_invalid', message: 'Wrong code.', requestId: 'r' } };
          }
          server.signedIn = viewerA;
          return { status: 201, body: sessionBody(viewerA) };
        },
      },
    ]);
    await page.goto('sign-in?next=/settings');
    await signIn(page, viewerA.username);
    await expect(page.getByRole('heading', { name: 'Enter your code' })).toBeVisible();
    await page.getByLabel('Authenticator code').fill('000000');
    await page.getByRole('button', { name: 'Verify' }).click();
    await expect(page.getByText('That code didn’t work.', { exact: false })).toBeVisible();
    await page.getByLabel('Authenticator code').fill('123456');
    await page.getByRole('button', { name: 'Verify' }).click();
    await expect(page.getByRole('heading', { name: 'Settings', exact: true })).toBeVisible();
  });

  test('single sign-on is offered when the server has a provider', async ({ page }) => {
    await mockSessions(page, { signedIn: null }, [
      { method: 'GET', path: '/api/v1/auth/methods', body: { local: true, oidc: { enabled: true, available: true } } },
    ]);
    await page.goto('sign-in?next=/settings');
    const link = page.getByRole('link', { name: 'Sign in with single sign-on' });
    await expect(link).toBeVisible();
    const href = new URL((await link.getAttribute('href'))!, page.url());
    expect(href.pathname).toMatch(/\/api\/v1\/auth\/oidc\/start$/);
    expect(href.searchParams.get('returnTo')).toMatch(/\/sign-in\?next=%2Fsettings$/);
  });

  test('every control on the sign-in page is reachable by keyboard', async ({ page }) => {
    await mockSessions(page, { signedIn: null });
    await page.goto('sign-in');
    await expect(page.getByLabel('Username')).toBeFocused();
    await page.keyboard.type(viewerA.username);
    await page.keyboard.press('Tab');
    await expect(page.getByLabel('Password')).toBeFocused();
    await page.keyboard.type(PASSWORD);
    await page.keyboard.press('Enter');
    await expect(page.getByRole('heading', { name: 'Dashboard', exact: true })).toBeVisible();
  });
});

test.describe('setup', () => {
  test('refuses a missing or wrong setup token', async ({ page }) => {
    await mockApi(page, [
      {
        method: 'POST',
        path: '/api/v1/setup',
        status: 401,
        body: { error: 'unauthorized', message: 'The setup token is wrong.', requestId: 'synthetic-request-0004' },
      },
    ]);
    await page.goto('setup');
    await page.getByLabel('Password', { exact: true }).fill(PASSWORD);
    await page.getByLabel('Confirm password').fill(PASSWORD);
    await page.getByRole('button', { name: 'Create administrator' }).click();
    await expect(page.getByText('Enter the setup token.')).toBeVisible();

    await page.getByLabel('Setup token').fill('synthetic-wrong-token');
    await page.getByRole('button', { name: 'Create administrator' }).click();
    await expect(page.getByText('That setup token is wrong.', { exact: false })).toBeVisible();
  });

  test('a setup that succeeds goes to sign-in, never straight in', async ({ page }) => {
    await mockApi(page, [
      {
        method: 'POST',
        path: '/api/v1/setup',
        status: 201,
        body: { userId: 'usr_synthetic_admin', username: 'admin', role: 'admin' },
      },
      {
        method: 'GET',
        path: '/api/v1/sessions/current',
        status: 401,
        body: { error: 'unauthorized', message: 'Sign in first.', requestId: 'r' },
      },
    ]);
    await page.goto('setup');
    await page.getByLabel('Setup token').fill('synthetic-setup-token');
    await page.getByLabel('Password', { exact: true }).fill(PASSWORD);
    await page.getByLabel('Confirm password').fill(PASSWORD);
    await page.getByRole('button', { name: 'Create administrator' }).click();
    await expect(page.getByRole('heading', { name: 'Sign in', exact: true })).toBeVisible();
  });
});

test.describe('account', () => {
  test('a new API token is shown once and never again', async ({ page }) => {
    await mockSessions(page, { signedIn: viewerA });
    await page.goto('settings/account');
    await page.getByRole('button', { name: 'Create token' }).click();
    await page.getByRole('textbox', { name: 'Name' }).fill('synthetic-backup-script');
    await page.getByRole('checkbox', { name: 'logs:read' }).click();
    await page.getByRole('dialog').getByRole('button', { name: 'Create token' }).click();
    const secret = page.getByTestId('new-token');
    await expect(secret).toHaveText(/^tld_/);
    const value = await secret.textContent();
    await page.getByRole('button', { name: 'Done' }).click();
    await expect(page.getByText(value!)).toHaveCount(0);
    await page.reload();
    await expect(page.getByRole('heading', { name: 'API tokens' })).toBeVisible();
    await expect(page.getByText(value!)).toHaveCount(0);
  });

  test('revoking a device session asks first', async ({ page }) => {
    const phone = {
      ...sessionBody(viewerA),
      id: 'ses_synthetic_phone',
      current: false,
      kind: 'device',
      deviceLabel: 'Synthetic phone',
      user: undefined,
    };
    const api = await mockSessions(page, { signedIn: viewerA }, [
      { method: 'GET', path: '/api/v1/sessions', body: { items: [sessionBody(viewerA), phone] } },
      { method: 'DELETE', path: '/api/v1/sessions/ses_synthetic_phone', status: 204 },
    ]);
    await page.goto('settings/account');
    const signOut = page.getByRole('table', { name: 'Your sessions' }).getByRole('button', { name: 'Sign out' }).first();
    await signOut.click();
    await expect(page.getByRole('alertdialog')).toBeVisible();
    await page.getByRole('button', { name: 'Sign out device' }).click();
    await expect(page.getByRole('alertdialog')).toHaveCount(0);
    expect(api.calls.some((call) => /^DELETE \/api\/v1\/sessions\/(?!current)/.test(call))).toBe(true);
  });
});
