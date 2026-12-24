// A time-series chart in YADS chrome: a content block with its title, a
// Chart | Table switch, the chart (engine/TimeSeriesPlot) or its table view
// (ChartTableView), and a one-paragraph text summary linked to the chart by
// aria-describedby. All three read the same rows from utils/series.ts.
// Streaming updates are batched (at most one redraw a second), the value
// axis only grows within a range, and the time labels follow the reader's
// 12- or 24-hour choice.
import { memo, useId, useMemo, useState, type ReactNode } from 'react';
import { ContentBlock } from '@/yads/components/ContentBlock';
import { SegmentedControl } from '@/yads/components/SegmentedControl';
import { Skeleton } from '@/yads/components/Skeleton';
import { Banner } from '@/yads/components/Banner';
import { Button } from '@/yads/components/Button';
import type { ChartSeries } from '@/yads/components/Chart';
import { useTimeFormat } from '@/hooks/useTimeFormat';
import { hourCycleFor } from '@/utils/stores/preferences-store';
import { formatDateTime, formatTick } from '@/utils/time-format';
import { seriesMax, type SeriesRowBase } from '@/utils/series';
import { TimeSeriesPlot } from './engine/TimeSeriesPlot';
import { CHART_FLUSH_MS, useBatchedValue, useReducedMotion, useStableMax } from './engine/hooks';
import { describeSeries } from './engine/describe';
import ChartTableView from './ChartTableView';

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
  onSelect?: (start: number | null) => void;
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
  const summary = useMemo(() => describeSeries(shown, series, formatFull), [shown, series, formatFull]);
  const yMax = useStableMax(
    seriesMax(shown, series.map((s) => s.key)),
    resetKey ?? (shown.length > 0 ? `${shown[0].t}|${span}` : ''),
  );

  const selected = selection === undefined ? ownSelection : selection;
  const select = onSelect ?? setOwnSelection;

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
    body = <Skeleton className="w-full" style={{ height: height ?? 256 }} data-testid="chart-loading" />;
  } else if (view === 'table') {
    body = <ChartTableView rows={shown} series={series} label={label} formatTime={formatFull} unit={unit} />;
  } else {
    body = (
      <div role="group" aria-label={label} aria-describedby={summaryId}>
        <TimeSeriesPlot
          data={shown}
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
