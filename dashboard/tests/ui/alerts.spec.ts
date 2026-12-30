// Alert settings against the v1 API mocks (T17.6):
//   (a) the server delivers: opening the page and every tab makes no request
//       to a notification channel or the agent's retired notify relay
//   (b) webhook secrets are write-only: editing shows an empty field marked
//       Unchanged, the list never carries a secret, and a replaced URL is
//       sent once and never shown
//   (c) roles: a viewer sees rules read-only; an operator changes rules on
//       its agents but not a rule over every agent; a 403 puts a change back
//   (d) a delivery with one failed destination shows each destination's
//       status and attempts
// Destinations, hosts and tokens are synthetic; no external host is contacted.
import { expect, test, type Page, type Request } from '@playwright/test';
import type { components } from '../../src/api/schema';
import type { ApiMock, MockOverride } from './support/api-mocks';
import { mockSessions, viewerA, type FakeServer } from './support/auth';

type S = components['schemas'];

const T0 = '2026-01-02T03:04:05.678Z';

const admin: S['SessionUser'] = {
  ...viewerA,
  id: 'usr_synthetic_admin',
  username: 'synthetic-admin',
  displayName: 'Synthetic Admin',
  role: 'admin',
  permissions: [
    'account:read',
    'account:write',
    'agents:read',
    'logs:read',
    'metrics:read',
    'alerts:read',
    'alerts:write',
    'notifications:read',
    'notifications:write',
  ],
  agentAccess: { all: true, agentIds: [] },
};

const operator: S['SessionUser'] = {
  ...viewerA,
  id: 'usr_synthetic_operator',
  username: 'synthetic-operator',
  displayName: 'Synthetic Operator',
  role: 'operator',
  permissions: ['account:read', 'account:write', 'agents:read', 'logs:read', 'metrics:read', 'alerts:read', 'alerts:write', 'notifications:read'],
  agentAccess: { all: false, agentIds: ['agt_synthetic_1'] },
};

const viewer: S['SessionUser'] = {
  ...viewerA,
  permissions: [...viewerA.permissions, 'alerts:read'],
};

function agent(id: string, name: string): S['Agent'] {
  return {
    id,
    name,
    url: `http://${id}.example.test:5000`,
    enabled: true,
    source: 'dashboard',
    description: null,
    tokenSet: true,
    status: 'online',
    lastCheckedAt: T0,
    createdAt: T0,
    updatedAt: T0,
  };
}

function rule(id: string, name: string, agentId: string | null): S['AlertRule'] {
  return {
    id,
    name,
    description: '',
    enabled: true,
    agentId,
    destinationIds: ['dst_synthetic_1', 'dst_synthetic_2'],
    triggerType: 'threshold',
    interval: null,
    scheduleTimeUtc: null,
    windowMinutes: 5,
    match: 'any',
    parameters: [{ parameter: 'error_rate', enabled: true, limit: null, threshold: 5 }],
    state: [],
    lastEvaluatedAt: null,
    lastTriggeredAt: null,
    createdAt: T0,
    updatedAt: T0,
  };
}

function destination(id: string, name: string, type: S['Destination']['type']): S['Destination'] {
  return {
    id,
    name,
    type,
    enabled: true,
    target: 'https://hooks.example.test/…/****',
    secretSet: true,
    chatId: null,
    createdAt: T0,
    updatedAt: T0,
  };
}

const partial: S['AlertHistoryEntry'] = {
  id: 'alr_synthetic_1',
  ruleId: 'rul_synthetic_1',
  ruleName: 'Synthetic error rate',
  agentId: 'agt_synthetic_1',
  triggeredAt: T0,
  message: 'error_rate 12.5% > 5%',
  deliveryStatus: 'pending',
  triggerType: 'threshold',
  windowStart: '2026-01-02T02:59:00.000Z',
  windowEnd: '2026-01-02T03:04:00.000Z',
  complete: true,
  deliveries: [
    {
      id: 'dlv_synthetic_1',
      destinationId: 'dst_synthetic_1',
      destinationName: 'Synthetic chat room',
      destinationType: 'discord',
      target: 'https://hooks.example.test/…/****',
      status: 'delivered',
      attempts: 1,
      lastErrorClass: null,
      updatedAt: T0,
    },
    {
      id: 'dlv_synthetic_2',
      destinationId: 'dst_synthetic_2',
      destinationName: 'Synthetic pager',
      destinationType: 'webhook',
      target: 'https://pager.example.test/…/****',
      status: 'retrying',
      attempts: 3,
      lastErrorClass: '5xx',
      updatedAt: T0,
    },
  ],
};

