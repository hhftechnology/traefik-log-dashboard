'use client';

// Overview: totals, error rate, latency, bytes and active services for the
// selected range, read from the server's summaries (#188, #223). A figure
// the server doesn't know is shown as missing, never as zero, and a range
// that isn't fully summarized carries an "Incomplete" marker.
import { memo, useMemo } from 'react';
import { Activity, AlertTriangle, Clock, HardDrive, List, Server, ZoomIn } from 'lucide-react';
import { Card, CardContent } from '@/components/layout/SectionCard';
import type { TraefikLog } from '@/utils/types';
import { formatBytes, formatNumber } from '@/utils/utils';
import TimeSeriesChart from '@/components/charts/TimeSeriesChart';
import KpiCard from '@/components/dashboard/cards/KpiCard';
import StatusCodeChart from '@/components/dashboard/cards/StatusCodeChart';
import ResponseTimeGauge from '@/components/dashboard/cards/ResponseTimeGauge';
import ActiveSignals, { deriveSignals } from '@/components/dashboard/cards/ActiveSignals';
import HealthBar from '@/components/dashboard/cards/HealthBar';
import LiveEventFeed from '@/components/dashboard/cards/LiveEventFeed';
import TimeRangeControl from '@/components/dashboard/TimeRangeControl';
import SummaryStatus from '@/components/dashboard/SummaryStatus';
import { Button } from '@/yads/components/Button';
import { useTimeFormat } from '@/hooks/useTimeFormat';
import type { ExploreFilters } from '@/utils/explore';
import type { SummaryData, SummaryRange, SummarySectionProps } from '@/hooks/useSummaries';
import { distinctLabel, topN } from '@/utils/top-n';
import { errorRate, requestRate, statusBreakdown } from '@/utils/summary-figures';
import { latencyTone } from '@/utils/latency';
import { alignSeries } from '@/utils/series';
import { selectionStore, useSelected } from '@/utils/stores/selection-store';

interface OverviewSectionProps extends SummarySectionProps {
  /** Records from the live stream, for the live feed only; never counted. */
  liveLogs?: TraefikLog[];
  /** Opens the request explorer; left out, the figures are plain. */
  onExplore?: (filters: ExploreFilters, range?: SummaryRange) => void;
  /** Opens the service rankings. */
  onShowServices?: () => void;
}

const TIMELINE_KEYS = ['requests', 'errors'] as const;
const TIMELINE_SERIES = [
  { key: 'requests', label: 'Requests' },
  { key: 'errors', label: 'Errors (4xx and 5xx)' },
];

function ms(value: number | null): string {
  return value === null ? '—' : `${Math.round(value)} ms`;
}

type OverviewFiguresProps = { data: SummaryData } & Required<Pick<OverviewSectionProps, 'topItemsLimit' | 'liveLogs'>> &
  Pick<OverviewSectionProps, 'onExplore' | 'onShowServices' | 'onRangeChange'>;

