'use client';

import { Wifi, WifiOff, Pause, Play, RefreshCw, FilterX, RotateCcw } from 'lucide-react';
import { useTheme } from '@/utils/stores/theme-store';
import { useTimeFormat } from '@/hooks/useTimeFormat';
import { Button } from '@/yads/components/Button';
import { Divider } from '@/yads/components/Divider';
import { ThemeControl } from '@/yads/components/ThemeControl';
import { Badge } from '@/yads/components/Badge';
import AgentSelector from '@/components/agents/AgentSelector';
import { AccountMenu } from './AccountMenu';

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
  const { resolvedTheme, setTheme } = useTheme();
  const { formatTime } = useTimeFormat();

  return (
    <header className="flex h-14 shrink-0 items-center gap-3 border-b border-surface-border px-4">
      <h1 className="truncate text-base font-semibold text-content-emphasized">{title}</h1>

      <div className="ml-auto flex items-center gap-2">
        {showControls && (
          <>
            {/* Connection Status */}
            <div className="flex items-center gap-2">
              {connected ? (
                <Badge color="green" className="gap-1.5">
                  <Wifi className="h-3 w-3" aria-hidden />
                  <span className="max-sm:sr-only">Connected</span>
                </Badge>
              ) : (
                <Badge color="red" className="gap-1.5">
                  <WifiOff className="h-3 w-3" aria-hidden />
                  <span className="max-sm:sr-only">Disconnected</span>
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
              <span className="text-xs text-content-subtle hidden lg:flex items-center gap-1">
                <RefreshCw className="h-3 w-3" />
                {formatTime(lastUpdate)}
              </span>
            )}

            {/* Load Recent Button */}
            {onLoadRecent && (
              <Button
                appearance="ghost"
                startIcon={RotateCcw}
                onClick={onLoadRecent}
                aria-label="Load recent"
                title="Load recent logs (reset position and fetch tail)"
              >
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

            <Divider orientation="vertical" />
          </>
        )}

        {/* Agent Selector */}
        <AgentSelector />

        {/* Theme Toggle */}
        <ThemeControl theme={resolvedTheme} onThemeChange={setTheme} />

        <AccountMenu />
      </div>
    </header>
  );
}
