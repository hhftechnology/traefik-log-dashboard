'use client';

import { AppShell } from '@/yads/components/AppShell';
import { DashboardSidebar } from './DashboardSidebar';
import { DashboardHeader } from './DashboardHeader';
import { MigrationNotice } from './MigrationNotice';

interface DashboardShellProps {
  children: React.ReactNode;
  title?: string;
  connected?: boolean;
  agentUnreachable?: boolean;
  lastUpdate?: Date | null;
  isPaused?: boolean;
  onTogglePause?: () => void;
  logsCount?: number;
  showControls?: boolean;
  agentName?: string | null;
  hideInternalTraffic?: boolean;
  onToggleHideInternalTraffic?: () => void;
  onLoadRecent?: () => void;
  dedupeDebug?: {
    received: number;
    kept: number;
    dropped: number;
    dropRate: number;
  } | null;
}

export function DashboardShell({
  children,
  title,
  connected,
  agentUnreachable,
  lastUpdate,
  isPaused,
  onTogglePause,
  logsCount,
  showControls = false,
  agentName,
  hideInternalTraffic,
  onToggleHideInternalTraffic,
  onLoadRecent,
  dedupeDebug,
}: DashboardShellProps) {
  return (
    <AppShell>
      <DashboardSidebar />
      <AppShell.Page>
        <DashboardHeader
          title={title}
          connected={connected}
          agentUnreachable={agentUnreachable}
          lastUpdate={lastUpdate}
          isPaused={isPaused}
          onTogglePause={onTogglePause}
          logsCount={logsCount}
          showControls={showControls}
          agentName={agentName}
          hideInternalTraffic={hideInternalTraffic}
          onToggleHideInternalTraffic={onToggleHideInternalTraffic}
          onLoadRecent={onLoadRecent}
          dedupeDebug={dedupeDebug}
        />
        <AppShell.Content className="md:px-6">
          <div className="mb-4 empty:hidden">
            <MigrationNotice />
          </div>
          {children}
        </AppShell.Content>
      </AppShell.Page>
    </AppShell>
  );
}
