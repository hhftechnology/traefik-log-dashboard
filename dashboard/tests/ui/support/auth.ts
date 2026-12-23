// Synthetic accounts for the sign-in, account and shell tests. A test holds
// who is signed in and the mocks answer from that, as the server would from
// its cookie.
import type { Page } from '@playwright/test';
import type { components } from '../../../src/api/schema';
import { mockApi, type MockOverride, type MockTarget } from './api-mocks';

type SessionUser = components['schemas']['SessionUser'];

export const viewerA: SessionUser = {
  id: 'usr_synthetic_a',
  username: 'synthetic-a',
  displayName: 'Synthetic A',
  role: 'viewer',
  permissions: ['account:read', 'account:write', 'agents:read', 'logs:read', 'metrics:read'],
  agentAccess: { all: false, agentIds: ['agt_synthetic_1'] },
};

export const viewerB: SessionUser = {
  ...viewerA,
  id: 'usr_synthetic_b',
  username: 'synthetic-b',
  displayName: 'Synthetic B',
  agentAccess: { all: false, agentIds: ['agt_synthetic_2'] },
};

export const PASSWORD = 'synthetic-password-0001';

export function sessionBody(user: SessionUser) {
  return {
    id: `ses_${user.id}`,
    current: true,
    createdAt: '2026-01-02T03:04:05.678Z',
    lastSeenAt: '2026-01-02T03:04:05.678Z',
    expiresAt: '2026-01-03T03:04:05.678Z',
    userAgent: 'ExampleBrowser/1.0',
    kind: 'web',
    user,
  };
}

const unauthorized = {
  status: 401,
  body: { error: 'unauthorized', message: 'Sign in first.', requestId: 'synthetic-request-0002' },
};

export interface FakeServer {
  signedIn: SessionUser | null;
}

/**
 * Answers the session calls from `server.signedIn`, plus anything in extra.
 * Sign-in accepts PASSWORD for viewerA and viewerB; any other password gets
 * the same 401 for a known and an unknown user.
 */
export async function mockSessions(target: MockTarget, server: FakeServer, extra: MockOverride[] = []) {
  const users = [viewerA, viewerB];
  return mockApi(target, [
    {
      method: 'GET',
      path: '/api/v1/sessions/current',
      respond: () => (server.signedIn ? { status: 200, body: sessionBody(server.signedIn) } : unauthorized),
    },
    {
      method: 'POST',
      path: '/api/v1/sessions',
      respond: (request) => {
        const body = request.postDataJSON() as { username: string; password: string };
        const user = users.find((u) => u.username === body.username);
        if (!user || body.password !== PASSWORD) return unauthorized;
        server.signedIn = user;
        return { status: 201, body: sessionBody(user) };
      },
    },
    {
      method: 'DELETE',
      path: '/api/v1/sessions/current',
      respond: () => {
        const was = server.signedIn;
        server.signedIn = null;
        return was ? { status: 204 } : unauthorized;
      },
    },
    { method: 'GET', path: '/api/v1/auth/methods', body: { local: true, oidc: { enabled: false, available: false } } },
    ...extra,
  ]);
}

export async function signIn(page: Page, username: string, password = PASSWORD) {
  await page.getByLabel('Username').fill(username);
  await page.getByLabel('Password').fill(password);
  await page.getByRole('button', { name: 'Sign in', exact: true }).click();
}
