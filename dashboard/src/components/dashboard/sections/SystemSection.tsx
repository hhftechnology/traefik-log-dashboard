'use client';

// The agent's host resources from the v1 system operation: CPU, memory and
// each configured disk path (#99). Monitoring turned off on the agent (#183),
// an agent that cannot be reached and a caller without access each get their
// own plain state; an unknown value shows as unknown, never as 0%.
import { memo } from 'react';
import { Cpu, HardDrive, MemoryStick, Server } from 'lucide-react';
import { RadialBarChart, RadialBar, PolarAngleAxis } from 'recharts';
import { Card, CardContent, CardHeader, CardTitle } from '@/components/layout/SectionCard';
import { Badge } from '@/yads/components/Badge';
import { variantHue } from '@/utils/status-badge';
import { ChartContainer } from '@/components/ui/chart';
import type { ChartConfig } from '@/components/ui/chart';
import { ParserMetrics } from '@/utils/types';
import SparklineChart from '@/components/charts/SparklineChart';
import HealthBar from '@/components/dashboard/cards/HealthBar';
import type { ParserRatioTrendPoint } from '@/hooks/useAgentStatus';
import type { AgentSystem, SystemStatsState } from '@/hooks/useSystemStats';
import { useTimeFormat } from '@/hooks/useTimeFormat';
import { errorText } from '@/api/client';

