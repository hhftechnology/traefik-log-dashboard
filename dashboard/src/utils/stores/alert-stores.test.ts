// The alert rule, destination and history stores on the v1 API: optimistic
// changes rolled back on refusal, a 403 kept as denied, secrets never kept,
// and cursor paging of the history.
import { describe, expect, it } from 'vitest';
import { ApiError } from '@/api/client';
import { createAlertApi, historyQuery, statsQuery, type AlertRequest } from '../alert-api-client';
import type { AlertHistoryEntry, AlertRule, Destination } from '../types/alerting';
import { createAlertStore } from './alert-store';
import { createNotificationStore } from './notification-store';
import { createWebhookStore } from './webhook-store';

const T0 = '2026-01-02T03:04:05.678Z';

function rule(id: string, over: Partial<AlertRule> = {}): AlertRule {
  return {
    id,
    name: `Synthetic ${id}`,
    description: '',
    enabled: true,
    agentId: null,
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
    ...over,
  };
}

function destination(id: string, over: Partial<Destination> = {}): Destination {
  return {
    id,
    name: `Synthetic ${id}`,
    type: 'webhook',
    enabled: true,
    target: 'https://hooks.example.test/…/****',
    secretSet: true,
    chatId: null,
    createdAt: T0,
    updatedAt: T0,
    ...over,
  };
}

function entry(id: string): AlertHistoryEntry {
  return {
    id,
    ruleId: 'rul_synthetic_1',
    ruleName: 'Synthetic rule',
    agentId: 'agt_synthetic_1',
    triggeredAt: T0,
    message: 'error_rate 12.5 > 5',
    deliveryStatus: 'delivered',
    triggerType: 'threshold',
    windowStart: T0,
    windowEnd: T0,
    complete: true,
    deliveries: [],
  };
}

type Handler = (method: string, path: string, body?: unknown) => unknown;

function fakeRequest(handler: Handler) {
  const calls: Array<{ method: string; path: string; body?: unknown }> = [];
  const request = (async (method: string, path: string, body?: unknown) => {
    calls.push({ method, path, body });
    return await handler(method, path, body);
  }) as AlertRequest;
  return { request, calls };
}

const forbidden = () => new ApiError(403, { error: 'forbidden', message: 'You don’t have permission for this.' });

describe('alert API queries', () => {
  it('builds history and stats queries from the filters only', () => {
    expect(historyQuery({})).toBe('?limit=50');
    expect(historyQuery({ agentId: 'agt_1', ruleId: 'rul_1', status: 'failed', destinationType: 'discord', from: T0 }, 'abc')).toBe(
      `?limit=50&cursor=abc&agentId=agt_1&ruleId=rul_1&destinationType=discord&status=failed&from=${encodeURIComponent(T0)}`,
    );
    expect(statsQuery({ ruleId: 'rul_1', status: 'failed' })).toBe('');
    expect(statsQuery({ agentId: 'agt_1', from: T0 })).toBe(`?agentId=agt_1&from=${encodeURIComponent(T0)}`);
  });

  it('reads every page of rules and stops on a repeated cursor', async () => {
    const { request, calls } = fakeRequest((_m, path) =>
      path.includes('cursor=c1') ? { items: [rule('rul_2')], nextCursor: 'c1' } : { items: [rule('rul_1')], nextCursor: 'c1' },
    );
    const rules = await createAlertApi(request).listRules();
    expect(rules.map((r) => r.id)).toEqual(['rul_1', 'rul_2']);
    expect(calls.map((c) => c.path)).toEqual(['/alerts/rules?limit=500', '/alerts/rules?limit=500&cursor=c1']);
  });
});

describe('alert store', () => {
  it('turns a rule off at once and puts it back when the server refuses', async () => {
    let refuse = true;
    const { request } = fakeRequest((method, path) => {
      if (method === 'GET') return { items: [rule('rul_1')], nextCursor: null };
      if (method === 'PATCH' && path === '/alerts/rules/rul_1') {
        if (refuse) throw forbidden();
        return rule('rul_1', { enabled: false, updatedAt: '2026-01-02T04:00:00.000Z' });
      }
      throw new Error(`unexpected ${method} ${path}`);
    });
    const store = createAlertStore(createAlertApi(request));
    await store.load();

    const pending = store.setEnabled('rul_1', false);
    expect(store.getSnapshot().items[0].enabled).toBe(false);
    await expect(pending).rejects.toBeInstanceOf(ApiError);
    expect(store.getSnapshot().items[0].enabled).toBe(true);

    refuse = false;
    await store.setEnabled('rul_1', false);
    expect(store.getSnapshot().items[0]).toMatchObject({ enabled: false, updatedAt: '2026-01-02T04:00:00.000Z' });
  });

  it('puts a refused delete back in its place', async () => {
    const { request } = fakeRequest((method) => {
      if (method === 'GET') return { items: [rule('rul_1'), rule('rul_2'), rule('rul_3')], nextCursor: null };
      throw forbidden();
    });
    const store = createAlertStore(createAlertApi(request));
    await store.load();
    const pending = store.remove('rul_2');
    expect(store.getSnapshot().items.map((r) => r.id)).toEqual(['rul_1', 'rul_3']);
    await expect(pending).rejects.toThrow();
    expect(store.getSnapshot().items.map((r) => r.id)).toEqual(['rul_1', 'rul_2', 'rul_3']);
  });

  it('keeps a 403 on the list as denied, not as an empty list', async () => {
    const { request } = fakeRequest(() => {
      throw forbidden();
    });
    const store = createAlertStore(createAlertApi(request));
    await store.load();
    expect(store.getSnapshot().state).toBe('denied');
  });

  it('adds a created rule from the server’s answer', async () => {
    const { request, calls } = fakeRequest((method) =>
      method === 'GET' ? { items: [], nextCursor: null } : rule('rul_new', { name: 'Synthetic new' }),
    );
    const store = createAlertStore(createAlertApi(request));
    await store.load();
    await store.create({ name: 'Synthetic new', destinationIds: ['dst_synthetic_1'], triggerType: 'threshold', parameters: [] });
    expect(store.getSnapshot().items.map((r) => r.name)).toEqual(['Synthetic new']);
    expect(calls[1]).toMatchObject({ method: 'POST', path: '/alerts/rules' });
  });
});

