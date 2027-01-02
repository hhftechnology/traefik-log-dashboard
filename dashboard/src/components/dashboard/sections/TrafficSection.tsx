'use client';

// Traffic: service, router, route and host rankings for the selected range,
// read from the server's summaries. Each ranking shows its total and an
// "Other" row, so the rows always add up to every request in the range, not
// only the ones listed (#188, #21). The number of rows comes from the
// runtime config (trafficTopItemsLimit).
import { memo, useState, type ReactNode } from 'react';
import { Compass, Globe, Network, Route, Server } from 'lucide-react';
import { Icon } from '@/yads/components/Icon';
import type { LucideIcon } from 'lucide-react';
import { Card, CardContent, CardHeader, CardTitle } from '@/components/layout/SectionCard';
import { Button } from '@/yads/components/Button';
import { formatNumber } from '@/utils/utils';
import { isFilterable, NOT_AVAILABLE, type ExploreFilters, type Facet } from '@/utils/explore';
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
  /** What the values filter requests by; without it the rows lead nowhere. */
  facet?: Facet;
  onExplore?: (filters: ExploreFilters) => void;
  /** Drawn before a value, such as a country's flag. */
  mark?: (key: string) => ReactNode;
  /** Shown under the ranking, such as a link for the selected row. */
  footer?: ReactNode;
}

export function Ranking({ title, noun, keyHeader, icon, list, limit, rangeTotal, mono = false, selection, onSelect, facet, onExplore, mark, footer }: RankingProps) {
  const [expanded, setExpanded] = useState(false);
  const { rows, other, total, distinct } = topN(list, expanded ? Infinity : limit);
  const listTotal = total ?? rangeTotal;
  const hidden = distinct.count - rows.length;
  const unknown = rows.length === 0 && other === null;
  const empty = rows.length === 0 && other === 0;

  return (
    <Card role="group" aria-label={title}>
      <CardHeader className="flex flex-row items-start justify-between space-y-0 pb-2">
        <div>
          <CardTitle>{title}</CardTitle>
          <p className="mt-1 text-sm text-content-subtle" data-testid="ranking-summary">
            {listTotal === null ? 'Total not known' : `${formatNumber(listTotal)} requests`} · {distinctLabel(distinct)} {noun}
          </p>
        </div>
        <Icon icon={icon} size="large" className="text-action-primary-background" />
      </CardHeader>
      <CardContent>
        {unknown ? (
          <p className="text-sm text-content-subtle text-center py-8">Not known for this range yet</p>
        ) : empty ? (
          <p className="text-sm text-content-subtle text-center py-8">No {noun} in this range</p>
        ) : (
          <>
          <BarChart
            label={`${title}, largest first`}
            rows={rows.map((row) => ({ key: row.key, label: row.key === NOT_AVAILABLE ? '(none)' : undefined, value: row.requests }))}
            other={{ label: `Other${hidden > 0 ? ` (${distinct.exact ? hidden : `${hidden}+`} ${noun})` : ''}`, value: other }}
            total={listTotal}
            unit="requests"
            keyHeader={keyHeader}
            mono={mono}
            mark={mark}
            selection={selection}
            onSelect={onSelect}
            testId="ranking"
            onExplore={facet && onExplore ? (key) => onExplore({ [facet]: key }) : undefined}
            canExplore={facet && ((key) => isFilterable(facet, key))}
          />
          {distinct.count > limit && (
            <Button size="small" appearance="ghost" className="mt-2" aria-expanded={expanded} onClick={() => setExpanded(!expanded)}>
              {expanded ? 'Show fewer' : `Show ${distinct.exact ? 'all' : 'the top'} ${distinct.count} ${noun}`}
            </Button>
          )}
          </>
        )}
        {footer}
      </CardContent>
    </Card>
  );
}

const selectService = (key: string | null) => selectionStore.select({ service: key });

type OnExplore = (filters: ExploreFilters) => void;
/** Shows where a service or router is reached from, on the Geography tab (T27.7). */
type OnWhereFrom = (reach: { by: 'service' | 'router'; name: string }) => void;

function WhereFromLink({ by, name, onWhereFrom }: { by: 'service' | 'router'; name: string; onWhereFrom: OnWhereFrom }) {
  return (
    <Button size="small" appearance="ghost" className="mt-2" startIcon={Compass} onClick={() => onWhereFrom({ by, name })}>
      <span className="truncate">
        Where <span className="font-mono">{name}</span> is reached from
      </span>
    </Button>
  );
}

