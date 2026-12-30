// The signed-in user, held in one module-level store like the other stores.
//
// The session itself is an HTTP-only cookie the server sets (T09.2); this
// store keeps only what GET /sessions/current returns: the user, role,
// effective permissions and agent access. It never stores a password, token
// or session secret.
//
// Sign-out, a lost session (401 from any call) and an account change all run
// one resetClientState(), and a BroadcastChannel tells every other tab of the
// same app, so they drop their data too.
import {
  api,
  ApiError,
  onUnauthorized,
  type Session,
  type SessionUser,
  type SignInChallenge,
} from '@/api/client';
import { setLogNamespace } from './log-persistence';

export type SessionStatus = 'unknown' | 'signed-in' | 'signed-out' | 'setup-required' | 'unreachable';

export interface SessionSnapshot {
  status: SessionStatus;
  user: SessionUser | null;
  /** Why the user is signed out, for the sign-in page's message. */
  /**
   * 'sign-out-failed': this browser forgot the user, but the server did not
   * confirm that the session ended, so its cookie may still work.
   */
  reason: 'signed-out' | 'sign-out-failed' | 'expired' | 'other-tab' | null;
  error: ApiError | null;
}

export type SignInResult =
  | { kind: 'signed-in'; user: SessionUser }
  | { kind: 'second-factor'; challenge: SignInChallenge };

export type BroadcastMessage = { type: 'signed-out' } | { type: 'signed-in'; userId: string };

export interface SessionChannel {
  post(message: BroadcastMessage): void;
  listen(handler: (message: BroadcastMessage) => void): void;
}

export interface SessionStoreEnv {
  request: typeof api;
  /** Clears every client store and cache; runs on sign-out and account change. */
  resetClientState: () => Promise<void> | void;
  /** Called with the user id whose data may be cached, or null for none. */
  setDataNamespace: (userId: string | null) => void;
  channel: SessionChannel | null;
}

const initial: SessionSnapshot = { status: 'unknown', user: null, reason: null, error: null };

function isSession(body: unknown): body is Session {
  return typeof body === 'object' && body !== null && 'id' in body && 'current' in body;
}