function OverviewFigures({ data, topItemsLimit, liveLogs, onExplore, onShowServices, onRangeChange }: OverviewFiguresProps) {
  const { overview, traffic } = data;
  const incomplete = overview.interval.complete && traffic.interval.complete ? undefined : ('incomplete' as const);
  const total = overview.requests.total;
  const rate = requestRate(data);
  const errors = errorRate(data);
  const statuses = statusBreakdown(data);
  const services = topN(traffic.top.services, topItemsLimit);
  const exploreStatus = onExplore && ((status: string) => onExplore({ status }));
  // The class worth opening first: server errors when there are any.
  const errorClass = overview.requests.errors5xx ? '5xx' : overview.requests.errors4xx ? '4xx' : null;
  const signals = useMemo(() => deriveSignals(data), [data]);
  // A bucket picked on the timeline is highlighted in the log table (D#184).
  const bucket = useSelected('bucket');
  const { formatRange } = useTimeFormat();

  const selectedStart = bucket && bucket.stepMs === traffic.bucketMs ? bucket.start : null;
  const bucketRange: SummaryRange | null =
    selectedStart === null
      ? null
      : { kind: 'custom', from: new Date(selectedStart).toISOString(), to: new Date(selectedStart + traffic.bucketMs).toISOString() };

  // One row per bucket of the range: a bucket with no summary, sent or not,
  // stays null, so the chart, its table and the sparkline leave a gap instead
  // of drawing a drop to zero.
  const timeline = useMemo(
    () =>
      alignSeries(traffic.series, TIMELINE_KEYS, {
        from: traffic.interval.from,
        to: traffic.interval.to,
        stepMs: traffic.bucketMs,
      }),
    [traffic.series, traffic.interval.from, traffic.interval.to, traffic.bucketMs],
  );
  const sparkline = useMemo(() => timeline.map((row) => row.requests), [timeline]);
  const unsummarized = timeline.filter((row) => row.state !== 'complete').length;

  const errorColor = errors === null ? 'default' as const : errors < 5 ? 'success' as const : errors < 10 ? 'warning' as const : 'destructive' as const;
  // The same thresholds as the response-time meters (utils/latency.ts).
  const p95Tone = overview.latency.p95Ms === null ? null : latencyTone(overview.latency.p95Ms);
  const latencyColor = p95Tone === null ? 'default' as const
    : p95Tone === 'success' ? 'success' as const
    : p95Tone === 'warning' ? 'warning' as const
    : 'destructive' as const;

  return (
    <>
      <div className="grid grid-cols-1 gap-4 sm:grid-cols-2 lg:grid-cols-3 xl:grid-cols-5">
        <KpiCard
          title="Requests"
          value={total === null ? 'No data' : formatNumber(total)}
          description={total === null ? 'No summaries cover this range yet' : rate === null ? undefined : `${rate.toFixed(2)} req/s`}
          sparklineData={sparkline}
          icon={Activity}
          colorVariant="info"
          marker={incomplete}
          action={onExplore && total ? { label: 'Explore all requests', onSelect: () => onExplore({}) } : undefined}
        />
        <KpiCard
          title="Error rate"
          value={errors === null ? (total === 0 ? '0%' : 'No data') : `${errors.toFixed(1)}%`}
          description={
            overview.requests.errors4xx === null || overview.requests.errors5xx === null
              ? 'Not known for this range'
              : `4xx ${formatNumber(overview.requests.errors4xx)} · 5xx ${formatNumber(overview.requests.errors5xx)}`
          }
          icon={AlertTriangle}
          colorVariant={errorColor}
          action={exploreStatus && errorClass ? { label: `Explore ${errorClass} requests`, onSelect: () => exploreStatus(errorClass) } : undefined}
        />
        <KpiCard
          title="Latency p95"
          value={ms(overview.latency.p95Ms)}
          description={
            overview.latency.p50Ms === null ? 'No requests with a duration' : `p50 ${ms(overview.latency.p50Ms)} · p99 ${ms(overview.latency.p99Ms)}`
          }
          icon={Clock}
          colorVariant={latencyColor}
        />
        <KpiCard
          title="Bytes sent"
          value={traffic.totals.sizeBytes === null ? 'Unknown' : formatBytes(traffic.totals.sizeBytes)}
          description="Response bytes in this range"
          icon={HardDrive}
        />
        <KpiCard
          title="Active services"
          value={distinctLabel(services.distinct)}
          description="Services with traffic in this range"
          icon={Server}
          marker={services.distinct.exact ? undefined : 'estimate'}
          action={onShowServices && { label: 'Show services', onSelect: onShowServices }}
        />
      </div>

      <div className="grid grid-cols-1 lg:grid-cols-3 gap-6">
        <TimeSeriesChart
          className="lg:col-span-2"
          title="Request timeline"
          label="Requests and errors per interval in the selected range"
          rows={timeline}
          series={TIMELINE_SERIES}
          unit="requests"
          resetKey={`${traffic.interval.from}|${traffic.interval.to}|${traffic.bucketMs}`}
          selection={selectedStart}
          onSelect={(start) => selectionStore.select({ bucket: start === null ? null : { start, stepMs: traffic.bucketMs } })}
          footnote={
            <>
              {bucketRange && (
                <div className="flex flex-wrap items-center gap-2" role="group" aria-label="Selected interval">
                  <span className="text-sm text-content-subtle">{formatRange(bucketRange.from, bucketRange.to)}</span>
                  <Button size="small" appearance="secondary" startIcon={ZoomIn} onClick={() => onRangeChange(bucketRange)}>
                    Zoom in
                  </Button>
                  {onExplore && (
                    <Button size="small" appearance="secondary" startIcon={List} onClick={() => onExplore({}, bucketRange)}>
                      See requests
                    </Button>
                  )}
                </div>
              )}
              {unsummarized > 0 && (
                <p className="text-sm text-content-subtle">
                  {unsummarized} of {timeline.length} intervals aren’t fully summarized; gaps have no data, not zero requests.
                </p>
              )}
            </>
          }
        />
        <ActiveSignals signals={signals} onExplore={exploreStatus} />
      </div>

      <HealthBar
        label="Agents"
        shareLabel="online"
        emptyText="No agents selected."
        segments={[
          { label: 'Online', count: overview.agents.online, color: 'var(--success)', variant: 'success' },
          { label: 'Offline', count: overview.agents.offline, color: 'var(--destructive)', variant: 'destructive' },
          { label: 'Not checked', count: overview.agents.unknown, color: 'var(--muted-foreground)', variant: 'neutral' },
        ]}
      />

      <div className="grid grid-cols-1 lg:grid-cols-2 gap-6">
        {statuses ? (
          <StatusCodeChart breakdown={statuses} errorRate={errors} onExplore={exploreStatus} />
        ) : (
          <Card role="group" aria-label="Status codes">
            <CardContent className="py-12 text-center text-sm text-muted-foreground">No status codes summarized for this range yet.</CardContent>
          </Card>
        )}
        <ResponseTimeGauge latency={overview.latency} />
      </div>

      {liveLogs.length > 0 && <LiveEventFeed logs={liveLogs} maxItems={12} />}
    </>
  );
}

function OverviewSection({ summary, range, onRangeChange, topItemsLimit, liveLogs = [], onExplore, onShowServices }: OverviewSectionProps) {
  const { data, loading, error, reload } = summary;
  return (
    <section className="space-y-6" aria-labelledby="overview-heading">
      <header className="flex flex-col gap-3 md:flex-row md:items-start md:justify-between">
        <h2 id="overview-heading" className="text-base font-semibold">Overview</h2>
        <TimeRangeControl
          value={range}
          onChange={onRangeChange}
          interval={data?.overview.interval ?? null}
          sizeBytes={data ? data.traffic.totals.sizeBytes : undefined}
        />
      </header>
      {data ? (
        <OverviewFigures
          data={data}
          topItemsLimit={topItemsLimit}
          liveLogs={liveLogs}
          onExplore={onExplore}
          onShowServices={onShowServices}
          onRangeChange={onRangeChange}
        />
      ) : (
        <SummaryStatus loading={loading} error={error} onRetry={reload} />
      )}
    </section>
  );
}

export default memo(OverviewSection);
