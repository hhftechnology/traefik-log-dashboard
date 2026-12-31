// The system section on the v1 system operation (T17.4): CPU, memory and
// each configured disk path (#99); its own state when monitoring is off on
// the agent (#183), when the caller may not see it and when the agent can't
// be reached; an unknown value reads as unknown, never 0%.
import { expect, test, type Page } from '@playwright/test';
import { mockSessions, viewerA, type FakeServer } from './support/auth';
import type { MockAnswer } from './support/api-mocks';
import { mockLogStream } from './support/log-stream';

const viewer = { ...viewerA, agentAccess: { all: true, agentIds: [] } };
const AGENT = 'agt_system_1';

const agent = {
  id: AGENT,
  name: 'Synthetic System Agent',
  url: 'http://127.0.0.1:9/',
  enabled: true,
  source: 'dashboard',
  description: null,
  tokenSet: false,
  status: 'online',
  lastCheckedAt: '2026-01-02T03:04:05.678Z',
  createdAt: '2026-01-02T03:04:05.678Z',
  updatedAt: '2026-01-02T03:04:05.678Z',
};

const enabled = {
  agentId: AGENT,
  monitoring: 'enabled',
  collectedAt: '2026-01-02T03:04:05.678Z',
  cpu: { usagePercent: 37.5, cores: 8 },
  memory: { totalBytes: null, usedBytes: 1048576 },
  disks: [
    { path: '/', totalBytes: 107374182400, usedBytes: 53687091200 },
    { path: '/var/log', totalBytes: 53687091200, usedBytes: 1073741824 },
  ],
};

const disabled = {
  agentId: AGENT,
  monitoring: 'disabled',
  collectedAt: null,
  cpu: { usagePercent: null, cores: null },
  memory: { totalBytes: null, usedBytes: null },
  disks: [],
};

async function openSystem(page: Page, answer: MockAnswer) {
  const server: FakeServer = { signedIn: viewer };
  await mockSessions(page, server, [
    { method: 'GET', path: '/api/v1/agents', body: { items: [agent], nextCursor: null } },
    { method: 'GET', path: '/api/v1/me/agent-selection', body: { agentIds: [AGENT], updatedAt: '2026-01-02T03:04:05.678Z' } },
    { method: 'GET', path: `/api/v1/agents/${AGENT}/system`, status: answer.status, body: answer.body },
  ]);
  await mockLogStream(page, { totals: { [AGENT]: 0 } });
  await page.goto('dashboard');
  await page.getByRole('tab', { name: 'System' }).click();
}

test('shows CPU, memory and every configured disk path; an unknown value is unknown', async ({ page }) => {
  await openSystem(page, { status: 200, body: enabled });
  await expect(page.getByRole('region', { name: 'System', exact: true }).getByRole('heading', { level: 2 })).toHaveText('System');
  const group = (name: string) => page.getByRole('group', { name, exact: true });
  await expect(group('CPU')).toContainText('Cores8');
  await expect(group('Disk /')).toContainText('Used50 GB');
  await expect(group('Disk /')).toContainText('Total100 GB');
  await expect(group('Disk /var/log')).toContainText('Used1 GB');
  // Memory has no total, so no share can be shown.
  await expect(group('Memory')).toContainText('Unknown: the agent did not report this value.');
  await expect(group('Memory')).not.toContainText('0.0%');
});

test('asks the server for v1 operations only', async ({ page }) => {
  // The v4 server has no other address under /api/, so a v3 one would fail
  // and show its raw error.
  const other: string[] = [];
  page.on('request', (request) => {
    const { pathname } = new URL(request.url());
    if (/\/api\/(?!v1\/)/.test(pathname)) other.push(pathname);
  });
  await openSystem(page, { status: 200, body: enabled });
  await expect(page.getByRole('group', { name: 'CPU', exact: true })).toBeVisible();
  await expect(page.getByText(/API Error/)).toHaveCount(0);
  expect(other).toEqual([]);
});

test('says monitoring is disabled when the agent does not collect host resources', async ({ page }) => {
  await openSystem(page, { status: 200, body: disabled });
  await expect(page.getByText('Monitoring disabled')).toBeVisible();
  await expect(page.getByRole('group', { name: 'CPU', exact: true })).toHaveCount(0);
});

test('says when the caller may not see the agent’s resources', async ({ page }) => {
  await openSystem(page, { status: 403, body: { error: 'forbidden', message: 'Not allowed.', requestId: 'synthetic-request-0200' } });
  await expect(page.getByText('No access')).toBeVisible();
});

test('says when the agent can’t be reached', async ({ page }) => {
  await openSystem(page, {
    status: 502,
    body: { error: 'agent_unreachable', message: 'The agent did not answer.', requestId: 'synthetic-request-0201', details: { agentId: AGENT } },
  });
  await expect(page.getByText('Agent can’t be reached')).toBeVisible();
});
