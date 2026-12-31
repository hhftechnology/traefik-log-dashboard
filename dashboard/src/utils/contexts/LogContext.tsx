// The live records of the dashboard, from the selected agent's v1 stream.
//
// LogProvider wraps the dashboard route only, so leaving the dashboard
// closes the stream. One LogStreamRunner is mounted at a time, keyed by user
// and agent: a switch unmounts the old one (aborting its stream) before the
// new one opens, so there is never more than one stream open. Records and
// cursors stay in the log store, so coming back resumes where it stopped.
import React, { createContext, useCallback, useContext, useMemo, useSyncExternalStore } from 'react';
import type { StreamStatus } from '@/api/log-stream';
import { errorText } from '@/api/client';
import { useLogStream, useStreamWanted } from '@/hooks/useLogStream';
import { useMountEffect } from '@/hooks/useMountEffect';
import { useSession } from '@/hooks/useSession';
import { useAgents } from '@/utils/contexts/AgentContext';
import { useConfig } from '@/utils/contexts/ConfigContext';
import { logStore } from '@/utils/stores/log-store';
import { clearLogsFromIDB } from '@/utils/stores/log-persistence';
import { tablePrefsStore } from '@/utils/stores/table-prefs-store';
import { selectionStore } from '@/utils/stores/selection-store';
import type { GapNotice } from '@/utils/utils/log-cursor';
import type { StreamLog } from '@/utils/utils/log-utils';

export const NO_AGENT_ERROR = 'No agent selected or available';

interface LogContextType {
  logs: StreamLog[];
  loading: boolean;
  error: string | null;
  connected: boolean;
  lastUpdate: Date | null;
  isPaused: boolean;
  setIsPaused: (paused: boolean) => void;
  agentId: string | null;
  agentName: string | null;
  /** v3's dedupe counter; the v1 stream has none. */
  dedupeDebug: null;
  isCatchingUp: boolean;
  isCached: boolean;
  resetAndLoadRecent: () => void;
  /** Records the stream delivered for this agent since it was opened. */
  received: number;
  /** Records held back while paused. */
  pending: number;
  gaps: GapNotice[];
  status: StreamStatus;
  /** How many records the view keeps, and the user's way to change it. */
  limit: number;
  setLimit: (limit: number) => void;
}

const LogContext = createContext<LogContextType | undefined>(undefined);

function statusError(status: StreamStatus): string | null {
  if (status.state === 'stopped') {
    if (status.reason === 'revoked') return 'Your access to this agent’s logs ended.';
    if (status.error?.status === 403) return 'You don’t have access to this agent’s logs.';
    if (status.error) return errorText(status.error);
    return 'The log stream stopped.';
  }
  if (status.state === 'retrying' && status.error) {
    if (status.error.code === 'agent_unreachable') return 'The agent can’t be reached. Retrying…';
    return `${errorText(status.error)} Retrying…`;
  }
  return null;
}

/** Shows one agent's buffer at the chosen limit; keyed, so it runs on change only. */
function AgentView({ agentId, limit }: { agentId: string | null; limit: number }) {
  useMountEffect(() => {
    logStore.setLimit(limit);
    logStore.select(agentId);
    // A pick made for one agent means nothing for another (D#184).
    selectionStore.setAgent(agentId);
  });
  return null;
}

function LogStreamRunner({ agentId }: { agentId: string }) {
  useLogStream({ agentId });
  return null;
}

export function LogProvider({ children }: { children: React.ReactNode }) {
  const { selectedAgent } = useAgents();
  const { config } = useConfig();
  const userId = useSession().user?.id ?? null;
  const wanted = useStreamWanted();
  const state = useSyncExternalStore(logStore.subscribe, logStore.getState, logStore.getState);
  const prefs = tablePrefsStore();
  useSyncExternalStore(prefs.subscribe, prefs.getVersion, prefs.getVersion);

  const agentId = selectedAgent?.id ?? null;
  const limit = prefs.getLogPrefs(userId).rowLimit ?? Math.max(1, config.maxLogsDisplay);

  const setIsPaused = useCallback((paused: boolean) => logStore.setPaused(paused), []);
  const setLimit = useCallback(
    (next: number) => {
      if (userId) prefs.setLogPrefs(userId, { rowLimit: next });
    },
    [prefs, userId],
  );
  const resetAndLoadRecent = useCallback(() => {
    if (!agentId) return;
    void clearLogsFromIDB(agentId);
    logStore.reset(agentId);
  }, [agentId]);

  const value = useMemo<LogContextType>(() => {
    const own = state.agentId === agentId;
    const status: StreamStatus = own ? state.status : { state: 'connecting' };
    return {
      logs: own ? state.logs : [],
      // Only until the first stream has an outcome, so neither a reconnect nor
      // an agent switch brings the full-page loader back (it would reset the tab).
      loading: agentId !== null && !state.everSettled && (!own || (!state.settled && state.logs.length === 0)),
      error: agentId === null ? NO_AGENT_ERROR : statusError(status),
      connected: status.state === 'open',
      lastUpdate: own ? state.lastUpdate : null,
      isPaused: state.paused,
      setIsPaused,
      agentId,
      agentName: selectedAgent?.name ?? null,
      dedupeDebug: null,
      isCatchingUp: false,
      isCached: own && state.isCached,
      resetAndLoadRecent,
      received: own ? state.received : 0,
      pending: own ? state.pending : 0,
      gaps: own ? state.gaps : [],
      status,
      limit,
      setLimit,
    };
  }, [state, agentId, selectedAgent?.name, setIsPaused, resetAndLoadRecent, limit, setLimit]);

  return (
    <LogContext.Provider value={value}>
      <AgentView key={`${agentId}:${limit}`} agentId={agentId} limit={limit} />
      {/* "Load recent" bumps resets, so the runner reads the most recent records again. */}
      {agentId && userId && wanted && <LogStreamRunner key={`${userId}:${agentId}:${state.resets}`} agentId={agentId} />}
      {children}
    </LogContext.Provider>
  );
}

export function useLogContext(): LogContextType {
  const context = useContext(LogContext);
  if (!context) {
    throw new Error('useLogContext must be used within a LogProvider');
  }
  return context;
}

/** The stream's state where a LogProvider is above, or undefined (the demo page). */
export function useOptionalLogContext(): LogContextType | undefined {
  return useContext(LogContext);
}