interface SystemSectionProps {
  systemStats: SystemStatsState;
  parserMetrics?: ParserMetrics;
  parserTrend?: ParserRatioTrendPoint[];
  statusLoading?: boolean;
  statusError?: string | null;
  statusLastUpdate?: Date | null;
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

function getColor(percentage: number): string {
  if (percentage < 50) return 'var(--success)';
  if (percentage < 75) return 'var(--warning)';
  return 'var(--destructive)';
}

function getTextColor(percentage: number): string {
  if (percentage < 50) return 'text-success';
  if (percentage < 75) return 'text-warning';
  return 'text-destructive';
}

function getStatusLabel(percentage: number): string {
  if (percentage < 50) return 'Normal';
  if (percentage < 75) return 'Moderate';
  if (percentage < 90) return 'High';
  return 'Critical';
}

/** A resource whose share is unknown: no gauge, so no made-up 0%. */
function UnknownGauge({ label, icon: Icon, details }: {
  label: string;
  icon: React.ComponentType<{ className?: string }>;
  details: { label: string; value: string }[];
}) {
  return (
    <Card className="hover:shadow-md transition-shadow" role="group" aria-label={label}>
      <CardContent className="p-4 space-y-2">
        <div className="flex items-center gap-2">
          <Icon className="h-4 w-4 text-muted-foreground" />
          <span className="text-sm font-semibold uppercase tracking-wide">{label}</span>
        </div>
        <p className="text-sm text-muted-foreground">Unknown: the agent did not report this value.</p>
        {details.map((detail) => (
          <div key={detail.label} className="flex justify-between text-xs">
            <span className="text-muted-foreground">{detail.label}</span>
            <span className="font-medium tabular-nums">{detail.value}</span>
          </div>
        ))}
      </CardContent>
    </Card>
  );
}

function ResourceGauge({ label, percentage, icon: Icon, details }: {
  label: string;
  percentage: number;
  icon: React.ComponentType<{ className?: string }>;
  details: { label: string; value: string }[];
}) {
  const color = getColor(percentage);
  const textColor = getTextColor(percentage);
  const chartConfig = { value: { label, color } } satisfies ChartConfig;
  const data = [{ name: label, value: percentage, fill: color }];

  return (
    <Card className="hover:shadow-md transition-shadow" role="group" aria-label={label}>
      <CardContent className="p-4">
        <div className="flex items-center justify-between mb-2">
          <div className="flex items-center gap-2">
            <Icon className={`h-4 w-4 ${textColor}`} />
            <span className="text-sm font-semibold uppercase tracking-wide">{label}</span>
          </div>
          <Badge color={variantHue(percentage < 50 ? 'success' : percentage < 75 ? 'warning' : 'destructive')} className="text-[10px] px-1.5 py-0">
            {getStatusLabel(percentage)}
          </Badge>
        </div>
        <div className="flex items-center gap-4">
          <ChartContainer config={chartConfig} className="h-24 w-24 shrink-0">
            <RadialBarChart
              cx="50%"
              cy="50%"
              innerRadius="65%"
              outerRadius="100%"
              startAngle={180}
              endAngle={0}
              data={data}
              barSize={10}
            >
              <PolarAngleAxis type="number" domain={[0, 100]} angleAxisId={0} tick={false} />
              <RadialBar
                dataKey="value"
                cornerRadius={5}
                background={{ fill: 'var(--muted)' }}
              />
              <text x="50%" y="55%" textAnchor="middle" dominantBaseline="middle">
                <tspan className="text-lg font-bold" style={{ fill: color }}>
                  {percentage.toFixed(1)}%
                </tspan>
              </text>
            </RadialBarChart>
          </ChartContainer>
          <div className="flex-1 space-y-1.5">
            {details.map((detail) => (
              <div key={detail.label} className="flex justify-between text-xs">
                <span className="text-muted-foreground">{detail.label}</span>
                <span className="font-medium tabular-nums">{detail.value}</span>
              </div>
            ))}
          </div>
        </div>
      </CardContent>
    </Card>
  );
}


function getParserHealth(metrics: ParserMetrics): { label: string; variant: 'success' | 'warning' | 'destructive' } {
  const parsedTotal = metrics.json + metrics.traefik_clf + metrics.generic_clf;
  const totalSeen = parsedTotal + metrics.unknown;
  const unknownRate = totalSeen > 0 ? metrics.unknown / totalSeen : 0;
  const errorRate = parsedTotal > 0 ? metrics.errors / parsedTotal : 0;

  if (errorRate > 0.03 || unknownRate > 0.2) return { label: 'Critical', variant: 'destructive' };
  if (errorRate > 0.01 || unknownRate > 0.1) return { label: 'Warning', variant: 'warning' };
  return { label: 'Healthy', variant: 'success' };
}

function ParserMetricsPanel({
  parserMetrics,
  parserTrend,
  statusLoading,
  statusError,
  statusLastUpdate,
}: {
  parserMetrics?: ParserMetrics;
  parserTrend?: ParserRatioTrendPoint[];
  statusLoading?: boolean;
  statusError?: string | null;
  statusLastUpdate?: Date | null;
}) {
  const { formatTime } = useTimeFormat();
  if (!parserMetrics && !statusLoading && !statusError) return null;

  const metrics = parserMetrics || { json: 0, traefik_clf: 0, generic_clf: 0, unknown: 0, errors: 0 };
  const parsedTotal = metrics.json + metrics.traefik_clf + metrics.generic_clf;
  const totalSeen = parsedTotal + metrics.unknown;
  const unknownRate = totalSeen > 0 ? metrics.unknown / totalSeen : 0;
  const errorRate = parsedTotal > 0 ? metrics.errors / parsedTotal : 0;
  const health = getParserHealth(metrics);
  const unknownTrend = (parserTrend ?? []).map((p) => p.unknownRatio * 100);
  const errorTrend = (parserTrend ?? []).map((p) => p.errorRatio * 100);

  return (
    <Card className="hover:shadow-md transition-shadow">
      <CardHeader className="flex flex-row items-center justify-between space-y-0 pb-2">
        <CardTitle className="text-sm font-semibold uppercase tracking-wide">Parser Health</CardTitle>
        <Badge color={variantHue(health.variant)} className="text-[10px] px-1.5 py-0">{health.label}</Badge>
      </CardHeader>
      <CardContent>
        {statusError ? (
          <p className="text-sm text-destructive">{statusError}</p>
        ) : (
          <div className="space-y-4">
            <div className="grid grid-cols-2 md:grid-cols-5 gap-3">
              {[
                { label: 'JSON', value: metrics.json },
                { label: 'Traefik CLF', value: metrics.traefik_clf },
                { label: 'Generic CLF', value: metrics.generic_clf },
                { label: 'Unknown', value: metrics.unknown, warn: true },
                { label: 'Errors', value: metrics.errors, error: true },
              ].map((item) => (
                <div key={item.label} className={`rounded-md p-3 ${
                  item.error && item.value > 0 ? 'bg-destructive-muted border border-destructive/20' :
                  item.warn && item.value > 0 ? 'bg-warning-muted border border-warning/20' :
                  'bg-muted/40'
                }`}>
                  <p className="text-[10px] text-muted-foreground uppercase">{item.label}</p>
                  <p className="text-lg font-semibold tabular-nums">{item.value}</p>
                </div>
              ))}
            </div>
            <div className="grid grid-cols-2 gap-4 text-sm">
              <div className="flex justify-between">
                <span className="text-muted-foreground">Unknown ratio</span>
                <span className="font-medium tabular-nums">{(unknownRate * 100).toFixed(1)}%</span>
              </div>
              <div className="flex justify-between">
                <span className="text-muted-foreground">Error ratio</span>
                <span className="font-medium tabular-nums">{(errorRate * 100).toFixed(1)}%</span>
              </div>
            </div>
            {(unknownTrend.length > 1 || errorTrend.length > 1) && (
              <div className="grid grid-cols-1 md:grid-cols-2 gap-4">
                {unknownTrend.length > 1 && (
                  <div className="rounded-md border border-warning/20 bg-warning-muted/50 p-3">
                    <div className="flex items-center justify-between mb-1">
                      <span className="text-[10px] text-muted-foreground uppercase">Unknown ratio trend</span>
                      <span className="text-xs font-semibold tabular-nums">{(unknownRate * 100).toFixed(2)}%</span>
                    </div>
                    <SparklineChart data={unknownTrend} color="var(--warning)" height={40} />
                  </div>
                )}
                {errorTrend.length > 1 && (
                  <div className="rounded-md border border-destructive/20 bg-destructive-muted/50 p-3">
                    <div className="flex items-center justify-between mb-1">
                      <span className="text-[10px] text-muted-foreground uppercase">Error ratio trend</span>
                      <span className="text-xs font-semibold tabular-nums">{(errorRate * 100).toFixed(2)}%</span>
                    </div>
                    <SparklineChart data={errorTrend} color="var(--destructive)" height={40} />
                  </div>
                )}
              </div>
            )}
            <div className="text-xs text-muted-foreground">
              {statusLoading ? 'Refreshing parser status...' : `Last update: ${statusLastUpdate ? formatTime(statusLastUpdate) : 'n/a'}`}
            </div>
          </div>
        )}
      </CardContent>
    </Card>
  );
}


function Notice({ title, children }: { title: string; children: React.ReactNode }) {
  return (
    <Card className="hover:shadow-md transition-shadow">
      <CardContent className="flex items-center justify-center py-12 text-muted-foreground">
        <div className="text-center space-y-2" role="status">
          <div className="mx-auto w-12 h-12 bg-muted rounded-full flex items-center justify-center">
            <Server className="h-6 w-6" />
          </div>
          <p className="text-sm font-medium">{title}</p>
          <p className="text-xs">{children}</p>
        </div>
      </CardContent>
    </Card>
  );
}

function Resources({ system }: { system: AgentSystem }) {
  const { formatDateTime } = useTimeFormat();
  const cpu = system.cpu.usagePercent;
  const memory = usedPercent(system.memory.usedBytes, system.memory.totalBytes);
  const disks = system.disks.map((disk) => ({ ...disk, percent: usedPercent(disk.usedBytes, disk.totalBytes) }));
  const known = [cpu, memory, ...disks.map((d) => d.percent)].filter((p): p is number => p !== null);

  const gauge = (label: string, percent: number | null, icon: React.ComponentType<{ className?: string }>, details: { label: string; value: string }[]) =>
    percent === null ? (
      <UnknownGauge key={label} label={label} icon={icon} details={details} />
    ) : (
      <ResourceGauge key={label} label={label} percentage={percent} icon={icon} details={details} />
    );

  return (
    <>
      <p className="text-xs text-muted-foreground" data-testid="system-collected-at">
        {`Read ${formatDateTime(system.collectedAt)}`}
      </p>
      <div className="grid grid-cols-1 md:grid-cols-3 gap-6">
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
      {disks.length === 0 && <p className="text-sm text-muted-foreground">No disk paths are set up on this agent.</p>}
      <HealthBar
        label="System Health"
        segments={[
          { label: 'Normal', count: known.filter((p) => p < 75).length, color: 'var(--success)', variant: 'success' },
          { label: 'Warning', count: known.filter((p) => p >= 75 && p < 90).length, color: 'var(--warning)', variant: 'warning' },
          { label: 'Critical', count: known.filter((p) => p >= 90).length, color: 'var(--destructive)', variant: 'destructive' },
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
    if (state.error.code === 'agent_unreachable' || state.error.status === 502 || state.error.status === 504) {
      return <Notice title="Agent can’t be reached">The dashboard could not reach this agent. It tries again every 15 seconds.</Notice>;
    }
    return <Notice title="Host resources unavailable">{errorText(state.error)}</Notice>;
  }
  if (!state.data) {
    return <Notice title="Loading host resources">Asking the agent…</Notice>;
  }
  if (state.data.monitoring === 'disabled') {
    return (
      <Notice title="Monitoring disabled">
        This agent does not collect host resources. Turn on system monitoring on the agent to see CPU, memory and disks here.
      </Notice>
    );
  }
  return <Resources system={state.data} />;
}

function SystemSection({ systemStats, parserMetrics, parserTrend, statusLoading, statusError, statusLastUpdate }: SystemSectionProps) {
  return (
    <div className="space-y-6">
      <ResourceState state={systemStats} />
      <ParserMetricsPanel parserMetrics={parserMetrics} parserTrend={parserTrend} statusLoading={statusLoading} statusError={statusError} statusLastUpdate={statusLastUpdate} />
    </div>
  );
}

export default memo(SystemSection);
