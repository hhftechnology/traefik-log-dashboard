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
import BarChart from '@/components/charts/BarChart';
import TimeRangeControl from '@/components/dashboard/TimeRangeControl';
import SummaryStatus from '@/components/dashboard/SummaryStatus';
import type { SummaryData, SummarySectionProps, TrafficMetrics } from '@/hooks/useSummaries';
import { distinctLabel, topN, type TopList } from '@/utils/top-n';
import { statusGroups } from '@/utils/summary-figures';
import { selectionStore, useSelected } from '@/utils/stores/selection-store';

interface RankingProps {
  title: string;
  /** Plural noun for the values, such as "services". */
  noun: string;
  /** The table's first column heading, such as "Service". */
  keyHeader: string;
  icon: LucideIcon;
  list: TopList;
  limit: number;
  /** Every request in the range, from the totals. */
  rangeTotal: number | null;
  mono?: boolean;
  /** The selected row key, when the ranking is linked to the shared selection. */
  selection?: string | null;
  onSelect?: (key: string | null) => void;
}

export function Ranking({ title, noun, keyHeader, icon: Icon, list, limit, rangeTotal, mono = false, selection, onSelect }: RankingProps) {
  const { rows, other, total, distinct } = topN(list, limit);
  const listTotal = total ?? rangeTotal;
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
          <BarChart
            label={`${title}, largest first`}
            rows={rows.map((row) => ({ key: row.key, value: row.requests }))}
            other={{ label: `Other${hidden > 0 ? ` (${distinct.exact ? hidden : `${hidden}+`} ${noun})` : ''}`, value: other }}
            total={listTotal}
            unit="requests"
            keyHeader={keyHeader}
            mono={mono}
            selection={selection}
            onSelect={onSelect}
            testId="ranking"
          />
        )}
      </CardContent>
    </Card>
  );
}

const selectService = (key: string | null) => selectionStore.select({ service: key });

function TrafficFigures({ data, topItemsLimit }: { data: SummaryData; topItemsLimit: number }) {
  // A service picked here is highlighted in the log table (D#184).
  const service = useSelected('service');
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
        <Ranking
          title="Top Services"
          keyHeader="Service"
          noun="services"
          icon={Server}
          list={traffic.top.services}
          limit={topItemsLimit}
          rangeTotal={rangeTotal}
          selection={service}
          onSelect={selectService}
        />
        <Ranking title="Top Routers" keyHeader="Router" noun="routers" icon={Network} list={traffic.top.routers} limit={topItemsLimit} rangeTotal={rangeTotal} />
        <Ranking title="Top Routes" keyHeader="Path" noun="paths" icon={Route} list={traffic.top.paths} limit={topItemsLimit} rangeTotal={rangeTotal} mono />
        <Ranking title="Top Hosts" keyHeader="Host" noun="hosts" icon={Globe} list={traffic.top.hosts} limit={topItemsLimit} rangeTotal={rangeTotal} />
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
