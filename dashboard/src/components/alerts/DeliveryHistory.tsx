// Alert history and delivery statistics, from the server. Each triggered
// alert shows its rule, agent and window, and every destination it went to
// with that delivery's status (waiting, retrying, delivered, failed,
// uncertain or cancelled), attempts and the class of the last error. The
// server never returns a URL, token or error text, so none can show here.
//
// Filters: rule, agent, period, destination type and status. The statistics
// follow the agent and period (the server counts them over those only).
import { useState, useSyncExternalStore } from 'react';
import { RefreshCw } from 'lucide-react';
import { Badge } from '@/yads/components/Badge';
import { Banner } from '@/yads/components/Banner';
import { Button } from '@/yads/components/Button';
import { Card } from '@/yads/components/Card';
import { Table, type TableColumn } from '@/yads/components/Table';
import { errorText } from '@/api/client';
import { useMountEffect } from '@/hooks/useMountEffect';
import { useTimeFormat } from '@/hooks/useTimeFormat';
import type { HistoryQuery } from '@/utils/alert-api-client';
import { ALERT_STATUS, DELIVERY_STATUS, DESTINATION_TYPE_LABELS, TRIGGER_LABELS, errorClassLabel } from '@/utils/alert-rules';
import type { NotificationStore } from '@/utils/stores/notification-store';
import type { AlertDeliveryStatus, AlertHistoryEntry, DestinationType } from '@/utils/types/alerting';
import { SelectField } from './SelectField';

export type Period = 'all' | '24h' | '7d' | '30d';

const PERIODS: ReadonlyArray<{ value: Period; label: string; ms: number | null }> = [
  { value: 'all', label: 'All history kept', ms: null },
  { value: '24h', label: 'Last 24 hours', ms: 86_400_000 },
  { value: '7d', label: 'Last 7 days', ms: 7 * 86_400_000 },
  { value: '30d', label: 'Last 30 days', ms: 30 * 86_400_000 },
];

export interface HistoryFilters {
  ruleId: string;
  agentId: string;
  period: Period;
  destinationType: string;
  status: string;
}

const ALL = '';

export const DEFAULT_FILTERS: HistoryFilters = { ruleId: ALL, agentId: ALL, period: 'all', destinationType: ALL, status: ALL };

export function filtersToQuery(f: HistoryFilters, now: number): HistoryQuery {
  const period = PERIODS.find((p) => p.value === f.period);
  return {
    ruleId: f.ruleId || null,
    agentId: f.agentId || null,
    destinationType: (f.destinationType || null) as DestinationType | null,
    status: (f.status || null) as AlertDeliveryStatus | null,
    from: period?.ms ? new Date(now - period.ms).toISOString() : null,
  };
}

export interface DeliveryHistoryProps {
  store: NotificationStore;
  /** Rules for the rule filter; entries keep the name a deleted rule had. */
  rules: ReadonlyArray<{ id: string; name: string }>;
  /** The agents the user may see, for names and the agent filter. */
  agents: ReadonlyArray<{ id: string; name: string }>;
  now?: () => number;
}

function Stat({ label, value, danger }: { label: string; value: number | string; danger?: boolean }) {
  return (
    <Card padding={3}>
      <span className="text-sm text-content-subtle">{label}</span>
      <span className={`text-2xl font-semibold ${danger ? 'text-content-danger' : 'text-content-emphasized'}`}>{value}</span>
    </Card>
  );
}