interface TrafficFiguresProps {
  data: SummaryData;
  topItemsLimit: number;
  onExplore?: OnExplore;
  onWhereFrom?: OnWhereFrom;
}

function TrafficFigures({ data, topItemsLimit, onExplore, onWhereFrom }: TrafficFiguresProps) {
  // A service picked here is highlighted in the log table (D#184).
  const service = useSelected('service');
  // A router picked here only offers where it is reached from.
  const [router, setRouter] = useState<string | null>(null);
  const reachable = (key: string | null): key is string => !!key && key !== NOT_AVAILABLE;
  const traffic: TrafficMetrics = data.traffic;
  const groups = statusGroups(data);
  const rangeTotal = traffic.totals.requests;
  const byStatus = (status: string) => onExplore && (() => onExplore({ status }));

  return (
    <>
      <HealthBar
        label="Response mix"
        shareLabel="successful"
        emptyText="No requests in this range."
        segments={[
          { label: '2xx', count: groups ? groups.status2xx : null, color: 'var(--success)', variant: 'success', onSelect: byStatus('2xx') },
          { label: '3xx', count: groups ? groups.status3xx : null, color: 'var(--info)', variant: 'info', healthy: true, onSelect: byStatus('3xx') },
          { label: '4xx', count: groups ? groups.status4xx : null, color: 'var(--warning)', variant: 'warning', onSelect: byStatus('4xx') },
          { label: '5xx', count: groups ? groups.status5xx : null, color: 'var(--content-danger)', variant: 'destructive', onSelect: byStatus('5xx') },
        ]}
      />
      <div className="grid grid-cols-1 lg:grid-cols-2 gap-4">
        <Ranking
          title="Top services"
          keyHeader="Service"
          noun="services"
          icon={Server}
          list={traffic.top.services}
          limit={topItemsLimit}
          rangeTotal={rangeTotal}
          selection={service}
          onSelect={selectService}
          facet="service"
          onExplore={onExplore}
          footer={onWhereFrom && reachable(service) ? <WhereFromLink by="service" name={service} onWhereFrom={onWhereFrom} /> : null}
        />
        <Ranking
          title="Top routers"
          keyHeader="Router"
          noun="routers"
          icon={Network}
          list={traffic.top.routers}
          limit={topItemsLimit}
          rangeTotal={rangeTotal}
          facet="router"
          onExplore={onExplore}
          selection={onWhereFrom ? router : undefined}
          onSelect={onWhereFrom ? setRouter : undefined}
          footer={onWhereFrom && reachable(router) ? <WhereFromLink by="router" name={router} onWhereFrom={onWhereFrom} /> : null}
        />
        <Ranking title="Top routes" keyHeader="Path" noun="paths" icon={Route} list={traffic.top.paths} limit={topItemsLimit} rangeTotal={rangeTotal} facet="path" onExplore={onExplore} mono />
        <Ranking title="Top hosts" keyHeader="Host" noun="hosts" icon={Globe} list={traffic.top.hosts} limit={topItemsLimit} rangeTotal={rangeTotal} facet="host" onExplore={onExplore} />
      </div>
    </>
  );
}

function TrafficSection({
  summary,
  range,
  onRangeChange,
  topItemsLimit,
  onExplore,
  onWhereFrom,
}: SummarySectionProps & { onExplore?: OnExplore; onWhereFrom?: OnWhereFrom }) {
  const { data, loading, error, reload } = summary;
  return (
    <section className="space-y-4" aria-labelledby="traffic-heading">
      <header className="flex flex-col gap-3 md:flex-row md:items-start md:justify-between">
        <h2 id="traffic-heading" className="text-base font-semibold">Traffic</h2>
        <TimeRangeControl
          value={range}
          onChange={onRangeChange}
          interval={data?.traffic.interval ?? null}
          sizeBytes={data ? data.traffic.totals.sizeBytes : undefined}
        />
      </header>
      {data ? <TrafficFigures data={data} topItemsLimit={topItemsLimit} onExplore={onExplore} onWhereFrom={onWhereFrom} /> : <SummaryStatus tab="traffic" loading={loading} error={error} onRetry={reload} />}
    </section>
  );
}

export default memo(TrafficSection);
