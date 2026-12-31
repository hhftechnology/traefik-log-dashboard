// Agent settings against the v1 API mocks:
//   #222  no agents means an empty list, never a default agent, and an
//         environment agent leaves the list once the server stops listing it
//   env   environment agents can't be edited or deleted, with the reason shown,
//         and a server refusal (403) puts the agent back and says why
//   #230  an agent whose host does not resolve names the host and the setting
//   #209  the 5-minute refresh stays on after a reload and refreshes on time
//   files the export has no token, and an import changes nothing until confirmed
import { readFile } from 'node:fs/promises';
import { expect, test, type Page } from '@playwright/test';
import type { components } from '../../src/api/schema';
import type { ApiMock } from './support/api-mocks';
import { mockSessions, viewerA, type FakeServer } from './support/auth';

type ApiAgent = components['schemas']['Agent'];
type SessionUser = components['schemas']['SessionUser'];

const T0 = '2026-01-02T03:04:05.678Z';

const admin: SessionUser = {
  ...viewerA,
  id: 'usr_synthetic_admin',
  username: 'synthetic-admin',
  displayName: 'Synthetic Admin',
  role: 'admin',
  permissions: ['account:read', 'account:write', 'agents:read', 'agents:write', 'logs:read', 'metrics:read'],
  agentAccess: { all: true, agentIds: [] },
};

function agent(id: string, over: Partial<ApiAgent> = {}): ApiAgent {
  return {
    id,
    name: `Synthetic ${id}`,
    url: `http://${id}.example.test:5000`,
    enabled: true,
    source: 'dashboard',
    description: null,
    tokenSet: true,
    status: 'online',
    lastCheckedAt: T0,
    createdAt: T0,
    updatedAt: T0,
    ...over,
  };
}

const forbidden = { error: 'forbidden', message: 'You don’t have permission for this.', requestId: 'synthetic-request-0010' };

interface World {
  agents: ApiAgent[];
  envOnly?: boolean;
}

async function setup(page: Page, world: World, extra: Parameters<typeof mockSessions>[2] = []): Promise<ApiMock> {
  const server: FakeServer = { signedIn: admin };
  return mockSessions(page, server, [
    { method: 'GET', path: '/api/v1/agents', respond: () => ({ status: 200, body: { items: world.agents, nextCursor: null } }) },
    {
      method: 'GET',
      path: '/api/v1/settings/client',
      respond: () => ({ status: 200, body: { agentsManagedByEnvironment: world.envOnly === true } }),
    },
    { method: 'GET', path: '/api/v1/me/agent-selection', body: { agentIds: [], updatedAt: null } },
    { method: 'PUT', path: '/api/v1/me/agent-selection', body: { agentIds: [], updatedAt: T0 } },
    ...(extra ?? []),
  ]);
}

const listCalls = (mock: ApiMock) => mock.calls.filter((c) => c === 'GET /api/v1/agents').length;

test('#222 no agents shows the first-agent state and no default agent', async ({ page }) => {
  const world: World = { agents: [] };
  await setup(page, world);
  await page.goto('settings/agents');
  await expect(page.getByRole('heading', { name: 'Connect your first agent' })).toBeVisible();
  await expect(page.getByRole('tab', { name: 'Agents (0)' })).toBeVisible();
  await expect(page.getByText('Default Agent')).toHaveCount(0);
});

test('#222 an environment agent leaves the list once its configuration is gone', async ({ page }) => {
  const world: World = { agents: [agent('agent-env-1', { source: 'environment', name: 'Synthetic env agent' })] };
  await setup(page, world);
  await page.goto('settings/agents');
  await expect(page.getByRole('table', { name: 'Agents' }).getByText('Synthetic env agent')).toBeVisible();

  // The dashboard restarts without that agent's environment variables.
  world.agents = [];
  await page.reload();
  await expect(page.getByRole('heading', { name: 'Connect your first agent' })).toBeVisible();
  await expect(page.getByText('Synthetic env agent')).toHaveCount(0);
});

test('environment agents are locked with the reason, and a refused delete is put back', async ({ page }) => {
  const world: World = {
    agents: [
      agent('agent-env-1', { source: 'environment', name: 'Synthetic env agent' }),
      agent('agt_synthetic_2', { name: 'Synthetic user agent' }),
    ],
  };
  await setup(page, world, [{ method: 'DELETE', path: '/api/v1/agents/agt_synthetic_2', status: 403, body: forbidden }]);
  await page.goto('settings/agents');

  await expect(page.getByRole('button', { name: 'Edit Synthetic env agent' })).toBeDisabled();
  await expect(page.getByRole('button', { name: 'Delete Synthetic env agent' })).toBeDisabled();
  await expect(page.getByText('Managed by environment').first()).toBeVisible();

  await page.getByRole('button', { name: 'Delete Synthetic user agent' }).click();
  await page.getByRole('alertdialog').getByRole('button', { name: 'Delete agent' }).click();
  await expect(page.getByText('Couldn’t delete “Synthetic user agent”')).toBeVisible();
  await expect(page.getByRole('table', { name: 'Agents' }).getByText('Synthetic user agent')).toBeVisible();
});

