// The chart engine adapter for time series: Recharts 3 inside the YADS chart
// container, legend and tooltip. It only draws what it is given. Rows come
// from utils/series.ts (one per bucket of the selected range, so the time
// axis never moves), gaps stay gaps (no line is drawn across a null), real
// zeros sit on the axis, and a bucket that isn't fully summarized gets a
// hollow marker. No fetching, no totals and no animation in here: YADS charts
// never animate (isAnimationActive is off on every mark and the tooltip).
import { useId, useRef } from 'react';
import { Area, AreaChart, CartesianGrid, ReferenceDot, ReferenceLine, Tooltip, XAxis, YAxis } from 'recharts';
import {
  ChartActiveRow,
  ChartContainer,
  ChartLegend,
  ChartTooltip,
  axisLine,
  chartGridProps,
  chartTooltipWrapperStyle,
  cursorHighlight,
  formatFullNumber,
  surface,
  useChart,
  useVisibleSeries,
  xAxisProps,
  yAxisProps,
  type ChartSeries,
} from '@/yads/components/Chart';
import { niceMax } from '@/yads/components/Chart/axes';
import { rowValue, type SeriesRowBase } from '@/utils/series';

export interface TimeSeriesPlotProps {
  /** One row per bucket, from utils/series.ts. */
  data: readonly SeriesRowBase[];
  /** The series to draw, by row key, in a fixed order (colors follow it). */
  series: readonly ChartSeries[];
  /** What the chart shows, as a sentence: its accessible name. */
  label: string;
  /** The current theme; marks follow the YADS tokens, so nothing re-mounts on a switch. */
  theme?: 'light' | 'dark';
  /** Drop the last transitions (tooltip movement) as well. */
  reducedMotion?: boolean;
  /** The selected bucket's start, kept across updates because it is a time, not an index. */
  selection?: number | null;
  /** A click, Enter on the focused chart or a table row button selects that bucket; again clears it. */
  onSelect?: (start: number | null) => void;
  /** A bucket start as an axis label and tooltip heading. */
  formatX: (start: number) => string;
  /** Upper bound of the value axis; hold it steady while streaming (useStableMax). */
  yMax?: number;
  height?: number;
}

const formatValue = (value: unknown) => (typeof value === 'number' ? formatFullNumber(value) : 'No data');

const EDGE_WIDTH = 1.5;

/**
 * The hollow marker on a bucket that isn't fully summarized: one reference
 * dot per such bucket and series, so the cost grows with the unfinished
 * buckets (usually one), not with every point on the line.
 */
function IncompleteMarker(props: { cx?: number; cy?: number; stroke?: string }) {
  const { cx, cy, stroke } = props;
  if (cx === undefined || cy === undefined) return <g />;
  return <circle data-incomplete="true" cx={cx} cy={cy} r={3.5} fill={surface} stroke={stroke} strokeWidth={1.5} strokeDasharray="2 2" />;
}

/** Above this many buckets the hidden screen-reader table is replaced by a pointer to the Table view. */
export const HIDDEN_TABLE_MAX_ROWS = 120;

