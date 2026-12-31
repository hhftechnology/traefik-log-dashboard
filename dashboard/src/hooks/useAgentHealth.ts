// Agent health for a screen that shows it. While mounted the screen holds
// the store's auto-refresh (one interval for the whole app, #209), and reads
// the agents and the server's last checks on mount. Unmounting releases the
// interval.
import { useAgents } from '@/utils/contexts/AgentContext';
import { useMountEffect } from './useMountEffect';

export function useAgentHealth() {
  const { snapshot, store } = useAgents();

  useMountEffect(() => {
    const release = store.watchAutoRefresh();
    void store.refreshAll();
    return release;
  });

  return {
    health: snapshot.health,
    checking: snapshot.checking,
    readiness: snapshot.readiness,
    autoRefresh: snapshot.autoRefresh,
    lastRefreshAt: snapshot.lastRefreshAt,
    setAutoRefresh: store.setAutoRefresh,
    checkNow: store.checkNow,
    refresh: store.refreshAll,
  };
}
