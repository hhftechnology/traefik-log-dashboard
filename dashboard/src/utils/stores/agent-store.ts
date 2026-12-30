// The agents the signed-in user may see, read and changed through the v1 API
// (listAgents, createAgent, updateAgent, deleteAgent, bulkAgents,
// importAgents, exportAgents, the health operations and the user's agent
// selection).
//
// - Nothing is listed that the server did not return: an empty list stays
//   empty, with no default agent (#222).
// - Edits and deletes show at once and roll back, with a toast, when the
//   server refuses them.
// - Agent tokens are write-only. The API never returns one, and nothing here
//   stores, logs or exports one.
// - One auto-refresh interval is owned here (#209). Screens that want it
//   call watchAutoRefresh() and release it on unmount; the interval stops
//   when the last one does. The on/off choice is kept per user.
import { ApiError, api, errorText, type RequestOptions } from '@/api/client';
import type {
  Agent,
  ApiAgent,
  ApiAgentBulkResult,
  ApiAgentCreate,
  ApiAgentExport,
  ApiAgentHealth,
  ApiAgentImportRequest,
  ApiAgentImportResult,
  ApiAgentUpdate,
  ApiHealthReady,
} from '../types/agent';

export const AUTO_REFRESH_MS = 5 * 60 * 1000;
const PAGE_SIZE = 500;
const MAX_PAGES = 20;
const AUTO_REFRESH_KEY = 'tld-agent-auto-refresh:';

type Method = 'GET' | 'POST' | 'PUT' | 'PATCH' | 'DELETE';
export type AgentRequest = <T>(method: Method, path: string, body?: unknown, options?: RequestOptions) => Promise<T>;

export interface AgentStoreEnv {
  request: AgentRequest;
  notifyError: (title: string, description: string) => void;
  storage?: Pick<Storage, 'getItem' | 'setItem' | 'removeItem'>;
  setInterval?: (handler: () => void, ms: number) => unknown;
  clearInterval?: (handle: unknown) => void;
  now?: () => number;
}

export type AgentLoadState = 'idle' | 'loading' | 'ready' | 'error' | 'denied';

export interface AgentSnapshot {
  state: AgentLoadState;
  agents: Agent[];
  error: unknown;
  selectedId: string | null;
  /** Agents come only from environment variables (agents_env_only). */
  envOnly: boolean;
  health: Record<string, ApiAgentHealth>;
  checking: Record<string, boolean>;
  readiness: ApiHealthReady | null;
  autoRefresh: boolean;
  lastRefreshAt: number | null;
}

export type AgentFormValues = {
  name: string;
  url: string;
  description: string;
  enabled: boolean;
  /** A new token; null removes the stored one; undefined keeps it. */
  token?: string | null;
};

const empty: AgentSnapshot = {
  state: 'idle',
  agents: [],
  error: null,
  selectedId: null,
  envOnly: false,
  health: {},
  checking: {},
  readiness: null,
  autoRefresh: false,
  lastRefreshAt: null,
};

/** The selector's simple status for an API status. */
function simpleStatus(status: ApiAgent['status']): Agent['status'] {
  if (status === 'online') return 'online';
  if (status === 'offline' || status === 'unauthorized') return 'offline';
  return undefined;
}

export function toUiAgent(agent: ApiAgent, index: number): Agent {
  return {
    id: agent.id,
    name: agent.name,
    url: agent.url,
    source: agent.source === 'environment' ? 'env' : 'user',
    enabled: agent.enabled,
    tokenSet: agent.tokenSet,
    health: agent.status,
    lastCheckedAt: agent.lastCheckedAt,
    status: simpleStatus(agent.status),
    number: index + 1,
    location: 'on-site',
    description: agent.description ?? undefined,
  };
}

function renumber(agents: Agent[]): Agent[] {
  return agents.map((agent, index) => (agent.number === index + 1 ? agent : { ...agent, number: index + 1 }));
}

/** An export carries names, URLs, enabled and descriptions, never a token. */
export function sanitizeExport(doc: ApiAgentExport): ApiAgentExport {
  return {
    format: 'v4',
    exportedAt: doc.exportedAt,
    agents: doc.agents.map((a) => ({
      name: a.name,
      url: a.url,
      enabled: a.enabled,
      description: a.description ?? null,
    })),
  };
}

