// The agent list for every screen, from the v1 agent store. Loaded once the
// user is signed in; Providers remounts per user, so each user starts empty.
import React, { createContext, useCallback, useContext, useMemo, useSyncExternalStore } from 'react';
import { useMountEffect } from '@/hooks/useMountEffect';
import { useSession } from '@/hooks/useSession';
import type { Agent } from '../types/agent';
import { toast } from '@/utils/toast';
import { agentStore, type AgentSnapshot, type AgentStore } from '../stores/agent-store';

interface AgentContextType {
  agents: Agent[];
  selectedAgent: Agent | null;
  selectAgent: (id: string) => void;
  refreshAgents: () => Promise<void>;
  /** Reads the server's last health check; true when the agent is online. */
  checkAgentStatus: (id: string, signal?: AbortSignal) => Promise<boolean>;
  snapshot: AgentSnapshot;
  store: AgentStore;
}

const AgentContext = createContext<AgentContextType | undefined>(undefined);

export function AgentProvider({ children, store = agentStore }: { children: React.ReactNode; store?: AgentStore }) {
  const { user } = useSession();
  const userId = user?.id ?? null;
  const snapshot = useSyncExternalStore(store.subscribe, store.getSnapshot, store.getSnapshot);

  useMountEffect(() => {
    if (!userId) return;
    store.setUser(userId);
    void store.load();
  });

  const refreshAgents = useCallback(() => store.refreshAll(), [store]);

  const selectAgent = useCallback(
    (id: string) => {
      store.setSelectedAgentId(id);
      const agent = store.getAgentById(id);
      if (agent) toast.success('Agent selected', { description: `Switched to ${agent.name}` });
    },
    [store],
  );

  const checkAgentStatus = useCallback(
    async (id: string, signal?: AbortSignal) => {
      const result = await store.fetchHealth(id);
      if (signal?.aborted) return false;
      return result?.status === 'online';
    },
    [store],
  );

  const selectedAgent = useMemo(
    () => snapshot.agents.find((a) => a.id === snapshot.selectedId) ?? snapshot.agents[0] ?? null,
    [snapshot.agents, snapshot.selectedId],
  );

  const value = useMemo(
    () => ({
      agents: snapshot.agents,
      selectedAgent,
      selectAgent,
      refreshAgents,
      checkAgentStatus,
      snapshot,
      store,
    }),
    [snapshot, selectedAgent, selectAgent, refreshAgents, checkAgentStatus, store],
  );

  return <AgentContext.Provider value={value}>{children}</AgentContext.Provider>;
}

export function useAgents() {
  const context = useContext(AgentContext);
  if (!context) {
    throw new Error('useAgents must be used within an AgentProvider');
  }
  return context;
}