describe('webhook store', () => {
  it('never keeps a webhook URL it sent, even while the change is pending', async () => {
    let finish: (d: Destination) => void = () => {};
    const { request, calls } = fakeRequest((method) => {
      if (method === 'GET') return { items: [destination('dst_1')], nextCursor: null };
      return new Promise<Destination>((resolve) => (finish = resolve));
    });
    const store = createWebhookStore(createAlertApi(request));
    await store.load();
    const secret = 'https://hooks.example.test/synthetic-secret-path';
    const pending = store.update('dst_1', { name: 'Synthetic renamed', webhookUrl: secret });
    expect(JSON.stringify(store.getSnapshot())).not.toContain('synthetic-secret-path');
    expect(store.getSnapshot().items[0].name).toBe('Synthetic renamed');
    finish(destination('dst_1', { name: 'Synthetic renamed' }));
    await pending;
    expect(JSON.stringify(store.getSnapshot())).not.toContain('synthetic-secret-path');
    expect(calls[1]).toMatchObject({ method: 'PATCH', path: '/notifications/destinations/dst_1', body: { webhookUrl: secret } });
  });

  it('asks the server to test, saved or draft', async () => {
    const result = { ok: true, statusCode: 204, durationMs: 42, error: null, message: null };
    const { request, calls } = fakeRequest(() => result);
    const store = createWebhookStore(createAlertApi(request));
    await expect(store.test('dst_1')).resolves.toEqual(result);
    await store.testDraft({ name: 'Draft', type: 'discord', enabled: true, webhookUrl: 'https://hooks.example.test/x' });
    expect(calls.map((c) => `${c.method} ${c.path}`)).toEqual([
      'POST /notifications/destinations/dst_1/test',
      'POST /notifications/destinations/test',
    ]);
  });
});

describe('notification store', () => {
  it('loads the first page and the statistics, then the next page', async () => {
    const stats = {
      interval: { from: T0, to: T0, complete: true },
      total: 3,
      delivered: 3,
      failed: 0,
      pending: 0,
      skipped: 0,
      uncertain: 0,
      last24h: 1,
      deliveries: { total: 3, delivered: 3, failed: 0, uncertain: 0, pending: 0, cancelled: 0 },
    };
    const { request, calls } = fakeRequest((_m, path) => {
      if (path.startsWith('/alerts/history/stats')) return stats;
      if (path.includes('cursor=p2')) return { items: [entry('alr_2'), entry('alr_3')], nextCursor: null };
      return { items: [entry('alr_1'), entry('alr_2')], nextCursor: 'p2' };
    });
    const store = createNotificationStore(createAlertApi(request));
    await store.load({ ruleId: 'rul_synthetic_1' });
    expect(store.getSnapshot()).toMatchObject({ state: 'ready', statsState: 'ready', nextCursor: 'p2' });
    await store.loadMore();
    expect(store.getSnapshot().entries.map((e) => e.id)).toEqual(['alr_1', 'alr_2', 'alr_3']);
    expect(store.getSnapshot().nextCursor).toBeNull();
    expect(calls.map((c) => c.path)).toContain('/alerts/history?limit=50&cursor=p2&ruleId=rul_synthetic_1');
  });

  it('drops an answer that arrives after a newer query', async () => {
    const waiting: Array<() => void> = [];
    const { request } = fakeRequest((_m, path) => {
      if (path.startsWith('/alerts/history/stats')) return null;
      const id = path.includes('ruleId=old') ? 'alr_old' : 'alr_new';
      return new Promise((resolve) => waiting.push(() => resolve({ items: [entry(id)], nextCursor: null })));
    });
    const store = createNotificationStore(createAlertApi(request));
    const first = store.load({ ruleId: 'old' });
    const second = store.load({ ruleId: 'new' });
    waiting[1]();
    waiting[0]();
    await Promise.all([first, second]);
    expect(store.getSnapshot().entries.map((e) => e.id)).toEqual(['alr_new']);
  });

  it('says denied on a 403', async () => {
    const { request } = fakeRequest(() => {
      throw forbidden();
    });
    const store = createNotificationStore(createAlertApi(request));
    await store.load();
    expect(store.getSnapshot()).toMatchObject({ state: 'denied', statsState: 'denied' });
  });
});
