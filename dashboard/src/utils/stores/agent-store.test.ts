// The agent store on the v1 API, with a fake transport: no default agent
// (#222), rollback of refused edits and deletes, write-only tokens, the
// export without tokens, the import dry run, and one auto-refresh interval
// that persists per user and runs every 5 minutes (#209).
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { ApiError } from '@/api/client';
import type { ApiAgent } from '../types/agent';
import { AUTO_REFRESH_MS, createAgentStore, sanitizeExport, type AgentRequest } from './agent-store';

const T0 = '2026-01-02T03:04:05.678Z';

function apiAgent(id: string, over: Partial<ApiAgent> = {}): ApiAgent {
  return {
    id,
    name: `synthetic-${id}`,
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

interface Call {
  method: string;
  path: string;
  body: unknown;
}

type Answer = unknown | ((call: Call) => unknown);

/** Answers by "METHOD /path" (query stripped); an Error answer is thrown. */
function fakeServer(routes: Record<string, Answer>) {
  const calls: Call[] = [];
  const request = (async (method: string, path: string, body?: unknown) => {
    const call = { method, path, body };
    calls.push(call);
    const key = `${method} ${path.split('?')[0]}`;
    if (!(key in routes)) throw new ApiError(404, { error: 'not_found', message: `no route ${key}` });
    const route = routes[key];
    const answer = typeof route === 'function' ? (route as (c: Call) => unknown)(call) : route;
    if (answer instanceof Error) throw answer;
    return answer;
  }) as unknown as AgentRequest;
  return { calls, request };
}

function memoryStorage() {
  const data = new Map<string, string>();
  return {
    data,
    getItem: (k: string) => data.get(k) ?? null,
    setItem: (k: string, v: string) => void data.set(k, v),
    removeItem: (k: string) => void data.delete(k),
  };
}

const baseRoutes = (agents: ApiAgent[]): Record<string, Answer> => ({
  'GET /agents': { items: agents, nextCursor: null },
  'GET /settings/client': { agentsManagedByEnvironment: false },
  'GET /me/agent-selection': { agentIds: [], updatedAt: null },
});

describe('agent store on the v1 API', () => {
  it('lists nothing when the server has no agents: no default agent (#222)', async () => {
    const server = fakeServer(baseRoutes([]));
    const store = createAgentStore({ request: server.request, notifyError: vi.fn() });
    await store.load();
    expect(store.getSnapshot().state).toBe('ready');
    expect(store.getAgents()).toEqual([]);
    expect(store.getSelectedAgent()).toBeNull();
  });

  it('marks environment agents and never holds a token', async () => {
    const server = fakeServer(baseRoutes([apiAgent('agent-env-1', { source: 'environment' }), apiAgent('agent-001')]));
    const store = createAgentStore({ request: server.request, notifyError: vi.fn() });
    await store.load();
    const [env, user] = store.getAgents();
    expect(env.source).toBe('env');
    expect(user.source).toBe('user');
    expect(user.tokenSet).toBe(true);
    expect(JSON.stringify(store.getSnapshot())).not.toMatch(/"token"\s*:/);
    expect(user.number).toBe(2);
  });

  it('drops an environment agent once the server stops listing it', async () => {
    let agents = [apiAgent('agent-env-1', { source: 'environment' })];
    const server = fakeServer({ ...baseRoutes([]), 'GET /agents': () => ({ items: agents, nextCursor: null }) });
    const store = createAgentStore({ request: server.request, notifyError: vi.fn() });
    await store.load();
    expect(store.getAgents()).toHaveLength(1);
    agents = [];
    await store.load();
    expect(store.getAgents()).toEqual([]);
  });

  it('follows cursors and stops when the server repeats one', async () => {
    let page = 0;
    const server = fakeServer({
      ...baseRoutes([]),
      'GET /agents': () => {
        page += 1;
        return page === 1
          ? { items: [apiAgent('agent-001')], nextCursor: 'c1' }
          : { items: [apiAgent('agent-002')], nextCursor: 'c1' };
      },
    });
    const store = createAgentStore({ request: server.request, notifyError: vi.fn() });
    await store.load();
    expect(store.getAgents().map((a) => a.id)).toEqual(['agent-001', 'agent-002']);
    expect(server.calls.filter((c) => c.path.startsWith('/agents')).map((c) => c.path)).toEqual([
      '/agents?limit=500',
      '/agents?limit=500&cursor=c1',
    ]);
  });

  it('reports a 403 as denied and other failures as an error', async () => {
    const denied = createAgentStore({
      request: fakeServer({ ...baseRoutes([]), 'GET /agents': new ApiError(403, { error: 'forbidden', message: 'No.' }) }).request,
      notifyError: vi.fn(),
    });
    await denied.load();
    expect(denied.getSnapshot().state).toBe('denied');

    const failing = createAgentStore({
      request: fakeServer({ ...baseRoutes([]), 'GET /agents': new ApiError(500, { error: 'internal', message: 'x' }) }).request,
      notifyError: vi.fn(),
    });
    await failing.load();
    expect(failing.getSnapshot().state).toBe('error');
  });

  it('reads env-only mode from the client settings', async () => {
    const server = fakeServer({ ...baseRoutes([]), 'GET /settings/client': { agentsManagedByEnvironment: true } });
    const store = createAgentStore({ request: server.request, notifyError: vi.fn() });
    await store.load();
    expect(store.getSnapshot().envOnly).toBe(true);
  });

  it('picks the saved selection and saves a new one', async () => {
    const server = fakeServer({
      ...baseRoutes([apiAgent('agent-001'), apiAgent('agent-002')]),
      'GET /me/agent-selection': { agentIds: ['agent-002'], updatedAt: T0 },
      'PUT /me/agent-selection': { agentIds: ['agent-001'], updatedAt: T0 },
    });
    const store = createAgentStore({ request: server.request, notifyError: vi.fn() });
    await store.load();
    expect(store.getSelectedAgentId()).toBe('agent-002');
    store.setSelectedAgentId('agent-001');
    expect(store.getSelectedAgentId()).toBe('agent-001');
    expect(server.calls[server.calls.length - 1]).toEqual({ method: 'PUT', path: '/me/agent-selection', body: { agentIds: ['agent-001'] } });
  });
});

describe('optimistic changes', () => {
  it('rolls an edit back and says why when the server refuses it', async () => {
    const notifyError = vi.fn();
    const server = fakeServer({
      ...baseRoutes([apiAgent('agent-001', { name: 'synthetic-before' })]),
      'PATCH /agents/agent-001': new ApiError(409, { error: 'agent_url_exists', message: 'Another agent has this URL.' }),
    });
    const store = createAgentStore({ request: server.request, notifyError });
    await store.load();

    const pending = store.update('agent-001', { name: 'synthetic-after' });
    expect(store.getAgents()[0].name).toBe('synthetic-after');
    await expect(pending).rejects.toBeInstanceOf(ApiError);
    expect(store.getAgents()[0].name).toBe('synthetic-before');
    expect(notifyError).toHaveBeenCalledWith('Couldn’t save “synthetic-before”', 'Another agent has this URL.');
  });

  it('keeps the server’s answer after a saved edit', async () => {
    const server = fakeServer({
      ...baseRoutes([apiAgent('agent-001')]),
      'PATCH /agents/agent-001': apiAgent('agent-001', { name: 'synthetic-saved', tokenSet: false }),
    });
    const store = createAgentStore({ request: server.request, notifyError: vi.fn() });
    await store.load();
    const saved = await store.update('agent-001', { name: 'synthetic-saved', token: null });
    expect(saved.name).toBe('synthetic-saved');
    expect(saved.tokenSet).toBe(false);
    expect(server.calls[server.calls.length - 1]?.body).toEqual({ name: 'synthetic-saved', token: null });
  });

  it('puts a deleted agent back in its place when the delete fails', async () => {
    const notifyError = vi.fn();
    const server = fakeServer({
      ...baseRoutes([apiAgent('agent-001'), apiAgent('agent-002'), apiAgent('agent-003')]),
      'DELETE /agents/agent-002': new ApiError(409, { error: 'agent_env_managed', message: 'Managed by environment.' }),
    });
    const store = createAgentStore({ request: server.request, notifyError });
    await store.load();
    const pending = store.remove('agent-002');
    expect(store.getAgents().map((a) => a.id)).toEqual(['agent-001', 'agent-003']);
    await expect(pending).rejects.toBeInstanceOf(ApiError);
    expect(store.getAgents().map((a) => a.id)).toEqual(['agent-001', 'agent-002', 'agent-003']);
    expect(notifyError).toHaveBeenCalledOnce();
  });

  it('removes a deleted agent and moves the selection off it', async () => {
    const server = fakeServer({
      ...baseRoutes([apiAgent('agent-001'), apiAgent('agent-002')]),
      'GET /me/agent-selection': { agentIds: ['agent-001'], updatedAt: T0 },
      'DELETE /agents/agent-001': undefined,
    });
    const store = createAgentStore({ request: server.request, notifyError: vi.fn() });
    await store.load();
    await store.remove('agent-001');
    expect(store.getAgents().map((a) => a.id)).toEqual(['agent-002']);
    expect(store.getSelectedAgentId()).toBe('agent-002');
  });

  it('sends a new agent’s token and keeps only tokenSet', async () => {
    const server = fakeServer({
      ...baseRoutes([]),
      'POST /agents': apiAgent('agent-001', { tokenSet: true }),
    });
    const store = createAgentStore({ request: server.request, notifyError: vi.fn() });
    await store.load();
    const created = await store.create({
      name: 'synthetic',
      url: 'http://agent-001.example.test:5000',
      description: '',
      enabled: true,
      token: 'synthetic-agent-token',
    });
    expect(server.calls[server.calls.length - 1]?.body).toMatchObject({ token: 'synthetic-agent-token', description: null });
    expect(created.tokenSet).toBe(true);
    expect(JSON.stringify(store.getSnapshot())).not.toContain('synthetic-agent-token');
  });
});

describe('import and export', () => {
  it('exports without any token field, even if one were returned', () => {
    const doc = sanitizeExport({
      format: 'v4',
      exportedAt: T0,
      agents: [{ name: 'a', url: 'http://a.example.test', enabled: true, description: null, token: 'leak' } as never],
    });
    expect(JSON.stringify(doc)).not.toContain('token');
    expect(doc.agents[0]).toEqual({ name: 'a', url: 'http://a.example.test', enabled: true, description: null });
  });

  it('previews an import as a dry run that skips conflicts', async () => {
    const server = fakeServer({ ...baseRoutes([]), 'POST /agents/import': { created: 1, skipped: [], dryRun: true } });
    const store = createAgentStore({ request: server.request, notifyError: vi.fn() });
    await store.previewImport({ format: 'v4', agents: [{ name: 'a', url: 'http://a.example.test', enabled: true }] });
    expect(server.calls[server.calls.length - 1]?.body).toMatchObject({ dryRun: true, onConflict: 'skip' });
  });
});

describe('health', () => {
  it('records a check-now result on the agent', async () => {
    const server = fakeServer({
      ...baseRoutes([apiAgent('agent-001', { status: 'unknown', lastCheckedAt: null })]),
      'POST /agents/agent-001/health/check': {
        agentId: 'agent-001',
        status: 'offline',
        checkedAt: T0,
        latencyMs: null,
        version: null,
        error: 'agent_unresolvable',
        message: 'the agent host does not resolve',
      },
    });
    const store = createAgentStore({ request: server.request, notifyError: vi.fn() });
    await store.load();
    const result = await store.checkNow('agent-001');
    expect(result?.error).toBe('agent_unresolvable');
    expect(store.getAgents()[0].health).toBe('offline');
    expect(store.getSnapshot().checking['agent-001']).toBe(false);
  });

  it('says why a check-now failed without breaking the screen', async () => {
    const notifyError = vi.fn();
    const server = fakeServer({
      ...baseRoutes([apiAgent('agent-001')]),
      'POST /agents/agent-001/health/check': new ApiError(429, { error: 'rate_limited', message: 'Slow down.' }),
    });
    const store = createAgentStore({ request: server.request, notifyError });
    await store.load();
    expect(await store.checkNow('agent-001')).toBeNull();
    expect(notifyError).toHaveBeenCalledWith(
      'Couldn’t check “synthetic-agent-001”',
      'Too many attempts. Wait a moment and try again.',
    );
  });
});

describe('auto refresh (#209)', () => {
  beforeEach(() => {
    vi.useFakeTimers();
  });
  afterEach(() => {
    vi.useRealTimers();
  });

  function setup(storage = memoryStorage()) {
    const server = fakeServer({
      ...baseRoutes([apiAgent('agent-001')]),
      'GET /agents/agent-001/health': {
        agentId: 'agent-001',
        status: 'online',
        checkedAt: T0,
        latencyMs: 3,
        version: null,
        error: null,
        message: null,
      },
      'GET /health/ready': { status: 'ok', checkedAt: T0, checks: [], agents: { configured: 1, reachable: 1, unreachable: 0 } },
    });
    const store = createAgentStore({ request: server.request, notifyError: vi.fn(), storage });
    return { server, store, storage };
  }

  const listCalls = (calls: Call[]) => calls.filter((c) => c.method === 'GET' && c.path.startsWith('/agents?')).length;

  it('keeps the choice per user, so a reload finds it checked', () => {
    const storage = memoryStorage();
    const first = setup(storage).store;
    first.setUser('usr_synthetic_a');
    first.setAutoRefresh(true);
    expect(storage.data.get('tld-agent-auto-refresh:usr_synthetic_a')).toBe('1');

    const afterReload = setup(storage).store;
    afterReload.setUser('usr_synthetic_a');
    expect(afterReload.getSnapshot().autoRefresh).toBe(true);

    const otherUser = setup(storage).store;
    otherUser.setUser('usr_synthetic_b');
    expect(otherUser.getSnapshot().autoRefresh).toBe(false);
  });

  it('refreshes every 5 minutes while a screen watches, with one interval for all screens', async () => {
    const { server, store } = setup();
    store.setUser('usr_synthetic_a');
    store.setAutoRefresh(true);
    const releaseA = store.watchAutoRefresh();
    const releaseB = store.watchAutoRefresh();
    expect(vi.getTimerCount()).toBe(1);

    await vi.advanceTimersByTimeAsync(AUTO_REFRESH_MS - 1);
    expect(listCalls(server.calls)).toBe(0);
    await vi.advanceTimersByTimeAsync(1);
    expect(listCalls(server.calls)).toBe(1);
    expect(server.calls.some((c) => c.path === '/agents/agent-001/health')).toBe(true);
    await vi.advanceTimersByTimeAsync(AUTO_REFRESH_MS);
    expect(listCalls(server.calls)).toBe(2);

    releaseA();
    await vi.advanceTimersByTimeAsync(AUTO_REFRESH_MS);
    expect(listCalls(server.calls)).toBe(3);

    releaseB();
    await vi.advanceTimersByTimeAsync(AUTO_REFRESH_MS * 3);
    expect(listCalls(server.calls)).toBe(3);
    expect(vi.getTimerCount()).toBe(0);
  });

  it('does not refresh when the choice is off, and stops when turned off', async () => {
    const { server, store } = setup();
    store.setUser('usr_synthetic_a');
    const release = store.watchAutoRefresh();
    await vi.advanceTimersByTimeAsync(AUTO_REFRESH_MS * 2);
    expect(listCalls(server.calls)).toBe(0);

    store.setAutoRefresh(true);
    await vi.advanceTimersByTimeAsync(AUTO_REFRESH_MS);
    expect(listCalls(server.calls)).toBe(1);
    store.setAutoRefresh(false);
    await vi.advanceTimersByTimeAsync(AUTO_REFRESH_MS * 2);
    expect(listCalls(server.calls)).toBe(1);
    release();
  });

  it('forgets the user and stops the interval on reset', async () => {
    const { server, store } = setup();
    store.setUser('usr_synthetic_a');
    store.setAutoRefresh(true);
    store.watchAutoRefresh();
    await store.load();
    store.reset();
    expect(store.getAgents()).toEqual([]);
    expect(store.getSnapshot().autoRefresh).toBe(false);
    const before = server.calls.length;
    await vi.advanceTimersByTimeAsync(AUTO_REFRESH_MS * 2);
    expect(server.calls.length).toBe(before);
  });
});

describe('answers that arrive after the account changed', () => {
  const mutations: Array<[string, string, unknown, (s: ReturnType<typeof createAgentStore>) => Promise<unknown>]> = [
    ['create', 'POST /agents', apiAgent('agent-a2'), (s) =>
      s.create({ name: 'a2', url: 'http://agent-a2.example.test:5000', description: '', enabled: true })],
    ['update', 'PATCH /agents/agent-001', apiAgent('agent-001', { name: 'from-account-a' }), (s) => s.update('agent-001', { name: 'from-account-a' })],
    ['remove', 'DELETE /agents/agent-001', undefined, (s) => s.remove('agent-001')],
    ['bulk', 'POST /agents/bulk', { results: [] }, (s) => s.bulk('disable', ['agent-001'])],
    ['fetchHealth', 'GET /agents/agent-001/health', { agentId: 'agent-001', status: 'offline', checkedAt: T0 }, (s) => s.fetchHealth('agent-001')],
    ['checkNow', 'POST /agents/agent-001/health/check', { agentId: 'agent-001', status: 'offline', checkedAt: T0 }, (s) => s.checkNow('agent-001')],
  ];

  for (const outcome of ['answered', 'refused'] as const) {
    it.each(mutations)(`%s ${outcome} for the last user leaves the next user's state alone`, async (_name, route, answer, run) => {
      let release = () => {};
      const held = new Promise<void>((resolve) => {
        release = resolve;
      });
      // Both accounts can see an agent with the same id.
      let agents = [apiAgent('agent-001', { name: 'account-a' })];
      const server = fakeServer({
        ...baseRoutes([]),
        'GET /agents': () => ({ items: agents, nextCursor: null }),
        [route]: () =>
          held.then(() => {
            if (outcome === 'refused') throw new ApiError(500, { error: 'internal', message: 'refused' });
            return answer;
          }),
      });
      const notifyError = vi.fn();
      const store = createAgentStore({ request: server.request, notifyError });
      await store.load();
      const pending = run(store).catch(() => undefined);

      store.reset();
      agents = [apiAgent('agent-001', { name: 'account-b' })];
      await store.load();
      const before = store.getSnapshot();
      const calls = server.calls.length;
      release();
      await pending;

      expect(store.getSnapshot()).toBe(before);
      expect(server.calls).toHaveLength(calls);
      expect(notifyError).not.toHaveBeenCalled();
    });
  }
});
