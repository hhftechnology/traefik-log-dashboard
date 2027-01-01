'use client';

// The agent's host resources from the v1 system operation: CPU, memory and
// each configured disk path (#99). Monitoring turned off on the agent (#183),
// an agent that cannot be reached and a caller without access each get their
// own plain state; an unknown value shows as unknown, never as 0%.
import { memo } from 'react';
import { Cpu, HardDrive, MemoryStick, Server, type LucideIcon } from 'lucide-react';
import { Icon } from '@/yads/components/Icon';
import { Card, CardContent } from '@/components/layout/SectionCard';
import { Badge } from '@/yads/components/Badge';
import { Banner } from '@/yads/components/Banner';
import { usageTone, variantHue } from '@/utils/status-badge';
import Meter from '@/components/charts/Meter';
import HealthBar from '@/components/dashboard/cards/HealthBar';
import type { AgentSystem, SystemStatsState } from '@/hooks/useSystemStats';
import { useTimeFormat } from '@/hooks/useTimeFormat';
import { errorText, type ApiError } from '@/api/client';
import { isAgentUnreachable } from '@/utils/stores/agent-reach-store';

interface SystemSectionProps {
  systemStats: SystemStatsState;
}

function formatBytes(bytes: number | null): string {
  if (bytes === null) return 'Unknown';
  if (bytes === 0) return '0 B';
  const k = 1024;
  const sizes = ['B', 'KB', 'MB', 'GB', 'TB', 'PB'];
  const i = Math.min(sizes.length - 1, Math.floor(Math.log(bytes) / Math.log(k)));
  return `${parseFloat((bytes / Math.pow(k, i)).toFixed(1))} ${sizes[i]}`;
}

/** Used share of a total, or null when either is unknown. */
function usedPercent(used: number | null, total: number | null): number | null {
  if (used === null || total === null || total <= 0) return null;
  return Math.min(100, (used / total) * 100);
}

function getTextColor(percentage: number): string {
  if (percentage < 50) return 'text-success';
  if (percentage < 75) return 'text-warning';
  return 'text-content-danger';
}

function getStatusLabel(percentage: number): string {
  if (percentage < 50) return 'Normal';
  if (percentage < 75) return 'Moderate';
  if (percentage < 90) return 'High';
  return 'Critical';
}

/** A resource whose share is unknown: no gauge, so no made-up 0%. */
function UnknownGauge({ label, icon, details }: {
  label: string;
  icon: LucideIcon;
  details: { label: string; value: string }[];
}) {
  return (
    <Card role="group" aria-label={label}>
      <CardContent className="p-4 space-y-2">
        <div className="flex items-center gap-2">
          <Icon icon={icon} className="text-content-subtle" />
          <span className="font-semibold text-content-emphasized">{label}</span>
        </div>
        <p className="text-sm text-content-subtle">Unknown: the agent did not report this value.</p>
        {details.map((detail) => (
          <div key={detail.label} className="flex justify-between text-xs">
            <span className="text-content-subtle">{detail.label}</span>
            <span className="font-semibold tabular-nums">{detail.value}</span>
          </div>
        ))}
      </CardContent>
    </Card>
  );
}

function ResourceGauge({ label, percentage, icon, details, stale }: {
  label: string;
  percentage: number;
  icon: LucideIcon;
  details: { label: string; value: string }[];
  /** An old value: shown without a verdict on how the host does now. */
  stale: boolean;
}) {
  const textColor = stale ? 'text-content-subtle' : getTextColor(percentage);
  const status = stale ? 'Last known' : getStatusLabel(percentage);

  return (
    <Card role="group" aria-label={label}>
      <CardContent className="p-4">
        <div className="flex items-center justify-between mb-2">
          <div className="flex items-center gap-2">
            <Icon icon={icon} className={textColor} />
            <span className="font-semibold text-content-emphasized">{label}</span>
          </div>
          <Badge color={stale ? 'neutral' : variantHue(percentage < 50 ? 'success' : percentage < 75 ? 'warning' : 'destructive')}>
            {status}
          </Badge>
        </div>
        <div className="flex flex-wrap items-center gap-4">
          <div className="w-32 shrink-0">
            <Meter
              label={`${label} used`}
              value={percentage}
              max={100}
              valueText={`${percentage.toFixed(1)}%`}
              tone={stale ? 'neutral' : usageTone(percentage)}
              status={status}
              marks={[50, 75]}
              statusShown={false}
            />
          </div>
          <div className="min-w-24 flex-1 space-y-1.5">
            {details.map((detail) => (
              <div key={detail.label} className="flex justify-between text-xs">
                <span className="text-content-subtle">{detail.label}</span>
                <span className="font-semibold tabular-nums">{detail.value}</span>
              </div>
            ))}
          </div>
        </div>
      </CardContent>
    </Card>
  );
}

