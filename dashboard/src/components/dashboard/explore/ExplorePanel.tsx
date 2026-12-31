// The request explorer: any figure on the dashboard opens it on the requests
// behind that figure, and everything inside narrows further. The trail of
// filters is in the URL (useDashboardView), so Back takes the last step off.
//
// Records come from the agent's log a page at a time. Figures here describe
// the loaded records only and say so; range totals stay with the summaries.
import { useCallback, useMemo, useRef, useState } from 'react';
import { AlertTriangle, Lock, RefreshCw, SearchX } from 'lucide-react';
import { Icon } from '@/yads/components/Icon';
import { ApiError, errorText } from '@/api/client';
import { CopyButton } from '@/components/account/CopyButton';
import { Button } from '@/yads/components/Button';
import { Drawer } from '@/yads/components/Drawer';
import { SegmentedControl } from '@/yads/components/SegmentedControl';
import { Skeleton } from '@/yads/components/Skeleton';
import { Tabs } from '@/yads/components/Tabs';
import { Token } from '@/yads/components/Token';
import { useAccessLogs, type AccessLogFetcher } from '@/hooks/useAccessLogs';
import type { SummaryRange } from '@/hooks/useSummaries';
import { useTimeFormat } from '@/hooks/useTimeFormat';
import { countFacet, FACET_LABEL, FACETS, isFilterable, recordStats, type ExploreFilters, type Facet } from '@/utils/explore';
import { formatNumber } from '@/utils/utils';
import { RankedList } from './RankedList';
import RequestList, { formatMs, rowId } from './RequestList';
import RequestMap from './RequestMap';

const STATUS_CLASSES = ['2xx', '3xx', '4xx', '5xx'];
/** Facets offered under "Narrow by"; the method is one step away in a request. */
const NARROW: { facet: Facet; label: string }[] = [
  { facet: 'service', label: 'Service' },
  { facet: 'router', label: 'Router' },
  { facet: 'host', label: 'Host' },
  { facet: 'path', label: 'Path' },
  { facet: 'status', label: 'Status' },
];
const NARROW_ROWS = 5;

/** An agent's own trouble has a message worth showing; other 5xx don't. */
function problemText(error: unknown): string {
  if (error instanceof ApiError && error.code.startsWith('agent_')) return error.message;
  return errorText(error);
}

/** This view's address with the interval pinned, so a link opens the same records later. */
function pinnedLink(interval: { from: string; to: string } | null): string {
  const url = new URL(window.location.href);
  if (interval) {
    url.searchParams.delete('range');
    url.searchParams.set('from', interval.from);
    url.searchParams.set('to', interval.to);
  }
  return url.toString();
}

function Problem({ error, onRetry }: { error: unknown; onRetry: () => void }) {
  if (error instanceof ApiError && error.status === 403) {
    return (
      <div role="status" className="flex flex-col items-center gap-2 py-12 text-center">
        <Icon icon={Lock} size="x-large" className="text-content-subtle" />
        <p className="font-semibold">You don’t have permission to read this agent’s requests.</p>
        <p className="text-sm text-content-subtle">Ask an administrator for access to its logs.</p>
      </div>
    );
  }
  return (
    <div role="alert" className="flex flex-col items-center gap-3 py-12 text-center">
      <Icon icon={AlertTriangle} size="x-large" className="text-content-danger" />
      <p className="font-semibold">Couldn’t load the requests</p>
      <p className="text-sm text-content-subtle">{problemText(error)}</p>
      <Button size="small" appearance="secondary" onClick={onRetry}>
        Try again
      </Button>
    </div>
  );
}

function Stat({ label, value }: { label: string; value: string }) {
  return (
    <div className="rounded-container-inner bg-surface-background-subtle px-3 py-2">
      <dt className="text-sm text-content-subtle">{label}</dt>
      <dd className="text-lg font-semibold tabular-nums">{value}</dd>
    </div>
  );
}

interface ExploreContentProps {
  agentId: string;
  filters: ExploreFilters;
  range: SummaryRange;
  onExplore: (filters: ExploreFilters) => void;
  fetcher?: AccessLogFetcher;
}

