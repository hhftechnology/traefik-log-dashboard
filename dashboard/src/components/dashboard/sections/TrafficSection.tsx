'use client';

// Traffic: service, router, route and host rankings for the selected range,
// read from the server's summaries. Each ranking shows its total and an
// "Other" row, so the rows always add up to every request in the range, not
// only the ones listed (#188, #21). The number of rows comes from the
// runtime config (trafficTopItemsLimit).
import { memo } from 'react';
import { Globe, Network, Route, Server } from 'lucide-react';
import type { LucideIcon } from 'lucide-react';
import { Card, CardContent, CardHeader, CardTitle } from '@/components/layout/SectionCard';
import { formatNumber } from '@/utils/utils';
import HealthBar from '@/components/dashboard/cards/HealthBar';
import TimeRangeControl from '@/components/dashboard/TimeRangeControl';
import SummaryStatus from '@/components/dashboard/SummaryStatus';
import type { SummaryData, SummarySectionProps, TrafficMetrics } from '@/hooks/useSummaries';
import { distinctLabel, topN, type TopList } from '@/utils/top-n';
import { statusGroups } from '@/utils/summary-figures';

interface RankingProps {
  title: string;
  /** Plural noun for the values, such as "services". */
  noun: string;
  icon: LucideIcon;
  list: TopList;
  limit: number;
  /** Every request in the range, from the totals. */
  rangeTotal: number | null;
  mono?: boolean;
}

export function Ranking({ title, noun, icon: Icon, list, limit, rangeTotal, mono = false }: RankingProps) {
  const { rows, other, total, distinct } = topN(list, limit);
  const listTotal = total ?? rangeTotal;
  const max = Math.max(1, ...rows.map((row) => row.requests), other ?? 0);
  const hidden = distinct.count - rows.length;
  const unknown = rows.length === 0 && other === null;
  const empty = rows.length === 0 && other === 0;

  return (
    <Card className="hover:shadow-md transition-shadow" role="group" aria-label={title}>
      <CardHeader className="flex flex-row items-start justify-between space-y-0 pb-2">
        <div>
          <CardTitle className="text-sm font-semibold uppercase tracking-wide">{title}</CardTitle>
          <p className="text-xs text-muted-foreground mt-1" data-testid="ranking-summary">
            {listTotal === null ? 'Total not known' : `${formatNumber(listTotal)} requests`} · {distinctLabel(distinct)} {noun}
          </p>
        </div>
        <Icon className="h-5 w-5 text-primary" aria-hidden />
      </CardHeader>
      <CardContent>
        {unknown ? (
          <p className="text-sm text-muted-foreground text-center py-8">Not known for this range yet</p>
        ) : empty ? (
          <p className="text-sm text-muted-foreground text-center py-8">No {noun} in this range</p>
        ) : (
          <ol className="space-y-1" aria-label={`${title}, largest first`}>
            {rows.map((row) => (
              <li key={row.key} className="relative flex items-center gap-3 px-3 py-2 rounded-md hover:bg-muted/50 transition-colors">
                <div className="absolute inset-y-0 left-0 bg-primary/5 rounded-md" style={{ width: `${(row.requests / max) * 100}%` }} aria-hidden />
                <span className={`relative flex-1 min-w-0 truncate ${mono ? 'font-mono text-xs' : 'text-sm font-medium'}`} title={row.key}>
                  {row.key || '(none)'}
                </span>
                <span className="relative text-sm font-semibold tabular-nums shrink-0">{formatNumber(row.requests)}</span>
              </li>
            ))}
            {(other === null || other > 0) && (
              <li className="relative flex items-center gap-3 px-3 py-2 rounded-md border-t border-dashed" data-testid="ranking-other">
                {other !== null && (
                  <div className="absolute inset-y-0 left-0 bg-muted rounded-md" style={{ width: `${(other / max) * 100}%` }} aria-hidden />
                )}
                <span className="relative flex-1 min-w-0 text-sm text-muted-foreground">
                  Other{hidden > 0 ? ` (${distinct.exact ? hidden : `${hidden}+`} ${noun})` : ''}
                </span>
                <span className="relative text-sm font-semibold tabular-nums shrink-0">{other === null ? '—' : formatNumber(other)}</span>
              </li>
            )}
          </ol>
        )}
      </CardContent>
    </Card>
  );
}

function TrafficFigures({ data, topItemsLimit }: { data: SummaryData; topItemsLimit: number }) {
  const traffic: TrafficMetrics = data.traffic;
  const groups = statusGroups(data);
  const rangeTotal = traffic.totals.requests;
  const success = groups ? groups.status2xx + groups.status3xx : null;

  return (
    <>
      <HealthBar
        label="Response mix"
        shareLabel="successful"
        emptyText="No requests in this range."
        segments={[
          { label: '2xx and 3xx', count: success, color: 'var(--success)', variant: 'success' },
          { label: '4xx', count: groups ? groups.status4xx : null, color: 'var(--warning)', variant: 'warning' },
          { label: '5xx', count: groups ? groups.status5xx : null, color: 'var(--destructive)', variant: 'destructive' },
        ]}
      />
      <div className="grid grid-cols-1 lg:grid-cols-2 gap-6">
        <Ranking title="Top Services" noun="services" icon={Server} list={traffic.top.services} limit={topItemsLimit} rangeTotal={rangeTotal} />
        <Ranking title="Top Routers" noun="routers" icon={Network} list={traffic.top.routers} limit={topItemsLimit} rangeTotal={rangeTotal} />
        <Ranking title="Top Routes" noun="paths" icon={Route} list={traffic.top.paths} limit={topItemsLimit} rangeTotal={rangeTotal} mono />
        <Ranking title="Top Hosts" noun="hosts" icon={Globe} list={traffic.top.hosts} limit={topItemsLimit} rangeTotal={rangeTotal} />
      </div>
    </>
  );
}

function TrafficSection({ summary, range, onRangeChange, topItemsLimit }: SummarySectionProps) {
  const { data, loading, error, reload } = summary;
  return (
    <section className="space-y-6" aria-labelledby="traffic-heading">
      <header className="flex flex-col gap-3 md:flex-row md:items-start md:justify-between">
        <h2 id="traffic-heading" className="text-base font-semibold">Traffic</h2>
        <TimeRangeControl
          value={range}
          onChange={onRangeChange}
          interval={data?.traffic.interval ?? null}
          sizeBytes={data ? data.traffic.totals.sizeBytes : undefined}
        />
      </header>
      {data ? <TrafficFigures data={data} topItemsLimit={topItemsLimit} /> : <SummaryStatus loading={loading} error={error} onRetry={reload} />}
    </section>
  );
}

export default memo(TrafficSection);