function Notice({ title, children }: { title: string; children: React.ReactNode }) {
  return (
    <Card>
      <CardContent className="flex items-center justify-center py-12 text-content-subtle">
        <div className="text-center space-y-2" role="status">
          <Icon icon={Server} size="x-large" />
          <p className="text-sm font-semibold">{title}</p>
          <p className="text-xs">{children}</p>
        </div>
      </CardContent>
    </Card>
  );
}

/** What the values below a failed read are worth. */
function StaleNotice({ error, readAt }: { error: ApiError; readAt: string }) {
  const why = isAgentUnreachable(error) ? 'The dashboard could not reach this agent.' : errorText(error);
  return (
    <Banner type="warning" title={isAgentUnreachable(error) ? 'Agent can’t be reached' : 'Host resources unavailable'}>
      {`${why} The values below were read ${readAt} and may be out of date. The dashboard tries again every 15 seconds.`}
    </Banner>
  );
}

function Resources({ system, error }: { system: AgentSystem; error: ApiError | null }) {
  const { formatDateTime } = useTimeFormat();
  const cpu = system.cpu.usagePercent;
  const memory = usedPercent(system.memory.usedBytes, system.memory.totalBytes);
  const disks = system.disks.map((disk) => ({ ...disk, percent: usedPercent(disk.usedBytes, disk.totalBytes) }));
  const known = [cpu, memory, ...disks.map((d) => d.percent)].filter((p): p is number => p !== null);

  const gauge = (label: string, percent: number | null, icon: LucideIcon, details: { label: string; value: string }[]) =>
    percent === null ? (
      <UnknownGauge key={label} label={label} icon={icon} details={details} />
    ) : (
      <ResourceGauge key={label} label={label} percentage={percent} icon={icon} details={details} stale={error !== null} />
    );

  return (
    <>
      {error ? (
        <StaleNotice error={error} readAt={formatDateTime(system.collectedAt)} />
      ) : (
        <p className="text-xs text-content-subtle" data-testid="system-collected-at">
          {`Read ${formatDateTime(system.collectedAt)}`}
        </p>
      )}
      <div className="grid grid-cols-1 lg:grid-cols-3 gap-4">
        {gauge('CPU', cpu, Cpu, [{ label: 'Cores', value: system.cpu.cores === null ? 'Unknown' : String(system.cpu.cores) }])}
        {gauge('Memory', memory, MemoryStick, [
          { label: 'Used', value: formatBytes(system.memory.usedBytes) },
          { label: 'Total', value: formatBytes(system.memory.totalBytes) },
        ])}
        {disks.map((disk) =>
          gauge(`Disk ${disk.path}`, disk.percent, HardDrive, [
            { label: 'Used', value: formatBytes(disk.usedBytes) },
            { label: 'Total', value: formatBytes(disk.totalBytes) },
          ]),
        )}
      </div>
      {disks.length === 0 && <p className="text-sm text-content-subtle">No disk paths are set up on this agent.</p>}
      <HealthBar
        label="System health"
        // An old answer says nothing about now, so there is no share to give.
        emptyText={error ? 'Unknown until the agent answers again.' : undefined}
        segments={error ? [] : [
          { label: 'Normal', count: known.filter((p) => p < 75).length, color: 'var(--success)', variant: 'success' },
          { label: 'Warning', count: known.filter((p) => p >= 75 && p < 90).length, color: 'var(--warning)', variant: 'warning' },
          { label: 'Critical', count: known.filter((p) => p >= 90).length, color: 'var(--content-danger)', variant: 'destructive' },
        ]}
      />
    </>
  );
}

function ResourceState({ state }: { state: SystemStatsState }) {
  if (!state.agentId) {
    return <Notice title="System statistics not available">Select an agent to see its host resources.</Notice>;
  }
  if (state.error && !state.data) {
    if (state.error.status === 403) {
      return <Notice title="No access">Your role can’t see this agent’s host resources.</Notice>;
    }
    if (isAgentUnreachable(state.error)) {
      return <Notice title="Agent can’t be reached">The dashboard could not reach this agent. It tries again every 15 seconds.</Notice>;
    }
    return <Notice title="Host resources unavailable">{errorText(state.error)}</Notice>;
  }
  if (!state.data) {
    return <Notice title="Loading host resources">Asking the agent…</Notice>;
  }
  if (state.data.monitoring === 'disabled') {
    if (state.error) return <ResourceState state={{ ...state, data: null }} />;
    return (
      <Notice title="Monitoring disabled">
        This agent does not collect host resources. Turn on system monitoring on the agent to see CPU, memory and disks here.
      </Notice>
    );
  }
  return <Resources system={state.data} error={state.error} />;
}

function SystemSection({ systemStats }: SystemSectionProps) {
  return (
    <section className="space-y-4" aria-labelledby="system-heading">
      <h2 id="system-heading" className="text-base font-semibold">System</h2>
      <ResourceState state={systemStats} />
    </section>
  );
}

export default memo(SystemSection);
