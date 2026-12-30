'use client';

// Requests by status class for the range, as bars in class order (1xx to
// 5xx, then unknown statuses and anything the server didn't itemize), each
// in its fixed status hue from status-badge.ts with its name, count and
// share as text. The rows add up to the server's total, which the card
// states; nothing is counted from the bars (#188).
import { memo } from 'react';
import { Card, CardContent, CardHeader, CardTitle } from '@/components/layout/SectionCard';
import BarChart, { type BarDatum } from '@/components/charts/BarChart';
import { formatNumber } from '@/utils/utils';
import { TONE_FILL, httpStatusTone, type StatusTone } from '@/utils/status-badge';
import { isFilterable } from '@/utils/explore';
import type { StatusBreakdown, StatusClass } from '@/utils/summary-figures';

interface StatusCodeChartProps {
  breakdown: StatusBreakdown;
  /** Share of 4xx and 5xx, as a percentage; null when unknown. */
  errorRate: number | null;
  /** Opens the requests of a status class, such as 4xx. */
  onExplore?: (status: string) => void;
}

const isStatusClass = (key: string) => isFilterable('status', key);

const TITLE = 'Status codes';

/** Each class's name and tone; the tone of a class is the tone of its first code. */
const STATUS_CLASS: Record<StatusClass, { label: string; tone: StatusTone }> = {
  '1xx': { label: '1xx Informational', tone: httpStatusTone(100) },
  '2xx': { label: '2xx Success', tone: httpStatusTone(200) },
  '3xx': { label: '3xx Redirect', tone: httpStatusTone(300) },
  '4xx': { label: '4xx Client error', tone: httpStatusTone(400) },
  '5xx': { label: '5xx Server error', tone: httpStatusTone(500) },
  unknown: { label: 'Unknown status', tone: httpStatusTone(0) },
  unitemized: { label: 'Not itemized by the server', tone: 'neutral' },
};

function StatusCodeChart({ breakdown, errorRate, onExplore }: StatusCodeChartProps) {
  const rows: BarDatum[] = breakdown.rows.map((row) => ({
    key: row.cls,
    label: STATUS_CLASS[row.cls].label,
    value: row.count,
    color: TONE_FILL[STATUS_CLASS[row.cls].tone],
  }));

  return (
    <Card className="hover:shadow-md transition-shadow" role="group" aria-label={TITLE}>
      <CardHeader className="pb-2">
        <CardTitle className="text-sm font-semibold uppercase tracking-wide">{TITLE}</CardTitle>
        <p className="mt-1 text-sm text-content-subtle" data-testid="status-total">
          {formatNumber(breakdown.total)} requests{breakdown.estimate ? ' · the server didn’t itemize every status' : ''}
        </p>
      </CardHeader>
      <CardContent className="space-y-3">
        <BarChart
          label="Requests by status class"
          rows={rows}
          total={breakdown.total}
          unit="requests"
          keyHeader="Status class"
          ranked={false}
          testId="status"
          onExplore={onExplore}
          canExplore={isStatusClass}
        />
        <div className="pt-3 border-t flex items-center justify-between">
          <span className="text-sm text-muted-foreground">Error rate (4xx and 5xx)</span>
          <span className="text-lg font-bold tabular-nums" data-testid="status-error-rate">
            {errorRate === null ? 'No data' : `${errorRate.toFixed(2)}%`}
          </span>
        </div>
      </CardContent>
    </Card>
  );
}

export default memo(StatusCodeChart);