const stats: S['AlertHistoryStats'] = {
  interval: { from: T0, to: T0, complete: true },
  total: 1,
  delivered: 0,
  failed: 0,
  pending: 1,
  skipped: 0,
  uncertain: 0,
  last24h: 1,
  deliveries: { total: 2, delivered: 1, failed: 0, uncertain: 0, pending: 1, cancelled: 0 },
};

const forbidden = { error: 'forbidden', message: 'You don’t have permission for this.', requestId: 'synthetic-request-0020' };

interface World {
  rules: S['AlertRule'][];
  destinations: S['Destination'][];
}

async function setup(page: Page, user: S['SessionUser'], world: World, extra: MockOverride[] = []): Promise<ApiMock> {
  const server: FakeServer = { signedIn: user };
  return mockSessions(page, server, [
    {
      method: 'GET',
      path: '/api/v1/agents',
      body: { items: [agent('agt_synthetic_1', 'Synthetic edge'), agent('agt_synthetic_2', 'Synthetic core')], nextCursor: null },
    },
    { method: 'GET', path: '/api/v1/settings/client', body: { agentsManagedByEnvironment: false } },
    { method: 'GET', path: '/api/v1/me/agent-selection', body: { agentIds: [], updatedAt: null } },
    { method: 'PUT', path: '/api/v1/me/agent-selection', body: { agentIds: [], updatedAt: T0 } },
    { method: 'GET', path: '/api/v1/alerts/rules', respond: () => ({ status: 200, body: { items: world.rules, nextCursor: null } }) },
    {
      method: 'GET',
      path: '/api/v1/notifications/destinations',
      respond: () => ({ status: 200, body: { items: world.destinations, nextCursor: null } }),
    },
    { method: 'GET', path: '/api/v1/alerts/history', body: { items: [partial], nextCursor: null } },
    { method: 'GET', path: '/api/v1/alerts/history/stats', body: stats },
    ...extra,
  ]);
}

function standardWorld(): World {
  return {
    rules: [rule('rul_synthetic_1', 'Synthetic error rate', 'agt_synthetic_1'), rule('rul_synthetic_2', 'Synthetic fleet report', null)],
    destinations: [destination('dst_synthetic_1', 'Synthetic chat room', 'discord'), destination('dst_synthetic_2', 'Synthetic pager', 'webhook')],
  };
}

test('(a) the page and its tabs never reach a notification channel', async ({ page }) => {
  const requests: Request[] = [];
  page.on('request', (r) => requests.push(r));
  const mock = await setup(page, admin, standardWorld());
  await page.goto('settings/alerts');
  await expect(page.getByRole('table', { name: 'Alert rules' }).getByText('Synthetic error rate')).toBeVisible();
  await page.getByRole('tab', { name: /Destinations/ }).click();
  await expect(page.getByRole('table', { name: 'Notification destinations' }).getByText('Synthetic pager')).toBeVisible();
  await page.getByRole('tab', { name: 'History' }).click();
  await expect(page.getByRole('table', { name: 'Alert history' }).getByText('Synthetic error rate')).toBeVisible();

  const external = requests.map((r) => new URL(r.url())).filter((u) => u.hostname !== '127.0.0.1' && u.hostname !== 'localhost');
  expect(external.map((u) => u.host)).toEqual([]);
  expect(mock.calls.filter((c) => c.includes('/notify') || c.includes('/api/dashboard/alerts'))).toEqual([]);
  expect(mock.calls.filter((c) => c.startsWith('POST'))).toEqual([]);
});