function ExploreContent({ agentId, filters, range, onExplore, fetcher }: ExploreContentProps) {
  const { records, interval, loading, loadingMore, hasMore, error, moreError, loadMore, reload } = useAccessLogs({ agentId, filters, range, fetcher });
  const { formatRange } = useTimeFormat();
  const [openId, setOpenId] = useState<string | null>(null);
  const [facet, setFacet] = useState<Facet>('service');

  const stats = useMemo(() => recordStats(records), [records]);
  const facets = useMemo(
    () =>
      NARROW.map((entry) => ({ ...entry, counts: countFacet(records, entry.facet).filter(({ value }) => isFilterable(entry.facet, value)) })).filter(
        ({ counts }) => counts.length > 1,
      ),
    [records],
  );
  const activeFacet = facets.some((entry) => entry.facet === facet) ? facet : facets[0]?.facet;
  const trail = FACETS.filter((name) => filters[name] !== undefined);

  // A step replaces what was clicked, so focus goes to the trail it changed,
  // which also brings the top of the new results into view.
  const trailRef = useRef<HTMLDivElement>(null);
  const step = useCallback(
    (next: ExploreFilters) => {
      onExplore(next);
      trailRef.current?.focus();
    },
    [onExplore],
  );
  const narrow = useCallback((name: Facet, value: string) => step({ ...filters, [name]: value }), [filters, step]);
  const without = (name: Facet) => {
    const rest = { ...filters };
    delete rest[name];
    return rest;
  };
  const openFromMap = useCallback((id: string) => {
    setOpenId(id);
    const row = document.getElementById(rowId(id));
    row?.focus({ preventScroll: true });
    row?.scrollIntoView({ block: 'center' });
  }, []);

  return (
    <div className="flex flex-col gap-5">
      <div className="flex flex-col gap-3">
        <div ref={trailRef} tabIndex={-1} className="flex min-h-6 flex-wrap items-center gap-2 outline-none" role="group" aria-label="Filters">
          {trail.length === 0 && <span className="text-content-subtle">Every request in the range</span>}
          {trail.map((name) => {
            const label = `${FACET_LABEL[name]} ${filters[name]}`;
            return (
              <Token key={name} className="max-w-full" title={label} onRemove={() => step(without(name))}>
                {label}
              </Token>
            );
          })}
          {trail.length > 1 && (
            <Button size="small" appearance="ghost" onClick={() => step({})}>
              Clear all
            </Button>
          )}
        </div>
        <SegmentedControl
          aria-label="Status class"
          size="small"
          className="self-start"
          value={filters.status ? `${filters.status[0]}xx` : 'all'}
          onValueChange={(next) => onExplore(next === 'all' ? without('status') : { ...filters, status: String(next) })}
        >
          <SegmentedControl.Item value="all">All</SegmentedControl.Item>
          {STATUS_CLASSES.map((name) => (
            <SegmentedControl.Item key={name} value={name}>
              {name}
            </SegmentedControl.Item>
          ))}
        </SegmentedControl>
        <div className="flex flex-wrap items-center justify-between gap-2">
          <p className="text-sm text-content-subtle">{interval && formatRange(interval.from, interval.to)}</p>
          <div className="flex gap-2">
            <Button size="small" appearance="secondary" startIcon={RefreshCw} onClick={reload}>
              Refresh
            </Button>
            <CopyButton value={pinnedLink(interval)} label="Copy link" />
          </div>
        </div>
      </div>

      {error ? (
        <Problem error={error} onRetry={reload} />
      ) : loading ? (
        <div role="status" aria-busy="true" aria-label="Loading requests" className="flex flex-col gap-3">
          <Skeleton className="h-14 w-full rounded-container-inner" />
          <Skeleton appearance="subtle" className="h-24 w-full rounded-container-inner" />
          <div className="flex flex-col gap-2">
            {['w-4/5', 'w-full', 'w-2/3', 'w-11/12', 'w-3/4', 'w-5/6'].map((width) => (
              <Skeleton.Text key={width} className={width} />
            ))}
          </div>
        </div>
      ) : records.length === 0 ? (
        <div role="status" className="flex flex-col items-center gap-2 py-12 text-center">
          <Icon icon={SearchX} size="x-large" className="text-content-subtle" />
          <p className="font-semibold">No matching requests in the agent’s log</p>
          <p className="max-w-sm text-sm text-content-subtle">
            Summaries are kept longer than log records, so an older range can have totals but no requests left to read.
          </p>
        </div>
      ) : (
        <>
          <section aria-label="Loaded requests" className="flex flex-col gap-3">
            <p role="status" className="text-sm text-content-subtle">
              {hasMore ? `The ${formatNumber(records.length)} newest matching requests; older ones aren’t loaded yet` : `All ${formatNumber(records.length)} matching requests`}
            </p>
            <dl className="grid grid-cols-3 gap-2">
              <Stat label="Errors" value={stats.errorShare === null ? '—' : `${stats.errorShare.toFixed(1)}%`} />
              <Stat label="Median" value={formatMs(stats.medianMs)} />
              <Stat label="p95" value={formatMs(stats.p95Ms)} />
            </dl>
            <RequestMap records={records} selectedId={openId} onSelect={openFromMap} />
          </section>

          {activeFacet && (
            <section aria-label="Narrow by" className="flex flex-col gap-2">
              <h3 className="font-semibold">Narrow by</h3>
              <Tabs size="small" value={activeFacet} onValueChange={(next) => setFacet(next as Facet)}>
                <Tabs.List aria-label="Narrow by">
                  {facets.map((entry) => (
                    <Tabs.Tab key={entry.facet} value={entry.facet}>
                      {entry.label}
                    </Tabs.Tab>
                  ))}
                </Tabs.List>
                {facets.map((entry) => (
                  <Tabs.Panel key={entry.facet} value={entry.facet} className="pt-2">
                    <RankedList
                      label={`${entry.label} among the loaded requests`}
                      action="Only"
                      mono={entry.facet === 'path'}
                      rows={entry.counts.slice(0, NARROW_ROWS).map(({ value, count }) => ({
                        key: value,
                        count,
                        onSelect: value === filters[entry.facet] ? undefined : () => narrow(entry.facet, value),
                      }))}
                    />
                    {entry.counts.length > NARROW_ROWS && (
                      <p className="px-3 pt-1 text-sm text-content-subtle">{entry.counts.length - NARROW_ROWS} more among these requests</p>
                    )}
                  </Tabs.Panel>
                ))}
              </Tabs>
            </section>
          )}

          <section aria-label="Requests" className="flex flex-col gap-3">
            <h3 className="font-semibold">Requests</h3>
            <RequestList records={records} filters={filters} openId={openId} onOpen={setOpenId} onNarrow={narrow} />
            {moreError ? (
              <p role="alert" className="text-sm text-content-danger">
                Couldn’t load more: {problemText(moreError)}
              </p>
            ) : null}
            {hasMore && (
              <Button appearance="secondary" className="self-center" disabled={loadingMore} onClick={loadMore}>
                {loadingMore ? 'Loading…' : 'Load older requests'}
              </Button>
            )}
          </section>
        </>
      )}
    </div>
  );
}

export interface ExplorePanelProps {
  open: boolean;
  agentId: string;
  filters: ExploreFilters;
  range: SummaryRange;
  /** Moves the trail; null closes the explorer. */
  onExplore: (filters: ExploreFilters | null) => void;
  fetcher?: AccessLogFetcher;
}

export default function ExplorePanel({ open, agentId, filters, range, onExplore, fetcher }: ExplorePanelProps) {
  // While the drawer slides away its filters are gone from the URL; keep
  // showing the last ones instead of reading every request for a moment.
  const last = useRef(filters);
  if (open) last.current = filters;
  const shown = last.current;
  return (
    <Drawer open={open} onOpenChange={(next) => !next && onExplore(null)}>
      <Drawer.Popup width={680}>
        <Drawer.Header>Explore requests</Drawer.Header>
        <Drawer.Body>
          <ExploreContent agentId={agentId} filters={shown} range={range} onExplore={onExplore} fetcher={fetcher} />
        </Drawer.Body>
      </Drawer.Popup>
    </Drawer>
  );
}
