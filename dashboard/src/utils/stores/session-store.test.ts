import { describe, expect, it, vi } from 'vitest';
import { ApiError } from '@/api/client';
import {
  canSeeAgent,
  createSessionStore,
  hasPermission,
  type BroadcastMessage,
  type SessionChannel,
  type SessionStoreEnv,
} from './session-store';

const userA = {
  id: 'usr_a',
  username: 'synthetic-a',
  displayName: null,
  role: 'viewer' as const,
  permissions: ['logs:read', 'account:read'],
  agentAccess: { all: false, agentIds: ['agt_1'] },
};
const userB = { ...userA, id: 'usr_b', username: 'synthetic-b', agentAccess: { all: false, agentIds: ['agt_2'] } };

const session = (user: typeof userA) => ({
  id: `ses_${user.id}`,
  current: true,
  createdAt: '2026-01-01T00:00:00Z',
  lastSeenAt: '2026-01-01T00:00:00Z',
  expiresAt: '2026-01-02T00:00:00Z',
  userAgent: null,
  user,
});

type Handler = (method: string, path: string, body: unknown) => unknown;

function pairedChannels(): [SessionChannel, SessionChannel] {
  const handlers: Array<((m: BroadcastMessage) => void) | null> = [null, null];
  const make = (self: number): SessionChannel => ({
    post: (message) => handlers[1 - self]?.(message),
    listen: (handler) => {
      handlers[self] = handler;
    },
  });
  return [make(0), make(1)];
}

function setup(handler: Handler, channel: SessionChannel | null = null) {
  const resets: number[] = [];
  const namespaces: Array<string | null> = [];
  const env: SessionStoreEnv = {
    request: (async (method: string, path: string, body?: unknown) => handler(method, path, body)) as SessionStoreEnv['request'],
    resetClientState: () => {
      resets.push(Date.now());
    },
    setDataNamespace: (id) => namespaces.push(id),
    channel,
  };
  return { store: createSessionStore(env), resets, namespaces };
}

const fail = (status: number, error: string) => {
  throw new ApiError(status, { error, message: error, requestId: 'r' });
};

describe('session store', () => {
  it('reads the current session and names the data owner', async () => {
    const { store, namespaces } = setup(() => session(userA));
    await store.ensure();
    expect(store.getSnapshot()).toMatchObject({ status: 'signed-in', user: { id: 'usr_a' } });
    expect(namespaces).toEqual(['usr_a']);
  });

  it('reports signed-out on 401 and setup on setup_required', async () => {
    expect((await setup(() => fail(401, 'unauthorized')).store.load()).status).toBe('signed-out');
    expect((await setup(() => fail(403, 'setup_required')).store.load()).status).toBe('setup-required');
    expect((await setup(() => fail(0, 'network_error')).store.load()).status).toBe('unreachable');
  });

  it('returns the second-factor challenge without a session', async () => {
    const { store } = setup((method, path) => {
      if (method === 'POST' && path === '/sessions') {
        return { secondFactor: 'required', methods: ['totp', 'recoveryCode'], expiresAt: '2026-01-01T00:05:00Z' };
      }
      if (path === '/sessions/second-factor') return session(userA);
      return fail(401, 'unauthorized');
    });
    const result = await store.signIn('synthetic-a', 'synthetic-password');
    expect(result.kind).toBe('second-factor');
    expect(store.getSnapshot().status).not.toBe('signed-in');
    await store.completeSecondFactor({ totpCode: '123456' });
    expect(store.getSnapshot().user?.id).toBe('usr_a');
  });

  it('clears client state on sign-out and on a lost session', async () => {
    const { store, resets, namespaces } = setup((method) => (method === 'DELETE' ? undefined : session(userA)));
    await store.load();
    await store.signOut();
    expect(store.getSnapshot()).toMatchObject({ status: 'signed-out', user: null, reason: 'signed-out' });
    expect(resets).toHaveLength(1);
    expect(namespaces.at(-1)).toBeNull();

    await store.load();
    await store.lost();
    expect(store.getSnapshot().reason).toBe('expired');
    expect(resets).toHaveLength(2);
  });

  it('clears client state when another user signs in', async () => {
    let current = userA;
    const { store, resets } = setup(() => session(current));
    await store.load();
    current = userB;
    await store.load();
    expect(store.getSnapshot().user?.id).toBe('usr_b');
    expect(resets).toHaveLength(1);
  });

  it('clears this browser but says so when the server did not end the session', async () => {
    let answer: () => unknown = () => fail(0, 'network_error');
    const { store, resets, namespaces } = setup((method) => (method === 'DELETE' ? answer() : session(userA)));
    await store.load();
    await store.signOut();
    expect(store.getSnapshot()).toMatchObject({ status: 'signed-out', user: null, reason: 'sign-out-failed' });
    expect(resets).toHaveLength(1);
    expect(namespaces.at(-1)).toBeNull();

    answer = () => fail(503, 'unavailable');
    await store.signOut();
    expect(store.getSnapshot().reason).toBe('sign-out-failed');

    answer = () => undefined;
    await store.signOut();
    expect(store.getSnapshot()).toMatchObject({ status: 'signed-out', reason: 'signed-out' });
  });

  it('counts a session the server already ended as signed out', async () => {
    const { store } = setup((method) => (method === 'DELETE' ? fail(401, 'unauthorized') : session(userA)));
    await store.load();
    await store.signOut();
    expect(store.getSnapshot().reason).toBe('signed-out');
  });

  it('signs out every tab when one tab signs out', async () => {
    const [one, two] = pairedChannels();
    const a = setup((method) => (method === 'DELETE' ? undefined : session(userA)), one);
    const b = setup(() => session(userA), two);
    await a.store.load();
    await b.store.load();
    await a.store.signOut();
    await vi.waitFor(() => expect(b.store.getSnapshot().status).toBe('signed-out'));
    expect(b.store.getSnapshot().reason).toBe('other-tab');
    expect(b.resets).toHaveLength(1);
  });
});

describe('permissions', () => {
  it('follows the session, admins hold everything', () => {
    expect(hasPermission(userA, 'logs:read')).toBe(true);
    expect(hasPermission(userA, 'agents:write')).toBe(false);
    expect(hasPermission({ ...userA, role: 'admin' }, 'agents:write')).toBe(true);
    expect(hasPermission(null, 'logs:read')).toBe(false);
    expect(canSeeAgent(userA, 'agt_1')).toBe(true);
    expect(canSeeAgent(userA, 'agt_2')).toBe(false);
    expect(canSeeAgent({ ...userA, agentAccess: { all: true, agentIds: [] } }, 'agt_2')).toBe(true);
  });
});
