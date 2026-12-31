'use client';

import { memo } from 'react';
import { AlertCircle, AlertTriangle, Zap } from 'lucide-react';
import { Card, CardContent, CardHeader, CardTitle } from '@/components/layout/SectionCard';
import { Badge } from '@/yads/components/Badge';
import { Button } from '@/yads/components/Button';
import { ScrollRegion } from '@/components/layout/ScrollRegion';
import type { SummaryData } from '@/hooks/useSummaries';

export interface Signal {
  id: string;
  title: string;
  description: string;
  severity: 'critical' | 'warning' | 'info';
  /** The status class whose requests are behind the signal. */
  status?: string;
}

const severityConfig = {
  critical: { dot: 'bg-content-danger', label: 'Critical', icon: AlertCircle },
  warning: { dot: 'bg-warning', label: 'Warning', icon: AlertTriangle },
  info: { dot: 'bg-info', label: 'Note', icon: Zap },
};

function percent(part: number, whole: number): string {
  return `${((part / whole) * 100).toFixed(1)}%`;
}

/**
 * Signals worth a look in the selected range, read from the server's
 * summaries only: agents that are down, error and latency levels, alerts
 * that fired and a range that isn't fully summarized yet.
 */
export function deriveSignals({ overview, traffic }: SummaryData): Signal[] {
  const signals: Signal[] = [];
  const { agents, requests, latency, alerts } = overview;

  if (agents.offline > 0) {
    signals.push({
      id: 'agents-offline',
      title: `${agents.offline} of ${agents.total} agent${agents.total === 1 ? '' : 's'} offline`,
      description: 'Offline or refusing the dashboard’s token at the last check.',
      severity: 'critical',
    });
  }

  const total = requests.total;
  if (total !== null && total > 0) {
    const e5 = requests.errors5xx ?? 0;
    const e4 = requests.errors4xx ?? 0;
    if (e5 / total >= 0.05) {
      signals.push({ id: 'errors-5xx', title: `Server errors at ${percent(e5, total)}`, description: `${e5.toLocaleString()} 5xx answers in this range.`, severity: 'critical', status: '5xx' });
    } else if (e5 / total >= 0.01) {
      signals.push({ id: 'errors-5xx', title: `Server errors at ${percent(e5, total)}`, description: `${e5.toLocaleString()} 5xx answers in this range.`, severity: 'warning', status: '5xx' });
    }
    if (e4 / total >= 0.1) {
      signals.push({ id: 'errors-4xx', title: `Client errors at ${percent(e4, total)}`, description: `${e4.toLocaleString()} 4xx answers in this range.`, severity: 'warning', status: '4xx' });
    }
  }

  if (latency.p95Ms !== null && latency.p95Ms > 1000) {
    signals.push({ id: 'latency-p95', title: `Slow answers: p95 ${Math.round(latency.p95Ms)} ms`, description: '5% of requests took longer than this.', severity: 'info' });
  }

  if (alerts.triggered > 0) {
    signals.push({ id: 'alerts', title: `${alerts.triggered} alert${alerts.triggered === 1 ? '' : 's'} triggered`, description: 'See alert history for details.', severity: 'warning' });
  }

  const unsummarized = traffic.series.filter((bucket) => !bucket.complete).length;
  if (!overview.interval.complete || unsummarized > 0) {
    signals.push({
      id: 'incomplete',
      title: 'Range not fully summarized',
      description: unsummarized > 0
        ? `${unsummarized} of ${traffic.series.length} intervals are still being summarized or have no data.`
        : 'Part of this range is still being summarized.',
      severity: 'info',
    });
  }

  return signals;
}

interface ActiveSignalsProps {
  signals: Signal[];
  onExplore?: (status: string) => void;
}

function ActiveSignals({ signals, onExplore }: ActiveSignalsProps) {
  return (
    <Card className="hover:shadow-md transition-shadow h-full" role="group" aria-label="Active signals">
      <CardHeader className="pb-2">
        <div className="flex items-center justify-between">
          <CardTitle className="text-sm font-semibold uppercase tracking-wide">
            Active Signals
          </CardTitle>
          <Badge color="neutral" className="tabular-nums">
            {signals.length}
          </Badge>
        </div>
      </CardHeader>
      <CardContent>
        {signals.length === 0 ? (
          <div className="flex flex-col items-center justify-center py-8 text-content-subtle">
            <div className="w-10 h-10 rounded-full bg-success-muted flex items-center justify-center mb-3">
              <Zap className="h-5 w-5 text-success" aria-hidden />
            </div>
            <p className="text-sm">All systems normal</p>
          </div>
        ) : (
          <ScrollRegion label="Active signals" className="h-[220px]">
            <ul className="space-y-3">
              {signals.map((signal) => {
                const config = severityConfig[signal.severity];
                return (
                  <li key={signal.id} className="flex items-start gap-3">
                    <div className={`w-2 h-2 rounded-full mt-1.5 shrink-0 ${config.dot}`} aria-hidden />
                    <div className="flex-1 min-w-0">
                      <p className="text-base font-semibold leading-tight">
                        <span className="sr-only">{config.label}: </span>
                        {signal.title}
                      </p>
                      <p className="mt-0.5 text-sm text-content-subtle">{signal.description}</p>
                      {onExplore && signal.status && (
                        <Button size="small" appearance="secondary" className="mt-2" onClick={() => onExplore(signal.status!)}>
                          See {signal.status} requests
                        </Button>
                      )}
                    </div>
                  </li>
                );
              })}
            </ul>
          </ScrollRegion>
        )}
      </CardContent>
    </Card>
  );
}

export default memo(ActiveSignals);