export function createAgentStore(env: AgentStoreEnv) {
  const setIntervalFn = env.setInterval ?? ((handler: () => void, ms: number) => globalThis.setInterval(handler, ms));
  const clearIntervalFn =
    env.clearInterval ?? ((handle: unknown) => globalThis.clearInterval(handle as ReturnType<typeof setInterval>));
  const now = env.now ?? (() => Date.now());

  let snapshot: AgentSnapshot = empty;
  let userId: string | null = null;
  // Goes up on reset. Every answer that arrives for an older generation
  // belongs to the last user and is dropped.
  let generation = 0;
  let watchers = 0;
  let timer: unknown = null;
  const listeners = new Set<() => void>();

  const set = (patch: Partial<AgentSnapshot>) => {
    snapshot = { ...snapshot, ...patch };
    for (const listener of listeners) listener();
  };

  const prefKey = () => (userId ? `${AUTO_REFRESH_KEY}${userId}` : null);

  const readPref = (): boolean => {
    const key = prefKey();
    if (!key || !env.storage) return false;
    try {
      return env.storage.getItem(key) === '1';
    } catch {
      return false;
    }
  };

  const writePref = (on: boolean) => {
    const key = prefKey();
    if (!key || !env.storage) return;
    try {
      env.storage.setItem(key, on ? '1' : '0');
    } catch {
      // Storage can be unavailable; the choice then lasts for this page only.
    }
  };

  async function listAll(): Promise<ApiAgent[]> {
    const items: ApiAgent[] = [];
    const seen = new Set<string>();
    let cursor: string | null = null;
    for (let page = 0; page < MAX_PAGES; page += 1) {
      const query: string = cursor ? `?limit=${PAGE_SIZE}&cursor=${encodeURIComponent(cursor)}` : `?limit=${PAGE_SIZE}`;
      const result: { items: ApiAgent[]; nextCursor: string | null } = await env.request('GET', `/agents${query}`);
      let added = 0;
      for (const item of result.items) {
        if (!seen.has(item.id)) {
          seen.add(item.id);
          items.push(item);
          added += 1;
        }
      }
      if (!result.nextCursor || result.nextCursor === cursor || added === 0) break;
      cursor = result.nextCursor;
    }
    return items;
  }

  async function readEnvOnly(): Promise<boolean> {
    try {
      const settings = await env.request<{ agentsManagedByEnvironment?: boolean }>('GET', '/settings/client', undefined, {
        public: true,
      });
      return settings.agentsManagedByEnvironment === true;
    } catch {
      return snapshot.envOnly;
    }
  }

  async function readSelection(agents: Agent[]): Promise<string | null> {
    const current = snapshot.selectedId;
    if (current && agents.some((a) => a.id === current)) return current;
    try {
      const selection = await env.request<{ agentIds: string[] }>('GET', '/me/agent-selection');
      const chosen = selection.agentIds.find((id) => agents.some((a) => a.id === id));
      if (chosen) return chosen;
    } catch {
      // No selection to read; fall back to the first agent.
    }
    return agents[0]?.id ?? null;
  }

  /** Reads the list again. The first load shows loading; later ones keep the list on screen. */
  async function load(): Promise<void> {
    const mine = generation;
    if (snapshot.state !== 'ready') set({ state: 'loading', error: null });
    try {
      const [items, envOnly] = await Promise.all([listAll(), readEnvOnly()]);
      if (mine !== generation) return;
      const agents = items.map(toUiAgent);
      const selectedId = await readSelection(agents);
      if (mine !== generation) return;
      set({ state: 'ready', agents, envOnly, selectedId, error: null, lastRefreshAt: now() });
    } catch (error) {
      if (mine !== generation) return;
      if (error instanceof ApiError && error.status === 403) {
        set({ state: 'denied', agents: [], error });
      } else if (snapshot.state === 'ready') {
        set({ error });
      } else {
        set({ state: 'error', error });
      }
    }
  }

  async function loadHealth(): Promise<void> {
    const mine = generation;
    const ids = snapshot.agents.filter((a) => a.enabled !== false).map((a) => a.id);
    const results = await Promise.allSettled(
      ids.map((id) => env.request<ApiAgentHealth>('GET', `/agents/${encodeURIComponent(id)}/health`)),
    );
    let readiness: ApiHealthReady | null = snapshot.readiness;
    try {
      readiness = await env.request<ApiHealthReady>('GET', '/health/ready', undefined, { public: true });
    } catch {
      // A 503 means the server is not ready; the agent counts stay as last read.
    }
    if (mine !== generation) return;
    const health = { ...snapshot.health };
    results.forEach((result, i) => {
      if (result.status === 'fulfilled') health[ids[i]] = result.value;
    });
    set({ health, readiness });
  }

  function applyHealth(id: string, result: ApiAgentHealth) {
    set({
      health: { ...snapshot.health, [id]: result },
      agents: snapshot.agents.map((a) =>
        a.id === id ? { ...a, health: result.status, status: simpleStatus(result.status), lastCheckedAt: result.checkedAt } : a,
      ),
    });
  }

  function arm() {
    if (timer !== null || watchers === 0 || !snapshot.autoRefresh) return;
    timer = setIntervalFn(() => {
      void store.refreshAll();
    }, AUTO_REFRESH_MS);
  }

  function disarm() {
    if (timer === null) return;
    clearIntervalFn(timer);
    timer = null;
  }

  const store = {
    subscribe(listener: () => void): () => void {
      listeners.add(listener);
      return () => {
        listeners.delete(listener);
      };
    },

    getSnapshot(): AgentSnapshot {
      return snapshot;
    },

    /** Who is signed in: their saved auto-refresh choice applies from now on. */
    setUser(id: string | null) {
      userId = id;
      disarm();
      set({ autoRefresh: readPref() });
      arm();
    },

    load,
    loadHealth,

    async refreshAll(): Promise<void> {
      await load();
      if (snapshot.state === 'ready') await loadHealth();
    },

    getAgents(): Agent[] {
      return snapshot.agents;
    },

    getAgentById(id: string): Agent | null {
      return snapshot.agents.find((a) => a.id === id) ?? null;
    },

    getSelectedAgent(): Agent | null {
      return store.getAgentById(snapshot.selectedId ?? '') ?? snapshot.agents[0] ?? null;
    },

    getSelectedAgentId(): string | null {
      return snapshot.selectedId;
    },

    setSelectedAgentId(id: string | null) {
      set({ selectedId: id });
      env.request('PUT', '/me/agent-selection', { agentIds: id ? [id] : [] }).catch(() => {
        // The selection is a convenience; this page keeps it either way.
      });
    },

    async create(values: AgentFormValues): Promise<Agent> {
      const body: ApiAgentCreate = {
        name: values.name,
        url: values.url,
        enabled: values.enabled,
        description: values.description === '' ? null : values.description,
      };
      if (values.token) body.token = values.token;
      const mine = generation;
      const created = await env.request<ApiAgent>('POST', '/agents', body);
      if (mine !== generation) return toUiAgent(created, 0);
      const agents = renumber([...snapshot.agents, toUiAgent(created, snapshot.agents.length)]);
      set({ agents, selectedId: snapshot.selectedId ?? created.id });
      return agents[agents.length - 1];
    },

    /** Shows the change at once; puts the agent back if the server refuses it. */
    async update(id: string, values: Partial<AgentFormValues>): Promise<Agent> {
      const existing = snapshot.agents.find((a) => a.id === id);
      if (!existing) throw new ApiError(404, { error: 'not_found', message: 'Agent not found.' });
      const body: ApiAgentUpdate = {};
      if (values.name !== undefined) body.name = values.name;
      if (values.url !== undefined) body.url = values.url;
      if (values.enabled !== undefined) body.enabled = values.enabled;
      if (values.description !== undefined) body.description = values.description === '' ? null : values.description;
      if (values.token !== undefined) body.token = values.token;

      const optimistic: Agent = {
        ...existing,
        ...(body.name !== undefined ? { name: body.name } : null),
        ...(body.url !== undefined ? { url: body.url } : null),
        ...(body.enabled !== undefined ? { enabled: body.enabled } : null),
        ...(body.description !== undefined ? { description: body.description ?? undefined } : null),
        ...(body.token !== undefined ? { tokenSet: body.token !== null } : null),
      };
      const mine = generation;
      set({ agents: snapshot.agents.map((a) => (a.id === id ? optimistic : a)) });
      try {
        const saved = await env.request<ApiAgent>('PATCH', `/agents/${encodeURIComponent(id)}`, body);
        if (mine !== generation) return optimistic;
        const agents = snapshot.agents.map((a, i) => (a.id === id ? toUiAgent(saved, i) : a));
        set({ agents });
        return agents.find((a) => a.id === id) ?? optimistic;
      } catch (error) {
        if (mine !== generation) throw error;
        set({ agents: snapshot.agents.map((a) => (a.id === id ? existing : a)) });
        env.notifyError(`Couldn’t save “${existing.name}”`, errorText(error));
        throw error;
      }
    },

    /** Removes it at once; puts it back if the server refuses. */
    async remove(id: string): Promise<void> {
      const index = snapshot.agents.findIndex((a) => a.id === id);
      if (index === -1) return;
      const existing = snapshot.agents[index];
      const selectedBefore = snapshot.selectedId;
      const mine = generation;
      const remaining = renumber(snapshot.agents.filter((a) => a.id !== id));
      set({
        agents: remaining,
        selectedId: selectedBefore === id ? (remaining[0]?.id ?? null) : selectedBefore,
      });
      try {
        await env.request('DELETE', `/agents/${encodeURIComponent(id)}`);
        if (mine !== generation) return;
        const health = { ...snapshot.health };
        delete health[id];
        set({ health });
      } catch (error) {
        if (mine !== generation) throw error;
        const restored = [...snapshot.agents];
        restored.splice(Math.min(index, restored.length), 0, existing);
        set({ agents: renumber(restored), selectedId: selectedBefore });
        env.notifyError(`Couldn’t delete “${existing.name}”`, errorText(error));
        throw error;
      }
    },

    async bulk(action: 'enable' | 'disable' | 'delete', agentIds: string[]): Promise<ApiAgentBulkResult> {
      const mine = generation;
      const result = await env.request<ApiAgentBulkResult>('POST', '/agents/bulk', { action, agentIds });
      if (mine === generation) await load();
      return result;
    },

    async exportAgents(): Promise<ApiAgentExport> {
      return sanitizeExport(await env.request<ApiAgentExport>('GET', '/agents/export'));
    },

    /** What the import would do; the server writes nothing (dryRun). */
    async previewImport(request: Pick<ApiAgentImportRequest, 'format' | 'agents'>): Promise<ApiAgentImportResult> {
      return env.request<ApiAgentImportResult>('POST', '/agents/import', { ...request, onConflict: 'skip', dryRun: true });
    },

    async applyImport(request: Pick<ApiAgentImportRequest, 'format' | 'agents' | 'onConflict'>): Promise<ApiAgentImportResult> {
      const mine = generation;
      const result = await env.request<ApiAgentImportResult>('POST', '/agents/import', { ...request, dryRun: false });
      if (mine === generation) await load();
      return result;
    },

    /** The server's last check for one agent. Cheap and not rate limited. */
    async fetchHealth(id: string): Promise<ApiAgentHealth | null> {
      const mine = generation;
      try {
        const result = await env.request<ApiAgentHealth>('GET', `/agents/${encodeURIComponent(id)}/health`);
        if (mine !== generation) return null;
        applyHealth(id, result);
        return result;
      } catch {
        return null;
      }
    },

    /** Asks the server to check the agent now (rate limited per agent). */
    async checkNow(id: string): Promise<ApiAgentHealth | null> {
      const mine = generation;
      set({ checking: { ...snapshot.checking, [id]: true } });
      try {
        const result = await env.request<ApiAgentHealth>('POST', `/agents/${encodeURIComponent(id)}/health/check`);
        if (mine !== generation) return null;
        applyHealth(id, result);
        return result;
      } catch (error) {
        if (mine !== generation) return null;
        const name = store.getAgentById(id)?.name ?? id;
        env.notifyError(`Couldn’t check “${name}”`, errorText(error));
        return null;
      } finally {
        if (mine === generation) set({ checking: { ...snapshot.checking, [id]: false } });
      }
    },

    setAutoRefresh(on: boolean) {
      writePref(on);
      set({ autoRefresh: on });
      if (on) arm();
      else disarm();
    },

    /** A screen that shows agent health holds this while mounted. */
    watchAutoRefresh(): () => void {
      watchers += 1;
      arm();
      let released = false;
      return () => {
        if (released) return;
        released = true;
        watchers = Math.max(0, watchers - 1);
        if (watchers === 0) disarm();
      };
    },

    /** Sign-out and account change: forget everything about the last user. */
    reset() {
      generation += 1;
      disarm();
      watchers = 0;
      userId = null;
      snapshot = empty;
      for (const listener of listeners) listener();
    },
  };

  return store;
}

export type AgentStore = ReturnType<typeof createAgentStore>;

function browserStorage(): Storage | undefined {
  try {
    return typeof localStorage === 'undefined' ? undefined : localStorage;
  } catch {
    return undefined;
  }
}

export const agentStore = createAgentStore({
  request: api,
  // Loaded on first use, so the stores stay importable in plain Node tests
  // (the session store reaches this file through client-reset).
  notifyError: (title, description) => {
    void import('@/utils/toast').then(({ toast }) => toast.error(title, { description }));
  },
  storage: browserStorage(),
});
