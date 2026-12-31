// The rule form: every v3 rule setting, checks that match the server's, the
// schedule preview, server refusals on the field they name, agent scope
// limited to the agents the user may see, the keyboard path and both themes.
import { pickOption } from '@/test/select';
import { describe, expect, it, vi } from 'vitest';
import { render } from 'vitest-browser-react';
import { userEvent } from 'vitest/browser';
import { ApiError } from '@/api/client';
import { textContrast } from '@/test/contrast';
import { setTheme } from '@/test/theme';
import type { AlertRule, AlertRuleCreate, Destination } from '@/utils/types/alerting';
import AlertRuleFormModal from './AlertRuleFormModal';

const T0 = '2026-01-02T03:04:05.678Z';
const NOW = Date.parse('2026-01-02T10:07:30Z');

const destinations: Destination[] = [
  {
    id: 'dst_synthetic_1',
    name: 'Synthetic chat room',
    type: 'discord',
    enabled: true,
    target: 'https://hooks.example.test/…/****',
    secretSet: true,
    chatId: null,
    createdAt: T0,
    updatedAt: T0,
  },
];

const stored: AlertRule = {
  id: 'rul_synthetic_1',
  name: 'Synthetic error rate',
  description: '',
  enabled: true,
  agentId: 'agt_synthetic_1',
  destinationIds: ['dst_synthetic_1'],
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

type Props = Parameters<typeof AlertRuleFormModal>[0];

async function open(props: Partial<Props> = {}) {
  const onSubmit = vi.fn<(body: AlertRuleCreate) => Promise<void>>(async () => {});
  const onOpenChange = vi.fn<(open: boolean) => void>();
  const screen = await render(
    <AlertRuleFormModal
      open
      rule={null}
      agents={[{ id: 'agt_synthetic_1', name: 'Synthetic edge' }]}
      canWatchEveryAgent
      destinations={destinations}
      onSubmit={onSubmit}
      onOpenChange={onOpenChange}
      now={() => NOW}
      {...props}
    />,
  );
  return { screen, onSubmit, onOpenChange };
}

describe('AlertRuleFormModal', () => {
  it('adds a threshold rule from the keyboard', async () => {
    const { screen, onSubmit, onOpenChange } = await open();
    await expect.element(screen.getByRole('dialog', { name: 'Add an alert rule' })).toBeVisible();
    await userEvent.click(screen.getByRole('textbox', { name: 'Name' }));
    await userEvent.keyboard('Synthetic errors');
    await userEvent.click(screen.getByRole('checkbox', { name: 'Synthetic chat room' }));
    await userEvent.click(screen.getByRole('checkbox', { name: 'Error rate' }));
    await userEvent.fill(screen.getByRole('textbox', { name: 'Error rate threshold' }), '5');
    await userEvent.click(screen.getByRole('button', { name: 'Add rule' }));
    await vi.waitFor(() => expect(onSubmit).toHaveBeenCalledOnce());
    expect(onSubmit.mock.calls[0][0]).toMatchObject({
      name: 'Synthetic errors',
      agentId: null,
      destinationIds: ['dst_synthetic_1'],
      triggerType: 'threshold',
      windowMinutes: 5,
      parameters: [{ parameter: 'error_rate', enabled: true, threshold: 5 }],
    });
    await vi.waitFor(() => expect(onOpenChange).toHaveBeenCalledWith(false));
  });

  it('shows what to fix and sends nothing', async () => {
    const { screen, onSubmit } = await open();
    await userEvent.click(screen.getByRole('button', { name: 'Add rule' }));
    await expect.element(screen.getByText('Enter a name.')).toBeVisible();
    await expect.element(screen.getByText('Choose at least one destination.')).toBeVisible();
    await expect.element(screen.getByText('Turn on at least one parameter.')).toBeVisible();
    expect(onSubmit).not.toHaveBeenCalled();
  });

  it('previews when an interval report runs and which window it measures', async () => {
    const { screen } = await open();
    await userEvent.click(screen.getByRole('radio', { name: 'Interval report' }));
    await pickOption(screen, 'Report every', '6 hours');
    await userEvent.fill(screen.getByRole('textbox', { name: 'Window (minutes)' }), '360');
    await expect.element(screen.getByText(/Sends a report every 6 hours/)).toBeVisible();
    await expect.element(screen.getByText('Next window: 06:00 to 2026-01-02 12:00 UTC, sent shortly after it closes.')).toBeVisible();
  });

  it('puts a server refusal on the parameter it names', async () => {
    const refused = vi.fn(async () => {
      throw new ApiError(400, {
        error: 'validation_failed',
        message: 'The rule is not valid: error_rate is over the limit.',
        details: { field: 'parameters[0].threshold' },
      });
    });
    const { screen } = await open({ rule: stored, onSubmit: refused });
    await userEvent.click(screen.getByRole('button', { name: 'Save changes' }));
    await expect.element(screen.getByText('The rule is not valid: error_rate is over the limit.')).toBeVisible();
  });

  it('offers only the user’s agents, and every agent only with access to every agent', async () => {
    const { screen } = await open({ canWatchEveryAgent: false, rule: stored });
    const select = screen.getByRole('combobox', { name: 'Agent' });
    await expect.element(select).toMatchTextContent('Synthetic edge');
    await userEvent.click(select);
    await expect.element(screen.getByRole('option', { name: 'Every agent (needs access to every agent)' })).toHaveAttribute('aria-disabled', 'true');
    await expect.element(screen.getByRole('option', { name: 'Synthetic edge' })).not.toHaveAttribute('aria-disabled', 'true');
    expect(screen.getByRole('option').elements()).toHaveLength(2);
  });

  it('keeps the destinations of a rule when the user can’t list them', async () => {
    const { screen, onSubmit } = await open({ rule: stored, destinations: null });
    await expect.element(screen.getByText(/so the rule keeps the 1 it has/)).toBeVisible();
    await userEvent.click(screen.getByRole('button', { name: 'Save changes' }));
    await vi.waitFor(() => expect(onSubmit).toHaveBeenCalledOnce());
    expect(onSubmit.mock.calls[0][0].destinationIds).toEqual(['dst_synthetic_1']);
  });

  it('says a 403 on a rule over every agent needs access to every agent', async () => {
    const denied = vi.fn(async () => {
      throw new ApiError(403, { error: 'forbidden', message: 'You don’t have permission for this.' });
    });
    const { screen } = await open({ rule: { ...stored, agentId: null }, onSubmit: denied });
    await userEvent.click(screen.getByRole('button', { name: 'Save changes' }));
    await expect.element(screen.getByText(/A rule over every agent needs access to every agent/)).toBeVisible();
  });

  it.each(['light', 'dark'] as const)('keeps the title readable in the %s theme', async (theme) => {
    setTheme(theme);
    const { screen } = await open({ rule: stored });
    const title = screen.getByRole('heading', { name: 'Edit “Synthetic error rate”' });
    await expect.element(title).toBeVisible();
    expect(textContrast(title.element())).toBeGreaterThanOrEqual(4.5);
  });
});