function Plot({
  data,
  formatX,
  selection,
  yMax,
  reducedMotion,
  gradientId,
  onActivate,
}: Pick<TimeSeriesPlotProps, 'data' | 'formatX' | 'selection' | 'yMax' | 'reducedMotion'> & {
  gradientId: string;
  onActivate?: (index: number) => void;
}) {
  const chart = useChart();
  const series = useVisibleSeries();
  const wide = chart?.wide ?? true;
  const y = yAxisProps({ lines: 5 });
  const top = yMax !== undefined && yMax > 0 ? niceMax(yMax, 5) : undefined;

  return (
    <AreaChart
      data={data as unknown as Record<string, unknown>[]}
      margin={{ top: 4, right: 8, bottom: 0, left: 0 }}
      accessibilityLayer
      onClick={
        onActivate
          ? (state) => {
              if (state.activeTooltipIndex != null) onActivate(Number(state.activeTooltipIndex));
            }
          : undefined
      }
    >
      {onActivate ? <ChartActiveRow /> : null}
      <defs>
        {series.map((s) => (
          <linearGradient key={s.key} id={`${gradientId}-${s.key}`} x1="0" y1="0" x2="0" y2="1">
            <stop offset="0%" stopColor={s.color} stopOpacity={0.35} />
            <stop offset="100%" stopColor={s.color} stopOpacity={0} />
          </linearGradient>
        ))}
      </defs>
      <CartesianGrid {...chartGridProps} />
      {/* Times are wide, so the axis drops labels until they fit side by side. */}
      <XAxis dataKey="t" {...xAxisProps({ wide, count: data.length })} interval="equidistantPreserveStart" minTickGap={16} tickFormatter={(value: number) => formatX(value)} />
      <YAxis {...y} domain={top === undefined ? y.domain : [0, top]} />
      <Tooltip
        cursor={{ stroke: cursorHighlight, strokeWidth: 1 }}
        isAnimationActive={false}
        wrapperStyle={reducedMotion ? { ...chartTooltipWrapperStyle, transition: 'none' } : chartTooltipWrapperStyle}
        content={<ChartTooltip formatLabel={(value) => formatX(Number(value))} formatValue={formatValue} />}
      />
      {selection !== null && selection !== undefined ? (
        <ReferenceLine x={selection} stroke={axisLine} strokeWidth={1} strokeDasharray="4 4" ifOverflow="hidden" />
      ) : null}
      {series.map((s) => (
        <Area
          key={s.key}
          dataKey={s.key}
          name={s.label}
          type="monotone"
          stroke={s.color}
          strokeWidth={EDGE_WIDTH}
          fill={`url(#${gradientId}-${s.key})`}
          fillOpacity={1}
          connectNulls={false}
          isAnimationActive={false}
          dot={false}
          activeDot={{ r: 4, fill: s.color, stroke: surface, strokeWidth: 2 }}
        />
      ))}
      {series.flatMap((s) =>
        data
          .filter((row) => row.state === 'incomplete' && rowValue(row, s.key) !== null)
          .map((row) => (
            <ReferenceDot
              key={`incomplete-${s.key}-${row.t}`}
              x={row.t}
              y={rowValue(row, s.key) as number}
              stroke={s.color}
              ifOverflow="hidden"
              shape={IncompleteMarker}
            />
          )),
      )}
    </AreaChart>
  );
}

export function TimeSeriesPlot({
  data,
  series,
  label,
  theme,
  reducedMotion = false,
  selection = null,
  onSelect,
  formatX,
  yMax,
  height = 256,
}: TimeSeriesPlotProps) {
  const gradientId = useId().replace(/:/g, '');
  // The latest selection, for the click handler, without re-creating it.
  const selected = useRef(selection);
  selected.current = selection;

  const activate = onSelect
    ? (index: number) => {
        const row = data[index];
        if (!row) return;
        onSelect(selected.current === row.t ? null : row.t);
      }
    : undefined;

  return (
    <div data-chart-engine="recharts" data-theme={theme} data-reduced-motion={reducedMotion ? 'true' : undefined}>
      <ChartContainer
        series={series}
        data={data as unknown as Record<string, unknown>[]}
        xKey="t"
        label={label}
        height={height}
        swatch="colorSwatch"
        formatX={(value) => formatX(Number(value))}
        formatY={formatValue}
        onRowActivate={activate}
        header={<ChartLegend type="horizontal" />}
        table={
          data.length > HIDDEN_TABLE_MAX_ROWS ? (
            <table>
              <caption>{label}</caption>
              <tbody>
                <tr>
                  <td>{`${data.length} intervals: switch this chart to its Table view to read every value.`}</td>
                </tr>
              </tbody>
            </table>
          ) : undefined
        }
      >
        <Plot
          data={data}
          formatX={formatX}
          selection={selection}
          yMax={yMax}
          reducedMotion={reducedMotion}
          gradientId={gradientId}
          onActivate={activate}
        />
      </ChartContainer>
    </div>
  );
}