test('(b) a webhook URL is write-only: never listed, never shown, sent once when replaced', async ({ page }) => {
  const world = standardWorld();
  const secret = 'https://hooks.example.test/synthetic-replacement-path-0001';
  let patched: unknown = null;
  const responses: string[] = [];
  page.on('response', async (r) => {
    if (r.url().includes('/notifications/destinations')) responses.push(await r.text().catch(() => ''));
  });
  await setup(page, admin, world, [
    {
      method: 'PATCH',
      path: '/api/v1/notifications/destinations/dst_synthetic_2',
      respond: (request) => {
        patched = request.postDataJSON();
        return { status: 200, body: world.destinations[1] };
      },
    },
  ]);
  await page.goto('settings/alerts');
  await page.getByRole('tab', { name: /Destinations/ }).click();
  await page.getByRole('button', { name: 'Edit Synthetic pager' }).click();

  const dialog = page.getByRole('dialog', { name: 'Edit “Synthetic pager”' });
  const field = dialog.getByLabel('Replace webhook URL');
  await expect(field).toHaveValue('');
  await expect(field).toHaveAttribute('placeholder', 'Unchanged');
  await expect(field).toHaveAttribute('type', 'password');

  await field.fill(secret);
  await dialog.getByRole('button', { name: 'Save changes' }).click();
  await expect(dialog).toBeHidden();
  expect(patched).toEqual({ webhookUrl: secret });

  await page.getByRole('button', { name: 'Edit Synthetic pager' }).click();
  await expect(page.getByRole('dialog').getByLabel('Replace webhook URL')).toHaveValue('');
  expect(await page.content()).not.toContain('synthetic-replacement-path');
  expect(responses.length).toBeGreaterThan(0);
  for (const body of responses) {
    expect(body).not.toMatch(/webhookUrl|botToken|synthetic-replacement-path/);
  }
});

test('(c) a viewer sees rules and history read-only, with no destinations', async ({ page }) => {
  const mock = await setup(page, viewer, standardWorld());
  await page.goto('settings/alerts');
  await expect(page.getByRole('table', { name: 'Alert rules' }).getByText('Synthetic error rate')).toBeVisible();
  await expect(page.getByText('You can view alert rules.')).toBeVisible();
  await expect(page.getByRole('button', { name: 'Add a rule' })).toHaveCount(0);
  await expect(page.getByRole('button', { name: /^Edit / })).toHaveCount(0);
  await expect(page.getByRole('tab', { name: /Destinations/ })).toHaveCount(0);
  expect(mock.calls).not.toContain('GET /api/v1/notifications/destinations');
});

test('(c) an operator changes its own agent’s rules, not a rule over every agent, and a refusal is put back', async ({ page }) => {
  await setup(page, operator, standardWorld(), [{ method: 'PATCH', path: '/api/v1/alerts/rules/rul_synthetic_1', status: 403, body: forbidden }]);
  await page.goto('settings/alerts');
  const table = page.getByRole('table', { name: 'Alert rules' });
  await expect(table.getByRole('button', { name: 'Edit Synthetic error rate' })).toBeVisible();
  await expect(table.getByRole('button', { name: 'Edit Synthetic fleet report' })).toHaveCount(0);
  await expect(table.getByText('Needs access to every agent')).toBeVisible();

  await page.getByRole('tab', { name: /Destinations/ }).click();
  await expect(page.getByText('You can view destinations.')).toBeVisible();
  await expect(page.getByRole('button', { name: 'Add a destination' })).toHaveCount(0);
  await page.getByRole('tab', { name: /Rules/ }).click();

  await table.getByRole('button', { name: 'Turn off Synthetic error rate' }).click();
  await expect(page.getByText('Couldn’t change “Synthetic error rate”')).toBeVisible();
  await expect(table.getByRole('button', { name: 'Turn off Synthetic error rate' })).toBeVisible();
});

test('(c) a 403 on the rules list says the user lacks the permission', async ({ page }) => {
  await setup(page, admin, standardWorld(), [{ method: 'GET', path: '/api/v1/alerts/rules', status: 403, body: forbidden }]);
  await page.goto('settings/alerts');
  await expect(page.getByText('You don’t have permission to see alerts.')).toBeVisible();
});

test('(d) one failed destination shows as retrying beside the one that got it', async ({ page }) => {
  await setup(page, admin, standardWorld());
  await page.goto('settings/alerts');
  await page.getByRole('tab', { name: 'History' }).click();
  const deliveries = page.getByRole('table', { name: 'Alert history' }).getByRole('list', { name: 'Deliveries' });
  const delivered = deliveries.getByRole('listitem').filter({ hasText: 'Synthetic chat room' });
  const retrying = deliveries.getByRole('listitem').filter({ hasText: 'Synthetic pager' });
  await expect(delivered.getByText('Delivered', { exact: true })).toBeVisible();
  await expect(delivered.getByText(/^1 attempt/)).toBeVisible();
  await expect(retrying.getByText('Retrying', { exact: true })).toBeVisible();
  await expect(retrying.getByText(/3 attempts · last error: destination server error \(5xx\)/)).toBeVisible();
  await expect(page.getByText('2 deliveries: 1 delivered, 0 failed, 1 waiting or retrying, 0 uncertain, 0 cancelled.')).toBeVisible();
});
