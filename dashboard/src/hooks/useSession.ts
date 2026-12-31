import { useSyncExternalStore } from 'react';
import { canSeeAgent, hasPermission, sessionStore, type SessionSnapshot } from '@/utils/stores/session-store';

export interface UseSession extends SessionSnapshot {
  /** Hides controls the user lacks; the server still enforces every call. */
  can: (permission: string) => boolean;
  canSeeAgent: (agentId: string) => boolean;
}

export function useSession(): UseSession {
  const store = sessionStore();
  const snapshot = useSyncExternalStore(store.subscribe, store.getSnapshot, store.getSnapshot);
  return {
    ...snapshot,
    can: (permission) => hasPermission(snapshot.user, permission),
    canSeeAgent: (agentId) => canSeeAgent(snapshot.user, agentId),
  };
}
