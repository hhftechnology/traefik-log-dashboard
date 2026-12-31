// Bulk actions: environment agents can't be picked and say why, a delete
// names every agent first, results and refusals are shown, and the states a
// screen can be in (loading, empty, denied, read-only) each read clearly.
import { describe, expect, it, vi } from 'vitest';
import { render } from 'vitest-browser-react';
import { userEvent } from 'vitest/browser';
import { ApiError } from '@/api/client';
import { setTheme } from '@/test/theme';
import { textContrast } from '@/test/contrast';
import type { Agent } from '@/utils/types/agent';
import AgentBulkOperations, { type AgentBulkOperationsProps } from './AgentBulkOperations';

function agent(id: string, source: 'env' | 'user' = 'user'): Agent {
  return {
    id,
    name: `synthetic-${id}`,
    url: `http://${id}.example.test:5000`,
    source,
    enabled: true,
    tokenSet: true,
    health: 'online',
    lastCheckedAt: null,
    number: 1,
    location: 'on-site',
  };
}

const agents = [agent('env1', 'env'), agent('a1'), agent('a2')];

function props(over: Partial<AgentBulkOperationsProps> = {}): AgentBulkOperationsProps {
  return {
    agents,
    state: 'ready',
    canWrite: true,
    envOnly: false,
    onBulk: vi.fn(async (_action: string, ids: string[]) => ({ items: ids.map((agentId) => ({ agentId, ok: true, error: null })) })),
    ...over,
  };
}

describe('AgentBulkOperations', () => {
  it('locks environment agents with the reason beside them', async () => {
    const screen = await render(<AgentBulkOperations {...props()} />);
    await expect.element(screen.getByRole('checkbox', { name: 'Select synthetic-env1' })).toBeDisabled();
    await expect.element(screen.getByText('Managed by environment')).toBeVisible();
    await expect.element(screen.getByRole('checkbox', { name: 'Select synthetic-a1' })).toBeEnabled();
  });

  it('select all picks only agents that can change, and disables them in one call', async () => {
    const onBulk = vi.fn(async (_action: string, ids: string[]) => ({ items: ids.map((agentId) => ({ agentId, ok: true, error: null })) }));
    const screen = await render(<AgentBulkOperations {...props({ onBulk })} />);
    await userEvent.click(screen.getByRole('checkbox', { name: 'Select every agent that can change' }));
    await expect.element(screen.getByText('2 agents selected.')).toBeVisible();
    await userEvent.click(screen.getByRole('button', { name: 'Disable' }));
    expect(onBulk).toHaveBeenCalledWith('disable', ['a1', 'a2']);
    await expect.element(screen.getByText('Disabled 2 agents.')).toBeVisible();
  });

  it('names every agent before a delete, and deletes only on confirm', async () => {
    const onBulk = vi.fn(async (_action: string, ids: string[]) => ({ items: ids.map((agentId) => ({ agentId, ok: true, error: null })) }));
    const screen = await render(<AgentBulkOperations {...props({ onBulk })} />);
    await userEvent.click(screen.getByRole('checkbox', { name: 'Select synthetic-a2' }));
    await userEvent.click(screen.getByRole('button', { name: 'Delete', exact: true }));
    const dialog = screen.getByRole('alertdialog', { name: 'Delete 1 agent?' });
    await expect.element(dialog).toBeVisible();
    await expect.element(dialog.getByText('synthetic-a2')).toBeVisible();
    expect(onBulk).not.toHaveBeenCalled();
    await userEvent.click(dialog.getByRole('button', { name: 'Delete 1 agent' }));
    expect(onBulk).toHaveBeenCalledWith('delete', ['a2']);
  });

  it('reports agents the server refused', async () => {
    const onBulk = vi.fn(async () => ({
      items: [
        { agentId: 'a1', ok: true, error: null },
        { agentId: 'a2', ok: false, error: 'agent_env_managed' },
      ],
    }));
    const screen = await render(<AgentBulkOperations {...props({ onBulk })} />);
    await userEvent.click(screen.getByRole('checkbox', { name: 'Select every agent that can change' }));
    await userEvent.click(screen.getByRole('button', { name: 'Enable' }));
    await expect.element(screen.getByText('Enabled 1 agent; 1 failed.')).toBeVisible();
    await expect.element(screen.getByText('synthetic-a2: agent_env_managed')).toBeVisible();
  });

  it('says so when the whole call fails', async () => {
    const onBulk = vi.fn(async () => {
      throw new ApiError(500, { error: 'internal', message: 'x' });
    });
    const screen = await render(<AgentBulkOperations {...props({ onBulk })} />);
    await userEvent.click(screen.getByRole('checkbox', { name: 'Select synthetic-a1' }));
    await userEvent.click(screen.getByRole('button', { name: 'Enable' }));
    await expect.element(screen.getByText('The change was not made.')).toBeVisible();
  });

  it('shows loading, empty, read-only and denied states', async () => {
    const loading = await render(<AgentBulkOperations {...props({ agents: [], state: 'loading' })} />);
    await expect.element(loading.getByText('Loading agents…')).toBeVisible();
    await loading.unmount();

    const empty = await render(<AgentBulkOperations {...props({ agents: [] })} />);
    await expect.element(empty.getByText('No agents yet.')).toBeVisible();
    await empty.unmount();

    const readOnly = await render(<AgentBulkOperations {...props({ canWrite: false })} />);
    await expect.element(readOnly.getByText('You can see agents but not change them.')).toBeVisible();
    await expect.element(readOnly.getByRole('checkbox', { name: 'Select synthetic-a1' })).toBeDisabled();
    await readOnly.unmount();

    const denied = await render(<AgentBulkOperations {...props({ state: 'denied' })} />);
    await expect.element(denied.getByText('You don’t have permission to see agents.')).toBeVisible();
  });

  it('works from the keyboard', async () => {
    const onBulk = vi.fn(async (_action: string, ids: string[]) => ({ items: ids.map((agentId) => ({ agentId, ok: true, error: null })) }));
    const screen = await render(<AgentBulkOperations {...props({ onBulk })} />);
    (screen.getByRole('checkbox', { name: 'Select synthetic-a1' }).element() as HTMLElement).focus();
    await userEvent.keyboard(' ');
    await expect.element(screen.getByText('1 agent selected.')).toBeVisible();
    (screen.getByRole('button', { name: 'Enable' }).element() as HTMLElement).focus();
    await userEvent.keyboard('{Enter}');
    expect(onBulk).toHaveBeenCalledWith('enable', ['a1']);
  });

  it.each(['light', 'dark'] as const)('keeps agent names readable in the %s theme', async (theme) => {
    setTheme(theme);
    const screen = await render(
      <div className="bg-surface-background-primary">
        <AgentBulkOperations {...props()} />
      </div>,
    );
    expect(textContrast(screen.getByText('synthetic-a1', { exact: true }).element())).toBeGreaterThanOrEqual(4.5);
  });
});
