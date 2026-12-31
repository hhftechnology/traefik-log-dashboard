// A time-series chart in YADS chrome: a content block with its title, a
// Chart | Table switch, the chart (engine/TimeSeriesPlot) or its table view
// (ChartTableView), and a one-paragraph text summary linked to the chart by
// aria-describedby. The table lists every interval the server sent; the chart
// merges them to at most MAX_POINTS and, with `highlight`, names the busiest.
// Streaming updates are batched (at most one redraw a second), the value
// axis only grows within a range, and the time labels follow the reader's
// 12- or 24-hour choice.
import { memo, useId, useMemo, useState, type ReactNode } from 'react';
import { ContentBlock } from '@/yads/components/ContentBlock';
import { SegmentedControl } from '@/yads/components/SegmentedControl';
import { Skeleton } from '@/yads/components/Skeleton';
import { Banner } from '@/yads/components/Banner';
import { Button } from '@/yads/components/Button';
import { formatFullNumber, type ChartSeries } from '@/yads/components/Chart';
import { Text } from '@/yads/components/Text';
import { useTimeFormat } from '@/hooks/useTimeFormat';
import { hourCycleFor } from '@/utils/stores/preferences-store';
import { formatDateTime, formatTick } from '@/utils/time-format';
import { coarsen, seriesFacts, seriesMax, type SeriesRowBase } from '@/utils/series';
import { TimeSeriesPlot } from './engine/TimeSeriesPlot';
import { CHART_FLUSH_MS, useBatchedValue, useReducedMotion, useStableMax } from './engine/hooks';
import { describeSeries, durationName } from './engine/describe';
import ChartTableView from './ChartTableView';

/** More points than this read as noise, on a phone above all. The mobile app draws as many. */
const MAX_POINTS = 24;

export type ChartView = 'chart' | 'table';

export interface TimeSeriesChartProps {
  /** The block's heading. */
  title: string;
  /** What the chart shows, as a sentence: the chart's and the table's accessible name. */
  label: string;
  /** One row per bucket of the range, from alignSeries or bucketize. */
  rows: readonly SeriesRowBase[];
  series: readonly ChartSeries[];
  /** What the values count, for the table headers, such as "requests". */
  unit?: string;
  /** No rows yet: show a placeholder. */
  loading?: boolean;
  /** The read failed: shown in a banner instead of the chart. */
  error?: ReactNode;
  onRetry?: () => void;
  /** The selected bucket start, when the parent owns the selection. */
  selection?: number | null;
  /** Gets the start and the length of the picked interval, which may be several merged buckets. */
  onSelect?: (start: number | null, stepMs: number) => void;
  /** The series whose busiest interval is marked on the chart and named above it. */
  highlight?: string;
  /** A key for the current view (range and agent): a new key redraws at once and resets the axis. */
  resetKey?: unknown;
  /** Longest wait between redraws while data streams in, in ms; 0 redraws on every change. */
  flushMs?: number;
  /** IANA time zone for the labels; the browser's own when omitted. */
  timeZone?: string;
  /** Start on the table instead of the chart. */
  defaultView?: ChartView;
  height?: number;
  /** A note under the summary, such as why some intervals are gaps. */
  footnote?: ReactNode;
  className?: string;
}

