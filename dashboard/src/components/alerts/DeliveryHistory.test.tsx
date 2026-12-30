// Alert history: loading, empty, error, populated with a partial failure,
// denied, filters from the keyboard, paging, and both themes.
import { describe, expect, it } from 'vitest';
import { render } from 'vitest-browser-react';
import { userEvent } from 'vitest/browser';
import { ApiError } from '@/api/client';
import { textContrast } from '@/test/contrast';
import { setTheme } from '@/test/theme';
import { createAlertApi, type AlertRequest } from '@/utils/alert-api-client';
import { createNotificationStore } from '@/utils/stores/notification-store';
import type { AlertHistoryEntry, AlertHistoryStats } from '@/utils/types/alerting';
import DeliveryHistory from './DeliveryHistory';

const T0 = '2026-01-02T03:04:05.678Z';

const entry: AlertHistoryEntry = {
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
  complete: false,
  deliveries: [
    {
      id: 'dlv_1',
      destinationId: 'dst_1',
      destinationName: 'Synthetic chat room',
      destinationType: 'discord',
      target: 'https://hooks.example.test/…/****',
      status: 'delivered',
      attempts: 1,
      lastErrorClass: null,
      updatedAt: T0,
    },
    {
      id: 'dlv_2',
      destinationId: 'dst_2',
      destinationName: null,
      destinationType: null,
      target: null,
      status: 'retrying',
      attempts: 3,
      lastErrorClass: 'timeout',
      updatedAt: T0,
    },
  ],
};

const stats: AlertHistoryStats = {
  interval: { from: T0, to: T0, complete: true },
  total: 4,
  delivered: 2,
  failed: 1,
  pending: 1,
  skipped: 0,
  uncertain: 0,
  last24h: 3,
  deliveries: { total: 6, delivered: 4, failed: 1, uncertain: 0, pending: 1, cancelled: 0 },
};

type Answer = (path: string) => unknown;

function setup(answer: Answer) {
  const paths: string[] = [];
  const request = (async (_method: string, path: string) => {
    paths.push(path);
    return await answer(path);
  }) as AlertRequest;
  const store = createNotificationStore(createAlertApi(request));
  const agents = [{ id: 'agt_synthetic_1', name: 'Synthetic edge' }];
  const rules = [{ id: 'rul_synthetic_1', name: 'Synthetic error rate' }];
  return {
    store,
    paths,
    view: () => render(<DeliveryHistory store={store} rules={rules} agents={agents} now={() => Date.parse(T0)} />),
  };
}

const page = (items: AlertHistoryEntry[], nextCursor: string | null = null) => ({ items, nextCursor });

describe('DeliveryHistory', () => {
  it('shows loading while the server answers', async () => {
    const { view } = setup(() => new Promise(() => {}));
    const screen = await view();
    await expect.element(screen.getByText('Loading alert history…')).toBeVisible();
  });

  it('says when nothing matches', async () => {
    const { view } = setup((p) => (p.startsWith('/alerts/history/stats') ? { ...stats, total: 0 } : page([])));
    const screen = await view();
    await expect.element(screen.getByText('No alerts match these filters.')).toBeVisible();
  });

  it('shows each destination of a partly failed alert with its status and attempts', async () => {
    const { view } = setup((p) => (p.startsWith('/alerts/history/stats') ? stats : page([entry])));
    const screen = await view();
    const list = screen.getByRole('list', { name: 'Deliveries' });
    await expect.element(list.getByText('Synthetic chat room')).toBeVisible();
    await expect.element(list.getByText('Delivered')).toBeVisible();
    await expect.element(list.getByText('Deleted destination')).toBeVisible();
    await expect.element(list.getByText('Retrying')).toBeVisible();
    await expect.element(list.getByText('3 attempts · last error: timed out')).toBeVisible();
    await expect.element(screen.getByText('Part of the window had no data')).toBeVisible();
    await expect.element(screen.getByRole('table', { name: 'Alert history' }).getByText('Synthetic edge')).toBeVisible();
    await expect
      .element(screen.getByText('6 deliveries: 4 delivered, 1 failed, 1 waiting or retrying, 0 uncertain, 0 cancelled.'))
      .toBeVisible();
  });

  it('offers a retry when the history can’t be read', async () => {
    let fail = true;
    const { view } = setup((p) => {
      if (p.startsWith('/alerts/history/stats')) return stats;
      if (fail) throw new ApiError(500, { error: 'internal_error', message: 'synthetic failure' });
      return page([entry]);
    });
    const screen = await view();
    await expect.element(screen.getByText('Couldn’t load the alert history')).toBeVisible();
    fail = false;
    await userEvent.click(screen.getByRole('button', { name: 'Try again' }));
    await expect.element(screen.getByRole('list', { name: 'Deliveries' })).toBeVisible();
  });

  it('says so when the user may not see the history', async () => {
    const { view } = setup(() => {
      throw new ApiError(403, { error: 'forbidden', message: 'You don’t have permission for this.' });
    });
    const screen = await view();
    await expect.element(screen.getByText('You don’t have permission to see alert history.')).toBeVisible();
  });

  it('filters from the keyboard and pages to older alerts', async () => {
    const { view, paths } = setup((p) => {
      if (p.startsWith('/alerts/history/stats')) return stats;
      if (p.includes('cursor=next')) return page([{ ...entry, id: 'alr_synthetic_2', ruleName: 'Synthetic older alert' }]);
      return page([entry], 'next');
    });
    const screen = await view();
    await userEvent.selectOptions(screen.getByRole('combobox', { name: 'Status' }), 'failed');
    await expect.poll(() => paths.some((p) => p.includes('status=failed'))).toBe(true);
    await userEvent.selectOptions(screen.getByRole('combobox', { name: 'Period' }), '7d');
    await expect.poll(() => paths.some((p) => p.startsWith('/alerts/history/stats?from=2025-12-26'))).toBe(true);
    await userEvent.click(screen.getByRole('button', { name: 'Show older alerts' }));
    await expect.element(screen.getByText('Synthetic older alert')).toBeVisible();
  });

  it.each(['light', 'dark'] as const)('keeps the statistics readable in the %s theme', async (theme) => {
    setTheme(theme);
    const { view } = setup((p) => (p.startsWith('/alerts/history/stats') ? stats : page([entry])));
    const screen = await view();
    const label = screen.getByText('Alerts', { exact: true });
    await expect.element(label).toBeVisible();
    expect(textContrast(label.element())).toBeGreaterThanOrEqual(4.5);
  });
});
