// Agent health: loading, empty, error, denied and populated states; the three
// failure kinds read differently (#230); the 5-minute refresh choice (#209)
// works from the keyboard; both themes stay readable.
import { describe, expect, it, vi } from 'vitest';
import { render } from 'vitest-browser-react';
import { userEvent } from 'vitest/browser';
import { ApiError } from '@/api/client';
import { setTheme } from '@/test/theme';
import { textContrast } from '@/test/contrast';
import type { Agent, ApiAgentHealth } from '@/utils/types/agent';
import AgentHealthDashboard, { type AgentHealthDashboardProps } from './AgentHealthDashboard';

const T0 = '2026-01-02T03:04:05.678Z';

function agent(id: string, host: string): Agent {
  return {
    id,
    name: `synthetic-${id}`,
    url: `http://${host}:5000`,
    source: 'user',
    enabled: true,
    tokenSet: true,
    health: 'offline',
    lastCheckedAt: T0,
    number: 1,
    location: 'on-site',
  };
}

function check(agentId: string, over: Partial<ApiAgentHealth>): ApiAgentHealth {
  return { agentId, status: 'offline', checkedAt: T0, latencyMs: null, version: null, error: null, message: null, ...over };
}

const agents = [agent('a1', 'agent-down.example.test'), agent('a2', 'agent-locked.example.test'), agent('a3', 'traefik-agent')];
const health = {
  a1: check('a1', { error: 'agent_unreachable' }),
  a2: check('a2', { status: 'unauthorized', error: 'agent_unauthorized' }),
  a3: check('a3', { error: 'agent_unresolvable' }),
};

function props(over: Partial<AgentHealthDashboardProps> = {}): AgentHealthDashboardProps {
  return {
    agents,
    health,
    checking: {},
    readiness: { status: 'ok', checkedAt: T0, checks: [], agents: { configured: 3, reachable: 0, unreachable: 3 } },
    state: 'ready',
    error: null,
    autoRefresh: false,
    lastRefreshAt: null,
    onAutoRefreshChange: vi.fn(),
    onRefresh: vi.fn(),
    onCheckNow: vi.fn(),
    ...over,
  };
}

describe('AgentHealthDashboard', () => {
  it('shows loading, then empty', async () => {
    const loading = await render(<AgentHealthDashboard {...props({ agents: [], state: 'loading', readiness: null })} />);
    await expect.element(loading.getByText('Loading agent health…')).toBeVisible();
    await loading.unmount();
    const empty = await render(<AgentHealthDashboard {...props({ agents: [], readiness: null })} />);
    await expect.element(empty.getByText('No agents to check yet.')).toBeVisible();
  });

  it('shows an error with a way to try again', async () => {
    const onRefresh = vi.fn();
    const screen = await render(
      <AgentHealthDashboard {...props({ state: 'error', error: new ApiError(500, { error: 'internal', message: 'x' }), onRefresh })} />,
    );
    await expect.element(screen.getByText('Couldn’t load agent health')).toBeVisible();
    await userEvent.click(screen.getByRole('button', { name: 'Try again' }));
    expect(onRefresh).toHaveBeenCalledOnce();
  });

  it('says when the user may not see agents', async () => {
    const screen = await render(<AgentHealthDashboard {...props({ state: 'denied' })} />);
    await expect.element(screen.getByText('You don’t have permission to see agents.')).toBeVisible();
    await expect.element(screen.getByRole('table')).not.toBeInTheDocument();
  });

  it('tells unreachable, unauthorized and unresolved host apart and names each host, issue 230', async () => {
    const screen = await render(<AgentHealthDashboard {...props()} />);
    await expect.element(screen.getByText('Unreachable', { exact: true })).toBeVisible();
    await expect.element(screen.getByText('Unauthorized', { exact: true })).toBeVisible();
    await expect.element(screen.getByText('Unresolved host', { exact: true })).toBeVisible();
    await expect.element(screen.getByText(/The host “traefik-agent” does not resolve. Check the agent URL/)).toBeVisible();
    await expect.element(screen.getByText(/“agent-locked.example.test” refused the token/)).toBeVisible();
    await expect.element(screen.getByText('0 of 3 reachable.', { exact: false })).toBeVisible();
  });

  it('turns the 5-minute refresh on from the keyboard and shows it checked, issue 209', async () => {
    const onAutoRefreshChange = vi.fn();
    const first = await render(<AgentHealthDashboard {...props({ onAutoRefreshChange })} />);
    const box = first.getByRole('checkbox', { name: 'Refresh every 5 minutes' });
    await expect.element(box).not.toBeChecked();
    (box.element() as HTMLElement).focus();
    await userEvent.keyboard(' ');
    expect(onAutoRefreshChange).toHaveBeenCalledWith(true);
    await first.unmount();

    const checked = await render(<AgentHealthDashboard {...props({ autoRefresh: true, lastRefreshAt: Date.now() })} />);
    await expect.element(checked.getByRole('checkbox', { name: 'Refresh every 5 minutes' })).toBeChecked();
  });

  it('checks one agent now', async () => {
    const onCheckNow = vi.fn();
    const screen = await render(<AgentHealthDashboard {...props({ onCheckNow, checking: { a1: true } })} />);
    await expect.element(screen.getByRole('button', { name: 'Check synthetic-a1 now' })).toBeDisabled();
    await userEvent.click(screen.getByRole('button', { name: 'Check synthetic-a3 now' }));
    expect(onCheckNow).toHaveBeenCalledWith('a3');
  });

  it.each(['light', 'dark'] as const)('keeps agent names readable in the %s theme', async (theme) => {
    setTheme(theme);
    const screen = await render(
      <div className="bg-surface-background-primary">
        <AgentHealthDashboard {...props()} />
      </div>,
    );
    expect(textContrast(screen.getByText('synthetic-a1', { exact: true }).element())).toBeGreaterThanOrEqual(4.5);
  });
});
