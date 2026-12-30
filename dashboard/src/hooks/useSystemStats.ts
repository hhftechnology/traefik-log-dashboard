// The selected agent's host resources from the v1 system operation
// (getAgentSystem), read every 15 seconds while the tab is visible. The
// states the system section shows come from here: loading, the answer
// (which may say monitoring is disabled, #183), or a typed error (denied,
// agent unreachable).
import { useState, useEffect, useMemo } from 'react'; // eslint-disable-line no-restricted-syntax
import { api, ApiError, type Schemas } from '@/api/client';
import { useAgents } from '@/utils/contexts/AgentContext';
import { demoSystemStats } from '@/utils/demo-system';
import { useTabVisibility } from './useTabVisibility';

export type AgentSystem = Schemas['AgentSystem'];

export interface SystemStatsState {
  agentId: string | null;
  data: AgentSystem | null;
  error: ApiError | null;
  loading: boolean;
}

export const SYSTEM_REFRESH_MS = 15_000;

export function useSystemStats(demoMode: boolean): SystemStatsState {
  const { selectedAgent } = useAgents();
  const demo = useMemo(() => (demoMode ? demoSystemStats() : null), [demoMode]);
  const agentId = demoMode ? null : (selectedAgent?.id ?? null);
  const isTabVisible = useTabVisibility();
  const [state, setState] = useState<SystemStatsState>({ agentId: null, data: null, error: null, loading: false });

  // eslint-disable-next-line no-restricted-syntax -- polls per agent and stops when the tab is hidden
  useEffect(() => {
    if (!agentId || !isTabVisible) return;
    const controller = new AbortController();
    let timer: ReturnType<typeof setTimeout> | null = null;

    const read = async () => {
      try {
        const data = await api<AgentSystem>('GET', `/agents/${encodeURIComponent(agentId)}/system`, undefined, {
          signal: controller.signal,
        });
        setState({ agentId, data, error: null, loading: false });
      } catch (error) {
        if (controller.signal.aborted) return;
        const apiError = error instanceof ApiError ? error : new ApiError(0, null);
        setState((previous) => ({ agentId, data: previous.agentId === agentId ? previous.data : null, error: apiError, loading: false }));
        // Denied and unknown agents do not change by asking again.
        if (apiError.status === 401 || apiError.status === 403 || apiError.status === 404) return;
      }
      if (!controller.signal.aborted) timer = setTimeout(read, SYSTEM_REFRESH_MS);
    };

    void read();
    return () => {
      controller.abort();
      if (timer) clearTimeout(timer);
    };
  }, [agentId, isTabVisible]);

  if (demo) return demo;
  // Another agent's answer is never shown for this one.
  return state.agentId === agentId ? state : { agentId, data: null, error: null, loading: agentId !== null };
}