export function createSessionStore(env: SessionStoreEnv) {
  const listeners = new Set<() => void>();
  let snapshot: SessionSnapshot = initial;
  let loading: Promise<SessionSnapshot> | null = null;
  // The user whose data the client may hold; survives sign-out so a second
  // sign-in as someone else is caught even if a reset was skipped.
  let dataOwner: string | null = null;

  const set = (next: SessionSnapshot) => {
    snapshot = next;
    for (const listener of listeners) listener();
  };

  async function adopt(user: SessionUser): Promise<void> {
    if (dataOwner !== null && dataOwner !== user.id) await env.resetClientState();
    dataOwner = user.id;
    env.setDataNamespace(user.id);
    set({ status: 'signed-in', user, reason: null, error: null });
  }

  async function signedOut(reason: SessionSnapshot['reason'], broadcast: boolean): Promise<void> {
    env.setDataNamespace(null);
    await env.resetClientState();
    dataOwner = null;
    set({ status: 'signed-out', user: null, reason, error: null });
    if (broadcast) env.channel?.post({ type: 'signed-out' });
  }

  async function load(): Promise<SessionSnapshot> {
    loading ??= (async () => {
      try {
        const session = await env.request<Session>('GET', '/sessions/current', undefined, { public: true });
        if (session.user) await adopt(session.user);
        else set({ status: 'signed-out', user: null, reason: null, error: null });
      } catch (error) {
        if (!(error instanceof ApiError)) throw error;
        if (error.status === 401) {
          if (snapshot.status === 'signed-in') await signedOut('expired', true);
          else {
            // A 401 also settles a sign-out the server had not confirmed.
            const reason = snapshot.reason === 'sign-out-failed' ? 'signed-out' : snapshot.reason;
            set({ status: 'signed-out', user: null, reason, error: null });
          }
        } else if (error.status === 403 && error.code === 'setup_required') {
          set({ status: 'setup-required', user: null, reason: null, error: null });
        } else {
          set({ ...snapshot, status: snapshot.status === 'signed-in' ? 'signed-in' : 'unreachable', error });
        }
      } finally {
        loading = null;
      }
      return snapshot;
    })();
    return loading;
  }

  env.channel?.listen((message) => {
    if (message.type === 'signed-out') {
      if (snapshot.status === 'signed-in') void signedOut('other-tab', false);
      return;
    }
    // Another tab signed in. The cookie is shared, so this tab now speaks as
    // that user: drop anything held for someone else and read the session.
    if (snapshot.user?.id !== message.userId) void load();
  });

  return {
    getSnapshot: () => snapshot,
    subscribe(listener: () => void) {
      listeners.add(listener);
      return () => {
        listeners.delete(listener);
      };
    },
    load,
    /** Loads the session once; later calls return the known state. */
    async ensure(): Promise<SessionSnapshot> {
      return snapshot.status === 'unknown' || snapshot.status === 'unreachable' ? load() : snapshot;
    },

    async signIn(username: string, password: string): Promise<SignInResult> {
      const body = await env.request<Session | SignInChallenge>(
        'POST',
        '/sessions',
        { username, password },
        { public: true },
      );
      if (isSession(body) && body.user) {
        await adopt(body.user);
        env.channel?.post({ type: 'signed-in', userId: body.user.id });
        return { kind: 'signed-in', user: body.user };
      }
      if (isSession(body)) {
        // A 201 without the user is allowed by the contract; read it.
        const after = await load();
        if (after.user) {
          env.channel?.post({ type: 'signed-in', userId: after.user.id });
          return { kind: 'signed-in', user: after.user };
        }
        throw new ApiError(401, { error: 'unauthorized', message: 'Sign-in did not start a session.' });
      }
      return { kind: 'second-factor', challenge: body as SignInChallenge };
    },

    async completeSecondFactor(code: { totpCode: string } | { recoveryCode: string }): Promise<SessionUser> {
      const session = await env.request<Session>('POST', '/sessions/second-factor', code, { public: true });
      const user = session.user ?? (await load()).user;
      if (!user) throw new ApiError(401, { error: 'sign_in_expired', message: 'Sign-in expired. Start again.' });
      await adopt(user);
      env.channel?.post({ type: 'signed-in', userId: user.id });
      return user;
    },

    /**
     * Ends the session. The client forgets everything whatever the server
     * says; reason tells whether the server confirmed. Call it again to
     * retry.
     */
    async signOut(): Promise<void> {
      let ended = true;
      try {
        await env.request('DELETE', '/sessions/current', undefined, { public: true });
      } catch (error) {
        // 401: the session had already ended.
        ended = error instanceof ApiError && error.status === 401;
      }
      await signedOut(ended ? 'signed-out' : 'sign-out-failed', true);
    },

    /** A 401 from an authenticated call: the session ended on the server. */
    async lost(): Promise<void> {
      if (snapshot.status === 'signed-in') await signedOut('expired', true);
    },

    /** After setup, the first administrator signs in like anyone else. */
    setupCompleted(): void {
      set({ status: 'signed-out', user: null, reason: null, error: null });
    },
  };
}

export type SessionStore = ReturnType<typeof createSessionStore>;

/** Whether the user holds a permission. The server still enforces it. */
export function hasPermission(user: SessionUser | null, permission: string): boolean {
  if (!user) return false;
  return user.role === 'admin' || user.permissions.includes(permission);
}

/** Whether the user may see an agent. The server still enforces it. */
export function canSeeAgent(user: SessionUser | null, agentId: string): boolean {
  if (!user) return false;
  return user.role === 'admin' || user.agentAccess.all || user.agentAccess.agentIds.includes(agentId);
}

export const SESSION_CHANNEL = 'tld-v4-session';

function browserChannel(): SessionChannel | null {
  if (typeof BroadcastChannel === 'undefined') return null;
  const channel = new BroadcastChannel(SESSION_CHANNEL);
  return {
    post: (message) => channel.postMessage(message),
    listen: (handler) => {
      channel.onmessage = (event: MessageEvent<BroadcastMessage>) => handler(event.data);
    },
  };
}

let browserStore: SessionStore | undefined;

export function sessionStore(): SessionStore {
  if (!browserStore) {
    const store = createSessionStore({
      request: api,
      resetClientState: () => import('./client-reset').then((m) => m.resetClientState()),
      setDataNamespace: setLogNamespace,
      channel: browserChannel(),
    });
    onUnauthorized(() => {
      void store.lost();
    });
    browserStore = store;
  }
  return browserStore;
}
