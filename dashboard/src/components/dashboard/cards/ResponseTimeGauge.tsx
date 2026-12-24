'use client';

// Response-time percentiles for the range: p50, p95 and p99 exactly as the
// server worked them out from its mergeable latency distribution. Nothing
// here averages or estimates a percentile. One meter per percentile on a
// shared scale with the warning and critical thresholds marked, the value
// always written out in ms, and a table view of the same figures. A
// percentile the server doesn't know shows "No data", never 0 ms.
import { memo, useId, useState } from 'react';
import { Card, CardContent, CardHeader, CardTitle } from '@/components/layout/SectionCard';
import { Table, type TableColumn } from '@/yads/components/Table';
import Meter from '@/components/charts/Meter';
import ViewSwitch, { type ChartView } from '@/components/charts/ViewSwitch';
import {
  DEFAULT_LATENCY_THRESHOLDS,
  latencyScaleMax,
  latencyStatus,
  latencyTone,
  type LatencyThresholds,
} from '@/utils/latency';

export interface LatencyFigures {
  p50Ms: number | null;
  p95Ms: number | null;
  p99Ms: number | null;
  averageMs: number | null;
}

interface ResponseTimeGaugeProps {
  latency: LatencyFigures;
  thresholds?: LatencyThresholds;
}

const TITLE = 'Response time percentiles';

function ms(value: number): string {
  return `${Math.round(value).toLocaleString('en-US')} ms`;
}

interface Row {
  key: string;
  name: string;
  description: string;
  value: number | null;
}

/** The card's text summary, from the same figures as the meters and the table. */
function describeLatency(rows: readonly Row[], averageMs: number | null, t: LatencyThresholds): string {
  if (rows.every((r) => r.value === null)) return 'No request in this range has a duration, so no percentile is known.';
  const parts = rows.map((r) => (r.value === null ? `${r.name} no data` : `${r.name} ${ms(r.value)}`));
  const mean = averageMs === null ? '' : ` Mean ${ms(averageMs)}.`;
  return `${parts.join(', ')}.${mean} Thresholds: warning at ${t.warnMs} ms, critical at ${t.criticalMs} ms.`;
}

function ResponseTimeGauge({ latency, thresholds = DEFAULT_LATENCY_THRESHOLDS }: ResponseTimeGaugeProps) {
  const [view, setView] = useState<ChartView>('chart');
  const summaryId = useId();
  const rows: Row[] = [
    { key: 'p50', name: 'p50', description: 'Half of requests', value: latency.p50Ms },
    { key: 'p95', name: 'p95', description: '95% of requests', value: latency.p95Ms },
    { key: 'p99', name: 'p99', description: '99% of requests', value: latency.p99Ms },
  ];
  const max = latencyScaleMax(rows.map((r) => r.value), thresholds);
  const none = rows.every((r) => r.value === null);
  const status = (v: number | null) => (v === null ? 'No data' : latencyStatus(v, thresholds));

  const columns: TableColumn<Row>[] = [
    { key: 'name', header: 'Percentile', renderCell: (r) => r.name },
    { key: 'value', header: 'Response time (ms)', numeric: true, align: 'right', renderCell: (r) => (r.value === null ? 'No data' : Math.round(r.value).toLocaleString('en-US')) },
    { key: 'status', header: 'Status', renderCell: (r) => status(r.value) },
  ];

  return (
    <Card className="hover:shadow-md transition-shadow" role="group" aria-label={TITLE}>
      <CardHeader className="flex flex-row items-start justify-between gap-3 space-y-0 pb-2">
        <div>
          <CardTitle className="text-sm font-semibold uppercase tracking-wide">{TITLE}</CardTitle>
          {none && (
            <p className="text-xs text-muted-foreground mt-1 normal-case tracking-normal">
              Duration is unavailable for this range (generic CLF lines may omit it).
            </p>
          )}
        </div>
        <ViewSwitch label={TITLE} value={view} onChange={setView} />
      </CardHeader>
      <CardContent className="space-y-4">
        {view === 'table' ? (
          <div data-testid="latency-table">
            <Table label={TITLE} columns={columns} data={rows} idKey="key" density="compact" />
          </div>
        ) : (
          <div className="space-y-4" role="group" aria-label={`${TITLE}, scale 0 to ${max.toLocaleString('en-US')} ms`} aria-describedby={summaryId}>
            {rows.map((r) => (
              <Meter
                key={r.key}
                label={r.name}
                description={r.description}
                value={r.value}
                max={max}
                valueText={r.value === null ? 'No data' : ms(r.value)}
                tone={r.value === null ? 'neutral' : latencyTone(r.value, thresholds)}
                status={r.value === null ? undefined : latencyStatus(r.value, thresholds)}
                marks={[thresholds.warnMs, thresholds.criticalMs]}
              />
            ))}
          </div>
        )}
        <p className="text-sm text-muted-foreground" data-testid="latency-mean">
          Mean {latency.averageMs === null ? 'no data' : ms(latency.averageMs)}
        </p>
        <p id={summaryId} className="text-xs text-content-subtle" data-testid="latency-summary">
          {describeLatency(rows, latency.averageMs, thresholds)}
        </p>
      </CardContent>
    </Card>
  );
}

export default memo(ResponseTimeGauge);