test('#230 an unresolved host is named with the setting to check', async ({ page }) => {
  const world: World = {
    agents: [agent('agt_synthetic_3', { name: 'Synthetic renamed', url: 'http://traefik-agent:5000', status: 'offline' })],
  };
  await setup(page, world, [
    {
      method: 'GET',
      path: '/api/v1/agents/agt_synthetic_3/health',
      body: {
        agentId: 'agt_synthetic_3',
        status: 'offline',
        checkedAt: T0,
        latencyMs: null,
        version: null,
        error: 'agent_unresolvable',
        message: 'the agent host "traefik-agent" does not resolve',
      },
    },
  ]);
  await page.goto('settings/agents');
  await page.getByRole('tab', { name: 'Health' }).click();
  await expect(page.getByText('Unresolved host', { exact: true })).toBeVisible();
  await expect(page.getByText('The host “traefik-agent” does not resolve. Check the agent URL', { exact: false })).toBeVisible();
});

test('#209 the 5-minute refresh stays on after a reload and refreshes on time', async ({ page }) => {
  await page.clock.install({ time: new Date(T0) });
  const world: World = { agents: [agent('agt_synthetic_1')] };
  const mock = await setup(page, world);
  await page.goto('settings/agents');
  await page.getByRole('tab', { name: 'Health' }).click();
  const box = () => page.getByRole('checkbox', { name: 'Refresh every 5 minutes' });
  await box().click();
  await expect(box()).toBeChecked();

  await page.reload();
  await page.getByRole('tab', { name: 'Health' }).click();
  await expect(box()).toBeChecked();
  await page.waitForLoadState('networkidle');

  // The clock keeps running in real time between steps, so each step moves
  // it by one interval: one refresh per five minutes, not more.
  const before = listCalls(mock);
  await page.clock.runFor(5 * 60 * 1000);
  await expect.poll(() => listCalls(mock)).toBe(before + 1);
  await page.clock.runFor(5 * 60 * 1000);
  await expect.poll(() => listCalls(mock)).toBe(before + 2);
});

test('the export has no token, and an import changes nothing until confirmed', async ({ page }) => {
  const world: World = { agents: [agent('agt_synthetic_1', { name: 'Synthetic registered', url: 'http://a.example.test:5000' })] };
  const imports: Array<{ dryRun?: boolean; onConflict?: string; agents: unknown[] }> = [];
  await setup(page, world, [
    {
      method: 'GET',
      path: '/api/v1/agents/export',
      body: {
        format: 'v4',
        exportedAt: T0,
        // A token in the answer must still never reach the file.
        agents: [
          { name: 'Synthetic registered', url: 'http://a.example.test:5000', enabled: true, description: null, token: 'synthetic-leaked-token' },
        ],
      },
    },
    {
      method: 'POST',
      path: '/api/v1/agents/import',
      respond: (request) => {
        const body = request.postDataJSON() as { dryRun?: boolean; onConflict?: string; agents: unknown[] };
        imports.push(body);
        return {
          status: 200,
          body: body.dryRun
            ? {
                created: 1,
                dryRun: true,
                skipped: [{ index: 1, error: 'agent_url_exists', message: 'A registered agent has this URL.', agentId: 'agt_synthetic_1' }],
              }
            : { created: 1, updated: 0, skipped: [] },
        };
      },
    },
  ]);
  await page.goto('settings/agents');
  await page.getByRole('tab', { name: 'Import and export' }).click();

  const downloading = page.waitForEvent('download');
  await page.getByRole('button', { name: 'Export agents' }).click();
  const download = await downloading;
  expect(download.suggestedFilename()).toBe('tld-agents-2026-01-02.json');
  const text = await readFile(await download.path(), 'utf8');
  expect(text).toContain('Synthetic registered');
  expect(text).not.toContain('token');

  await page.getByLabel('Choose a file to import').setInputFiles({
    name: 'agents.json',
    mimeType: 'application/json',
    buffer: Buffer.from(
      JSON.stringify({
        format: 'v4',
        agents: [
          { name: 'Synthetic new', url: 'http://new.example.test:5000', enabled: true, description: null },
          { name: 'Synthetic same URL', url: 'http://a.example.test:5000', enabled: true, description: null },
        ],
      }),
    ),
  });
  const preview = page.getByRole('region', { name: 'Import preview' });
  await expect(preview.getByText('Synthetic same URL')).toBeVisible();
  expect(imports.map((i) => i.dryRun)).toEqual([true]);

  await preview.getByRole('button', { name: 'Import', exact: true }).click();
  await expect(page.getByText(/Import finished/)).toBeVisible();
  expect(imports).toHaveLength(2);
  expect(imports[1]).toMatchObject({ dryRun: false, onConflict: 'skip' });
  expect(imports[1].agents).toHaveLength(1);
});
