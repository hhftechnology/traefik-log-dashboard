'use client';

import { Moon, Sun, Wifi, WifiOff, Pause, Play, RefreshCw, FilterX, RotateCcw } from 'lucide-react';
import { useTheme } from '@/utils/stores/theme-store';
import { SidebarTrigger } from '@/components/ui/ui-sidebar';
import { Button } from '@/yads/components/Button';
import { Separator } from '@/components/ui/separator';
import {
  Breadcrumb,
  BreadcrumbItem,
  BreadcrumbList,
  BreadcrumbPage,
} from '@/components/ui/breadcrumb';
import { Badge } from '@/yads/components/Badge';
import AgentSelector from '@/components/agents/AgentSelector';

interface DashboardHeaderProps {
  title?: string;
  connected?: boolean;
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

export function DashboardHeader({
  title = 'Dashboard',
  connected = true,
  lastUpdate,
  isPaused = false,
  onTogglePause,
  logsCount,
  showControls = false,
  agentName,
  hideInternalTraffic = false,
  onToggleHideInternalTraffic,
  onLoadRecent,
  dedupeDebug,
}: DashboardHeaderProps) {
  const { theme, setTheme } = useTheme();

  return (
    <header className="flex h-14 shrink-0 items-center gap-3 border-b px-4">
      <SidebarTrigger className="-ml-1" />
      <Separator orientation="vertical" className="mr-1 h-4" />
      <Breadcrumb>
        <BreadcrumbList>
          <BreadcrumbItem>
            <BreadcrumbPage className="font-medium no-underline decoration-transparent">{title}</BreadcrumbPage>
          </BreadcrumbItem>
        </BreadcrumbList>
      </Breadcrumb>

      <div className="ml-auto flex items-center gap-2">
        {showControls && (
          <>
            {/* Connection Status */}
            <div className="flex items-center gap-2">
              {connected ? (
                <Badge color="green" className="gap-1.5">
                  <Wifi className="h-3 w-3" />
                  <span className="hidden sm:inline">Connected</span>
                </Badge>
              ) : (
                <Badge color="red" className="gap-1.5">
                  <WifiOff className="h-3 w-3" />
                  <span className="hidden sm:inline">Disconnected</span>
                </Badge>
              )}
            </div>

            {/* Agent Name */}
            {agentName && (
              <Badge color="neutral" className="hidden md:flex">
                {agentName}
              </Badge>
            )}

            {/* Logs Count */}
            {logsCount !== undefined && logsCount > 0 && (
              <Badge color="neutral" className="hidden sm:flex">
                {logsCount.toLocaleString()} logs
              </Badge>
            )}

            {import.meta.env.DEV && dedupeDebug && dedupeDebug.received > 0 && (
              <Badge color="amber" className="hidden xl:flex">
                Dedupe drop {dedupeDebug.dropRate.toFixed(1)}% ({dedupeDebug.dropped}/{dedupeDebug.received})
              </Badge>
            )}

            {/* Last Update */}
            {lastUpdate && (
              <span className="text-xs text-muted-foreground hidden lg:flex items-center gap-1">
                <RefreshCw className="h-3 w-3" />
                {lastUpdate.toLocaleTimeString()}
              </span>
            )}

            {/* Load Recent Button */}
            {onLoadRecent && (
              <Button
                appearance="ghost"
                size="small"
                onClick={onLoadRecent}
                className="h-8 gap-1.5"
                title="Load recent logs (reset position and fetch tail)"
              >
                <RotateCcw className="h-3.5 w-3.5" />
                <span className="hidden lg:inline">Load recent</span>
              </Button>
            )}

            {/* Pause/Resume Button */}
            {onTogglePause && (
              <Button
                appearance="ghost"
                startIcon={isPaused ? Play : Pause}
                onClick={onTogglePause}
                aria-label={isPaused ? 'Resume updates' : 'Pause updates'}
                title={isPaused ? 'Resume updates' : 'Pause updates'}
              />
            )}

            {onToggleHideInternalTraffic && (
              <Button
                appearance={hideInternalTraffic ? 'primary' : 'secondary'}
                startIcon={FilterX}
                onClick={onToggleHideInternalTraffic}
                aria-pressed={hideInternalTraffic}
                aria-label={hideInternalTraffic ? 'Internal Hidden' : 'Hide Internal'}
                title={hideInternalTraffic ? 'Showing only non-internal traffic' : 'Hide dashboard and agent internal traffic'}
              >
                <span className="hidden lg:inline">
                  {hideInternalTraffic ? 'Internal Hidden' : 'Hide Internal'}
                </span>
              </Button>
            )}

            <Separator orientation="vertical" className="h-4" />
          </>
        )}

        {/* Agent Selector */}
        <AgentSelector />

        {/* Theme Toggle */}
        <Button
          appearance="ghost"
          startIcon={theme === 'dark' ? Sun : Moon}
          onClick={() => setTheme(theme === 'dark' ? 'light' : 'dark')}
          aria-label="Toggle theme"
        />
      </div>
    </header>
  );
}
