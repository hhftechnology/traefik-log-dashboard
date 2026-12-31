import { useSyncExternalStore } from 'react';
import { ServerOff } from 'lucide-react';
import { Banner } from '@/yads/components/Banner';
import { Card } from '@/yads/components/Card';
import { Icon } from '@/yads/components/Icon';
import { useNavigate } from '@tanstack/react-router';
import { Button } from '@/yads/components/Button';
import { useLogContext } from '@/utils/contexts/LogContext';
import { ErrorBoundary } from '@/components/ErrorBoundary';
import { DashboardShell } from '@/components/layout/DashboardShell';
import DashboardWithFilters from '@/components/dashboard/DashboardWithFilters';
import { useFilters } from '@/utils/contexts/FilterContext';
import { agentReachStore } from '@/utils/stores/agent-reach-store';

export default function DashboardPage() {
  const navigate = useNavigate();
  const { settings, updateSettings } = useFilters();
  const unreachable = useSyncExternalStore(agentReachStore.subscribe, agentReachStore.getUnreachable, agentReachStore.getUnreachable);
  const {
    logs,
    loading,
    error,
    connected,
    lastUpdate,
    isPaused,
    setIsPaused,
    agentId,
    agentName,
    dedupeDebug,
    isCatchingUp,
    isCached,
    resetAndLoadRecent,
  } = useLogContext();

  // Overview and traffic read the server's summaries, so they show even
  // while the live record stream is still connecting or has failed. Only a
  // missing agent stops the whole page.
  if (error && !connected && logs.length === 0 && error.includes('No agent selected or available')) {
    return (
      <DashboardShell title="Dashboard" showControls={false}>
        <div className="flex items-center justify-center h-96">
          <Card padding={4} className="mx-auto max-w-md items-center text-center">
            <Icon icon={ServerOff} size="x-large" className="text-content-danger" />
            <h2 className="text-xl font-semibold text-content-emphasized">No agents configured</h2>
            <p className="mb-2 text-content-subtle">
              There are no Traefik agents currently configured or available. Please configure an agent to start collecting logs.
            </p>
            <Button
              onClick={() => navigate({ to: '/settings/agents' })}
            >
              Configure agent
            </Button>
          </Card>
        </div>
      </DashboardShell>
    );
  }

  const liveNotice = loading && logs.length === 0
    ? (isCatchingUp ? 'Loading recent records for the live feed…' : 'Connecting to the agent for live records…')
    : error && !connected && logs.length === 0
      ? `Live records are unavailable: ${error}`
      : null;

  return (
    <DashboardShell
      title="Dashboard"
      connected={connected}
      agentUnreachable={agentId !== null && unreachable === agentId}
      lastUpdate={lastUpdate}
      isPaused={isPaused}
      onTogglePause={() => setIsPaused(!isPaused)}
      logsCount={logs.length}
      showControls={true}
      agentName={agentName}
      hideInternalTraffic={settings.hideInternalTraffic}
      onToggleHideInternalTraffic={() => {
        updateSettings({ hideInternalTraffic: !settings.hideInternalTraffic });
      }}
      onLoadRecent={resetAndLoadRecent}
      dedupeDebug={dedupeDebug}
    >
      {(liveNotice || isCatchingUp || isCached) && (
        <div role="status" className="mb-4">
          <Banner type={liveNotice && !loading ? 'warning' : 'info'} title={liveNotice ?? (isCatchingUp ? 'Loading earlier log records…' : 'Showing cached records while the live updates reconnect')} />
        </div>
      )}
      <ErrorBoundary>
        <DashboardWithFilters
          logs={logs}
          demoMode={false}
          agentId={agentId || undefined}
          agentName={agentName || undefined}
        />
      </ErrorBoundary>
    </DashboardShell>
  );
}
