'use client';

import { ServerOff, Wifi, WifiOff, Pause, Play, RefreshCw, FilterX, RotateCcw } from 'lucide-react';
import { Icon } from '@/yads/components/Icon';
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
  /** The dashboard answers, the agent behind it does not. */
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

export function DashboardHeader({
  title = 'Dashboard',
  connected = true,
  agentUnreachable = false,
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
    <header className="flex min-h-14 shrink-0 flex-wrap items-center gap-x-3 gap-y-2 border-b border-surface-border px-4 py-2">
      <h1 className="min-w-16 truncate text-base font-semibold text-content-emphasized">{title}</h1>

      {/* The controls wrap onto a second line on narrow screens rather than
          run past the edge, so the agent picker, theme and account menu stay
          reachable at any width. */}
      <div className="ml-auto flex min-w-0 max-w-full flex-wrap items-center justify-end gap-2 max-md:w-full">
        {showControls && (
          <div className="flex min-w-0 flex-wrap items-center gap-2">
            {/* Connection Status */}
            <div className="flex items-center gap-2">
              {connected && agentUnreachable ? (
                <Badge color="red" className="gap-1.5">
                  <Icon icon={ServerOff} size="small" />
                  <span className="max-sm:sr-only">Agent unreachable</span>
                </Badge>
              ) : connected ? (
                <Badge color="green" className="gap-1.5">
                  <Icon icon={Wifi} size="small" />
                  <span className="max-sm:sr-only">Connected</span>
                </Badge>
              ) : (
                <Badge color="red" className="gap-1.5">
                  <Icon icon={WifiOff} size="small" />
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
              <Badge color="neutral" className="hidden 2xl:flex">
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
              <span className="text-xs text-content-subtle hidden 2xl:flex items-center gap-1">
                <Icon icon={RefreshCw} size="small" />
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
                title="Clear the list and load the most recent records"
              >
                <span className="hidden 2xl:inline">Load recent</span>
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
                aria-label={hideInternalTraffic ? 'Internal hidden' : 'Hide internal'}
                title={hideInternalTraffic ? 'Showing only non-internal traffic' : 'Hide dashboard and agent internal traffic'}
              >
                <span className="hidden 2xl:inline">
                  {hideInternalTraffic ? 'Internal hidden' : 'Hide internal'}
                </span>
              </Button>
            )}

            <Divider orientation="vertical" className="max-md:hidden" />
          </div>
        )}

        <div className="flex min-w-0 items-center justify-end gap-2 max-md:min-w-60 max-md:flex-1">
          <AgentSelector className="w-70 min-w-0 shrink max-md:flex-1" />
          <ThemeControl theme={resolvedTheme} onThemeChange={setTheme} />
          <AccountMenu />
        </div>
      </div>
    </header>
  );
}