function Deliveries({ entry }: { entry: AlertHistoryEntry }) {
  if (entry.deliveries.length === 0) {
    return <span className="text-sm text-content-subtle">No delivery: no destination was enabled.</span>;
  }
  return (
    <ul className="flex flex-col gap-2" aria-label="Deliveries">
      {entry.deliveries.map((d) => {
        const status = DELIVERY_STATUS[d.status];
        const error = errorClassLabel(d.lastErrorClass);
        const name = d.destinationName ?? 'Deleted destination';
        const type = d.destinationType ? (DESTINATION_TYPE_LABELS[d.destinationType] ?? d.destinationType) : null;
        return (
          <li key={d.id} className="flex flex-col gap-0.5">
            <span className="flex flex-wrap items-center gap-2">
              <span className="font-semibold text-content-emphasized">{name}</span>
              {type && <span className="text-sm text-content-subtle">{type}</span>}
              <Badge color={status.tone}>{status.label}</Badge>
            </span>
            <span className="text-sm text-content-subtle">
              {d.attempts === 1 ? '1 attempt' : `${d.attempts} attempts`}
              {error ? ` · last error: ${error}` : ''}
              {d.target ? ` · ${d.target}` : ''}
            </span>
          </li>
        );
      })}
    </ul>
  );
}

