// #167: the agent picker was unusable in dark mode. These tests check that its
// trigger and options are readable in both themes and that it works from the
// keyboard alone.
import { describe, expect, it, vi } from 'vitest';
import { render } from 'vitest-browser-react';
import { userEvent } from 'vitest/browser';
import { setTheme } from '@/test/theme';
import { textContrast } from '@/test/contrast';
import type { Agent } from '@/utils/types/agent';
import { AgentPicker, agentStatusLabel } from './AgentSelector';

const agents: Agent[] = [
  {
    id: 'agent-001',
    name: 'Synthetic edge',
    url: 'http://agent-1.example.com',
    location: 'on-site',
    number: 1,
    status: 'online',
    tags: ['synthetic', 'edge'],
  },
  {
    id: 'agent-002',
    name: 'Synthetic backup',
    url: 'http://agent-2.example.com',
    location: 'off-site',
    number: 2,
    status: 'offline',
    description: 'Synthetic standby',
  },
];

function Picker(props: Partial<Parameters<typeof AgentPicker>[0]>) {
  return (
    <div className="bg-surface-canvas p-4">
      <button type="button">before</button>
      <AgentPicker agents={agents} selectedId="agent-001" onSelect={() => {}} {...props} />
    </div>
  );
}

describe('AgentSelector', () => {
  it('names the trigger and shows the selected agent', async () => {
    const screen = await render(<Picker />);
    const trigger = screen.getByRole('combobox', { name: 'Agent' });

    await expect.element(trigger).toBeVisible();
    await expect.element(trigger).toHaveTextContent('Agent #1 · Synthetic edge');
  });

  it('shows the placeholder when no agent is selected', async () => {
    const screen = await render(<Picker selectedId={null} />);
    await expect.element(screen.getByRole('combobox', { name: 'Agent' })).toHaveTextContent('Select an agent');
  });

  it('says so when no agents are configured', async () => {
    const screen = await render(<Picker agents={[]} />);
    await expect.element(screen.getByText('No agents configured')).toBeVisible();
  });

  it('is fully keyboard operable', async () => {
    const onSelect = vi.fn();
    const screen = await render(<Picker onSelect={onSelect} />);

    await userEvent.click(screen.getByRole('button', { name: 'before' }));
    await userEvent.keyboard('{Tab}');
    expect(document.activeElement).toBe(screen.getByRole('combobox', { name: 'Agent' }).element());

    await userEvent.keyboard('{Enter}');
    await expect.element(screen.getByRole('listbox')).toBeVisible();
    await userEvent.keyboard('{ArrowDown}');
    await userEvent.keyboard('{Enter}');
    expect(onSelect).toHaveBeenCalledWith('agent-002');

    await userEvent.keyboard('{Enter}');
    await expect.element(screen.getByRole('listbox')).toBeVisible();
    await userEvent.keyboard('{Escape}');
    await expect.element(screen.getByRole('listbox')).not.toBeInTheDocument();
    expect(document.activeElement).toBe(screen.getByRole('combobox', { name: 'Agent' }).element());
  });

  it('spells out each status in the option text, not only as a color', async () => {
    const screen = await render(<Picker />);
    await userEvent.click(screen.getByRole('combobox', { name: 'Agent' }));

    const first = screen.getByRole('option', { name: /Agent #1 · Synthetic edge/ });
    await expect.element(first).toBeVisible();
    expect(first.element().textContent).toMatch(/Online/);
    expect(screen.getByRole('option', { name: /Agent #2 · Synthetic backup/ }).element().textContent).toMatch(/Offline/);
    expect(agentStatusLabel(agents[0], true)).toBe('Checking');
  });

  it.each(['light', 'dark'] as const)('keeps the trigger and options readable in the %s theme', async (theme) => {
    setTheme(theme);
    const screen = await render(<Picker />);
    const trigger = screen.getByRole('combobox', { name: 'Agent' });

    expect(textContrast(screen.getByText('Agent #1 · Synthetic edge').element())).toBeGreaterThanOrEqual(4.5);

    await userEvent.click(trigger);
    const option = screen.getByRole('option', { name: /Agent #2 · Synthetic backup/ });
    await expect.element(option).toBeVisible();
    expect(textContrast(option.getByText('Agent #2 · Synthetic backup').element())).toBeGreaterThanOrEqual(4.5);
    expect(textContrast(option.getByText(/Offline/).element())).toBeGreaterThanOrEqual(4.5);
  });
});