function TimeSeriesChart({
  title,
  label,
  rows,
  series,
  unit,
  loading = false,
  error,
  onRetry,
  selection,
  onSelect,
  highlight,
  resetKey,
  flushMs = CHART_FLUSH_MS,
  timeZone,
  defaultView = 'chart',
  height,
  footnote,
  className,
}: TimeSeriesChartProps) {
  const [view, setView] = useState<ChartView>(defaultView);
  const [ownSelection, setOwnSelection] = useState<number | null>(null);
  const summaryId = useId();
  const reducedMotion = useReducedMotion();
  const { choice } = useTimeFormat();
  const shown = useBatchedValue(rows, flushMs, resetKey);

  const options = useMemo(() => ({ hourCycle: hourCycleFor(choice), timeZone }), [choice, timeZone]);
  const span = shown.length > 0 ? shown[shown.length - 1].end - shown[0].t : 0;
  const formatX = useMemo(() => (t: number) => formatTick(t, span, options), [span, options]);
  const formatFull = useMemo(() => (t: number) => formatDateTime(t, { ...options, noSeconds: true }), [options]);
  const drawn = useMemo(() => coarsen(shown, series.map((s) => s.key), MAX_POINTS), [shown, series]);
  const described = view === 'table' ? shown : drawn;
  const summary = useMemo(() => describeSeries(described, series, formatFull), [described, series, formatFull]);
  const peak = useMemo(() => {
    const found = highlight ? seriesFacts(drawn, highlight).peak : null;
    const row = found && found.value > 0 ? drawn.find((r) => r.t === found.t) : undefined;
    return found && row ? { ...found, length: row.end - row.t } : null;
  }, [drawn, highlight]);
  const yMax = useStableMax(
    seriesMax(drawn, series.map((s) => s.key)),
    resetKey ?? (shown.length > 0 ? `${shown[0].t}|${span}` : ''),
  );

  const selected = selection === undefined ? ownSelection : selection;
  const select = (start: number | null) => {
    const row = start === null ? undefined : drawn.find((r) => r.t === start);
    if (onSelect) onSelect(start, row ? row.end - row.t : 0);
    else setOwnSelection(start);
  };

  let body: ReactNode;
  if (error) {
    body = (
      <Banner
        type="danger"
        title={`Couldn’t load ${title.toLowerCase()}`}
        action={onRetry ? <Button size="small" onClick={onRetry}>Try again</Button> : undefined}
      >
        {error}
      </Banner>
    );
  } else if (loading && shown.length === 0) {
    body = (
      <div aria-busy="true" className="flex flex-col gap-2" data-testid="chart-loading">
        <span className="sr-only">{`Loading ${title.toLowerCase()}…`}</span>
        {highlight && <Skeleton.Text size="xl" className="w-1/3" />}
        <Skeleton appearance="subtle" className="w-full rounded-lg" style={{ height: height ?? 256 }} />
      </div>
    );
  } else if (view === 'table') {
    body = <ChartTableView rows={shown} series={series} label={label} formatTime={formatFull} unit={unit} />;
  } else {
    body = (
      <div role="group" aria-label={label} aria-describedby={summaryId} className="flex flex-col gap-2">
        {peak && (
          <p className="flex flex-wrap items-baseline gap-x-2" data-testid="chart-peak">
            <Text size="2xl" weight="semibold" color="emphasized" className="tabular-nums">
              {formatFullNumber(peak.value)}
            </Text>
            <Text size="sm" color="subtle">
              {`${unit ? `${unit} ` : ''}in ${durationName(peak.length)} · busiest at ${formatX(peak.t)}`}
            </Text>
          </p>
        )}
        <TimeSeriesPlot
          data={drawn}
          peak={highlight && peak ? { key: highlight, t: peak.t, value: peak.value } : null}
          series={series}
          label={label}
          reducedMotion={reducedMotion}
          selection={selected}
          onSelect={select}
          formatX={formatX}
          yMax={yMax}
          height={height}
        />
      </div>
    );
  }

  return (
    <ContentBlock className={className} role="group" aria-label={title}>
      <ContentBlock.Header
        actions={
          <SegmentedControl aria-label={`${title} view`} size="small" value={view} onValueChange={(next) => setView(next === 'table' ? 'table' : 'chart')}>
            <SegmentedControl.Item value="chart">Chart</SegmentedControl.Item>
            <SegmentedControl.Item value="table">Table</SegmentedControl.Item>
          </SegmentedControl>
        }
      >
        {title}
      </ContentBlock.Header>
      <ContentBlock.Content>
        {body}
        {!error && !(loading && shown.length === 0) && (
          <p id={summaryId} className="text-xs text-content-subtle" data-testid="chart-summary">
            {summary}
          </p>
        )}
        {footnote}
      </ContentBlock.Content>
    </ContentBlock>
  );
}

export default memo(TimeSeriesChart);