export default function DeliveryHistory({ store, rules, agents, now = Date.now }: DeliveryHistoryProps) {
  const snapshot = useSyncExternalStore(store.subscribe, store.getSnapshot, store.getSnapshot);
  const { formatDateTime, formatRange } = useTimeFormat();
  const [filters, setFilters] = useState<HistoryFilters>(DEFAULT_FILTERS);

  useMountEffect(() => {
    void store.load(filtersToQuery(filters, now()));
  });

  const change = (patch: Partial<HistoryFilters>) => {
    const next = { ...filters, ...patch };
    setFilters(next);
    void store.load(filtersToQuery(next, now()));
  };

  const agentName = (id: string | null) => {
    if (id === null) return 'Several agents';
    return agents.find((a) => a.id === id)?.name ?? id;
  };

  if (snapshot.state === 'denied') {
    return (
      <Banner type="warning" title="You don’t have permission to see alert history.">
        Ask an administrator for the alerts:read permission, or for access to the agents you want to see.
      </Banner>
    );
  }

  const stats = snapshot.stats;
  const columns: TableColumn<AlertHistoryEntry>[] = [
    {
      key: 'triggeredAt',
      header: 'Triggered',
      renderCell: (e) => <span className="whitespace-nowrap">{formatDateTime(e.triggeredAt, { noSeconds: true })}</span>,
    },
    {
      key: 'rule',
      header: 'Rule',
      renderCell: (e) => (
        <span className="flex flex-col gap-1">
          <span className="font-semibold text-content-emphasized">
            {e.ruleName}
            {e.ruleId === null && <span className="ml-2 text-sm font-normal text-content-subtle">(deleted)</span>}
          </span>
          <span className="text-sm text-content-subtle">{TRIGGER_LABELS[e.triggerType]}</span>
          <span className="max-w-md text-sm break-words text-content-subtle">{e.message}</span>
        </span>
      ),
    },
    { key: 'agent', header: 'Agent', renderCell: (e) => agentName(e.agentId) },
    {
      key: 'window',
      header: 'Window',
      renderCell: (e) => (
        <span className="flex flex-col gap-1">
          <span>{formatRange(e.windowStart, e.windowEnd, { noSeconds: true })}</span>
          {!e.complete && <Badge color="amber">Part of the window had no data</Badge>}
        </span>
      ),
    },
    {
      key: 'status',
      header: 'Status',
      renderCell: (e) => {
        const s = ALERT_STATUS[e.deliveryStatus];
        return (
          <span title={s.description}>
            <Badge color={s.tone}>{s.label}</Badge>
          </span>
        );
      },
    },
    { key: 'deliveries', header: 'Deliveries', renderCell: (e) => <Deliveries entry={e} /> },
  ];

  const loading = snapshot.state === 'idle' || snapshot.state === 'loading';

  return (
    <div className="flex flex-col gap-4">
      <section aria-label="Alert statistics" className="flex flex-col gap-2">
        {snapshot.statsState === 'error' && (
          <Banner type="warning" title="Couldn’t load the statistics">
            {errorText(snapshot.statsError)}
          </Banner>
        )}
        <div className="grid grid-cols-2 gap-3 md:grid-cols-4 xl:grid-cols-7">
          <Stat label="Alerts" value={stats?.total ?? '—'} />
          <Stat label="Delivered" value={stats?.delivered ?? '—'} />
          <Stat label="Failed" value={stats?.failed ?? '—'} danger={Boolean(stats?.failed)} />
          <Stat label="Waiting" value={stats?.pending ?? '—'} />
          <Stat label="Uncertain" value={stats?.uncertain ?? '—'} />
          <Stat label="Not sent" value={stats?.skipped ?? '—'} />
          <Stat label="Last 24 hours" value={stats?.last24h ?? '—'} />
        </div>
        {stats && (
          <p className="text-sm text-content-subtle">
            {stats.deliveries.total === 1 ? '1 delivery' : `${stats.deliveries.total} deliveries`}: {stats.deliveries.delivered} delivered,{' '}
            {stats.deliveries.failed} failed, {stats.deliveries.pending} waiting or retrying, {stats.deliveries.uncertain} uncertain,{' '}
            {stats.deliveries.cancelled} cancelled.
          </p>
        )}
      </section>

      <div className="flex flex-wrap items-end gap-3" role="group" aria-label="Filter alert history">
        <SelectField
          className="w-52"
          label="Rule"
          value={filters.ruleId}
          options={[{ value: ALL, label: 'All rules' }, ...rules.map((r) => ({ value: r.id, label: r.name }))]}
          onChange={(ruleId) => change({ ruleId })}
        />
        <SelectField
          className="w-52"
          label="Agent"
          value={filters.agentId}
          options={[{ value: ALL, label: 'All agents you can see' }, ...agents.map((a) => ({ value: a.id, label: a.name }))]}
          onChange={(agentId) => change({ agentId })}
        />
        <SelectField
          className="w-52"
          label="Period"
          value={filters.period}
          options={PERIODS.map((p) => ({ value: p.value, label: p.label }))}
          onChange={(period) => change({ period: period as Period })}
        />
        <SelectField
          className="w-52"
          label="Destination type"
          value={filters.destinationType}
          options={[
            { value: ALL, label: 'All types' },
            ...(Object.keys(DESTINATION_TYPE_LABELS) as DestinationType[]).map((t) => ({ value: t, label: DESTINATION_TYPE_LABELS[t] })),
          ]}
          onChange={(destinationType) => change({ destinationType })}
        />
        <SelectField
          className="w-52"
          label="Status"
          value={filters.status}
          options={[
            { value: ALL, label: 'Any status' },
            ...(Object.keys(ALERT_STATUS) as AlertDeliveryStatus[]).map((s) => ({ value: s, label: ALERT_STATUS[s].label })),
          ]}
          onChange={(status) => change({ status })}
        />
        <Button appearance="secondary" startIcon={RefreshCw} onClick={() => void store.load()} disabled={loading}>
          Refresh
        </Button>
      </div>

      {snapshot.state === 'error' ? (
        <Banner
          type="danger"
          title="Couldn’t load the alert history"
          action={
            <Button size="small" onClick={() => void store.load()}>
              Try again
            </Button>
          }
        >
          {errorText(snapshot.error)}
        </Banner>
      ) : (
        <Table
          label="Alert history"
          columns={columns}
          data={snapshot.entries}
          idKey="id"
          verticalAlign="top"
          emptyState={loading ? 'Loading alert history…' : 'No alerts match these filters.'}
        />
      )}

      {snapshot.moreError !== null && (
        <Banner type="danger" title="Couldn’t load more alerts">
          {errorText(snapshot.moreError)}
        </Banner>
      )}
      {snapshot.nextCursor && (
        <div>
          <Button appearance="secondary" onClick={() => void store.loadMore()} disabled={snapshot.loadingMore}>
            {snapshot.loadingMore ? 'Loading…' : 'Show older alerts'}
          </Button>
        </div>
      )}
    </div>
  );
}
