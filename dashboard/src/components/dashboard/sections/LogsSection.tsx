'use client';

import { memo, useEffect, useMemo, useState, useSyncExternalStore } from 'react'; // eslint-disable-line no-restricted-syntax
import { AlertCircle, Clock } from 'lucide-react';
import { Icon } from '@/yads/components/Icon';
import { type ColumnDef } from '@tanstack/react-table';
import { Card, CardContent, CardHeader, CardTitle } from '@/components/layout/SectionCard';
import { Badge } from '@/yads/components/Badge';
import { httpMethodHue, httpStatusHue, variantHue } from '@/utils/status-badge';
import { DataTable } from '@/components/dashboard/cards/DataTable';
import { CountryLabel } from '@/components/geo/CountryFlag';
import LogDetailSheet from '@/components/dashboard/cards/LogDetailSheet';
import StreamStatusBar from '@/components/dashboard/cards/StreamStatusBar';
import ArchiveSearch from '@/components/dashboard/cards/ArchiveSearch';
import { TraefikLog, ErrorLog } from '@/utils/types';
import { useTimeFormat } from '@/hooks/useTimeFormat';
import { useOptionalLogContext } from '@/utils/contexts/LogContext';
import { formatTime as formatTimeWith, NO_TIME } from '@/utils/time-format';
import { hourCycleFor } from '@/utils/stores/preferences-store';
import { hasPermission } from '@/utils/stores/session-store';
import { tablePrefsStore } from '@/utils/stores/table-prefs-store';
import { clientAddressOf, locationCache } from '@/utils/stores/location-cache';
import { useSession } from '@/hooks/useSession';
import { logTimeText, UNKNOWN_TIME, type StreamLog } from '@/utils/utils/log-utils';
import { selectionStore, useSelected } from '@/utils/stores/selection-store';
import { selectionMatcher } from '@/utils/selection-match';
import { isFilterable, type ExploreFilters } from '@/utils/explore';
import type { SummaryRange } from '@/hooks/useSummaries';
import { countryName } from '@/utils/geography';
import { Button } from '@/yads/components/Button';
import { cn } from '@/yads/lib/cn';
import { focusRing } from '@/yads/lib/focus';

/** A flag and the country's name; a dash when the country is not known. */
function CountryCell({ code }: { code: string }) {
  if (!code) return <span className="text-xs">-</span>;
  return (
    <CountryLabel code={code} className="text-xs">
      {countryName(code)}
    </CountryLabel>
  );
}

interface LogsSectionProps {
  logs: TraefikLog[];
  errors: ErrorLog[];
  /** Opens the request explorer on the shared selection. */
  onExplore?: (filters: ExploreFilters, range?: SummaryRange) => void;
}



function formatDuration(ns: number): string {
  if (!ns || ns === 0) return '-';
  if (ns < 1000) return `${ns}ns`;
  if (ns < 1000000) return `${(ns / 1000).toFixed(1)}µs`;
  if (ns < 1000000000) return `${(ns / 1000000).toFixed(1)}ms`;
  return `${(ns / 1000000000).toFixed(2)}s`;
}

/** The error list is a glance at the newest; the table below has every record. */
const ERRORS_SHOWN = 10;

type TimeText = (value: string) => string;

/** A bucket's length in words: 30 s, 5 min, 1 h. */
function span(ms: number): string {
  if (ms < 60_000) return `${Math.round(ms / 1000)} s`;
  if (ms < 3_600_000) return `${Math.round(ms / 60_000)} min`;
  return `${Math.round(ms / 3_600_000)} h`;
}

/** Sorts by the time itself; a missing or unreadable time sorts as the oldest. */
function timeValue(row: TraefikLog): number {
  const ms = new Date(row.StartUTC || row.StartLocal).getTime();
  return Number.isNaN(ms) ? -Infinity : ms;
}

/** The server's place for a record's client, or the one a v3 record carried. */
const placeOf = (row: TraefikLog) => locationCache.get(clientAddressOf(row.ClientHost, row.ClientAddr));

// placesVersion is only there so the columns, and with them the country and
// city sort, are rebuilt when new places arrive.
const columnsFor = (formatTime: TimeText, placesVersion: number): ColumnDef<TraefikLog, unknown>[] => [
  {
    accessorFn: timeValue,
    id: 'time',
    header: 'Time',
    size: 90,
    cell: ({ row }) => (
      <span className="text-xs text-content-subtle tabular-nums">
        {logTimeText(formatTime, row.original)}
      </span>
    ),
  },
  {
    accessorFn: (row) => row.ClientHost || row.ClientAddr,
    id: 'clientIP',
    header: 'Client IP',
    size: 120,
    cell: ({ getValue }) => (
      <span className="font-mono text-xs">{getValue() as string}</span>
    ),
  },
  {
    accessorKey: 'RequestMethod',
    header: 'Method',
    size: 75,
    cell: ({ getValue }) => (
      <Badge color={httpMethodHue(getValue() as string)}>
        {getValue() as string}
      </Badge>
    ),
  },
  {
    accessorKey: 'RequestPath',
    header: 'Path',
    size: 320,
    // The whole path is in the cell, cut short only on screen: the hover title
    // and screen readers get all of it (#98, #18).
    cell: ({ getValue }) => (
      <span className="font-mono text-xs truncate block" title={getValue() as string}>
        {getValue() as string}
      </span>
    ),
  },
  {
    accessorKey: 'DownstreamStatus',
    header: 'Status',
    size: 65,
    cell: ({ getValue }) => {
      const status = getValue() as number;
      return (
        <Badge color={httpStatusHue(status)}>
          {status}
        </Badge>
      );
    },
  },
  {
    accessorKey: 'Duration',
    header: 'Duration',
    size: 85,
    cell: ({ getValue }) => (
      <span className="text-xs text-content-subtle tabular-nums">
        {formatDuration(getValue() as number)}
      </span>
    ),
  },
  {
    accessorKey: 'ServiceName',
    header: 'Service',
    size: 120,
    cell: ({ getValue }) => (
      <span className="text-xs truncate block max-w-28" title={(getValue() as string) || ''}>
        {(getValue() as string) || '-'}
      </span>
    ),
  },
  {
    accessorKey: 'RouterName',
    header: 'Router',
    size: 110,
    enableHiding: true,
    cell: ({ getValue }) => (
      <span className="text-xs truncate block max-w-25">{(getValue() as string) || '-'}</span>
    ),
  },
  {
    accessorFn: (row) => (placesVersion >= 0 ? placeOf(row)?.countryCode || row.geoCountry || '' : ''),
    id: 'geoCountry',
    header: 'Country',
    size: 150,
    enableHiding: true,
    // Sorted by the name that is shown, not by its code.
    sortingFn: (a, b, id) => countryName(a.getValue<string>(id)).localeCompare(countryName(b.getValue<string>(id)), 'en'),
    cell: ({ getValue }) => <CountryCell code={getValue<string>()} />,
  },
  {
    accessorFn: (row) => (placesVersion >= 0 ? placeOf(row)?.city || row.geoCity || '' : ''),
    id: 'geoCity',
    header: 'City',
    size: 110,
    enableHiding: true,
    cell: ({ getValue }) => <span className="text-xs truncate block" title={getValue() as string}>{(getValue() as string) || '-'}</span>,
  },
  {
    accessorKey: 'RequestHost',
    header: 'Host',
    size: 110,
    enableHiding: true,
    cell: ({ getValue }) => (
      <span className="text-xs truncate block max-w-25">{(getValue() as string) || '-'}</span>
    ),
  },
  {
    accessorKey: 'DownstreamContentSize',
    header: 'Size',
    size: 80,
    enableHiding: true,
    cell: ({ getValue }) => {
      const size = getValue() as number;
      return (
        <span className="text-xs text-content-subtle tabular-nums">
          {size ? `${(size / 1024).toFixed(1)}KB` : '-'}
        </span>
      );
    },
  },
];

const defaultHiddenColumns: Record<string, boolean> = {
  RouterName: false,
  geoCountry: false,
  geoCity: false,
  RequestHost: false,
  DownstreamContentSize: false,
};

function LogsSection({ logs, errors, onExplore }: LogsSectionProps) {
  const [selectedLog, setSelectedLog] = useState<TraefikLog | null>(null);
  const stream = useOptionalLogContext();
  const { choice } = useTimeFormat();
  const formatTime = useMemo<TimeText>(() => (value) => formatTimeWith(value, { hourCycle: hourCycleFor(choice) }), [choice]);
  const placesVersion = useSyncExternalStore(locationCache.subscribe, locationCache.getVersion, locationCache.getVersion);
  const columns = useMemo(() => columnsFor(formatTime, placesVersion), [formatTime, placesVersion]);
  // The table caches each row's values until its data changes, so a new array
  // when places arrive is what makes the country and city cells (and their
  // sort) read the new places.
  const tableData = useMemo(() => (placesVersion >= 0 ? logs.slice() : logs), [logs, placesVersion]);

  // Sort and column choice are the user's, kept in this browser (#96, D#20).
  const user = useSession().user;
  const prefsStore = tablePrefsStore();
  useSyncExternalStore(prefsStore.subscribe, prefsStore.getVersion, prefsStore.getVersion);
  const prefs = prefsStore.getLogPrefs(user?.id);
  const sorting = prefs.sorting ?? [];
  const columnVisibility = { ...defaultHiddenColumns, ...prefs.columns };
  const canLocate = hasPermission(user, 'geography:read');
  const placesShown = columnVisibility.geoCountry !== false || columnVisibility.geoCity !== false;

  // Places are asked for only while a place column is shown, and only once per address.
  // eslint-disable-next-line no-restricted-syntax -- follows the loaded records into the location cache
  useEffect(() => {
    if (!canLocate || !placesShown) return;
    const addresses = new Set<string>();
    for (const log of logs) {
      const address = clientAddressOf(log.ClientHost, log.ClientAddr);
      if (address) addresses.add(address);
    }
    void locationCache.ensure(addresses);
  }, [logs, canLocate, placesShown]);
  // The dashboard's shared selection (D#184): related rows are highlighted,
  // none hidden, and the line above the table says what is selected.
  const country = useSelected('country');
  const service = useSelected('service');
  const bucket = useSelected('bucket');
  const linked = useMemo(
    () =>
      selectionMatcher({ country, service, bucket }, (row) =>
        placesVersion >= 0 ? placeOf(row)?.countryCode || row.geoCountry || null : null,
      ),
    [country, service, bucket, placesVersion],
  );
  const linkedCount = useMemo(() => (linked ? logs.reduce((n, row) => (linked(row) ? n + 1 : n), 0) : 0), [linked, logs]);
  // The explorer can't filter by country, so a selection with one stays here.
  const exploreSelection =
    onExplore && country === null && (bucket !== null || isFilterable('service', service))
      ? () =>
          onExplore(
            isFilterable('service', service) ? { service } : {},
            bucket ? { kind: 'custom', from: new Date(bucket.start).toISOString(), to: new Date(bucket.start + bucket.stepMs).toISOString() } : undefined,
          )
      : null;
  const errorTime = (value: string) => {
    const text = formatTime(value);
    return text === NO_TIME ? UNKNOWN_TIME : text;
  };

  return (
    <section className="space-y-4" aria-labelledby="logs-heading">
      <h2 id="logs-heading" className="text-base font-semibold">Logs</h2>
      {/* Errors Card */}
      <Card>
        <CardHeader className="flex flex-row items-center justify-between space-y-0 pb-2">
          <CardTitle>Recent errors</CardTitle>
          <Icon icon={AlertCircle} size="large" className="text-content-danger" />
        </CardHeader>
        <CardContent>
          {errors.length === 0 ? (
            <p className="py-6 text-center text-sm text-content-subtle">No errors recorded</p>
          ) : (
            <div className="space-y-2">
              <div className={cn('max-h-48 space-y-2 overflow-y-auto', focusRing)} tabIndex={0} role="region" aria-label="Recent errors">
              {errors.slice(0, ERRORS_SHOWN).map((error, idx) => (
                <div key={idx} className="flex items-start gap-3 rounded-container-inner border border-surface-border p-2">
                  <div className="w-1.5 h-1.5 rounded-full bg-content-danger mt-1.5 shrink-0" />
                  <div className="flex-1 min-w-0">
                    <div className="flex items-center gap-2 mb-0.5">
                      <Badge color={variantHue(error.level === 'error' ? 'destructive' : 'warning')}>
                        {error.level}
                      </Badge>
                      <span className="text-sm text-content-subtle flex items-center gap-1">
                        <Icon icon={Clock} size="small" />
                        {errorTime(error.timestamp)}
                      </span>
                    </div>
                    <p className="text-xs font-mono text-content-primary truncate">{error.message}</p>
                  </div>
                </div>
              ))}
              </div>
              {errors.length > ERRORS_SHOWN && (
                <p className="text-sm text-content-subtle" data-testid="recent-errors-count">
                  {`Showing the latest ${ERRORS_SHOWN} errors. The table below has every loaded record.`}
                </p>
              )}
            </div>
          )}
        </CardContent>
      </Card>

      {/* Logs DataTable */}
      <Card>
        <CardHeader className="flex flex-row items-center justify-between space-y-0 pb-2">
          <div className="flex items-center gap-3">
            <CardTitle>Recent logs</CardTitle>
          </div>
        </CardHeader>
        <CardContent className="space-y-3">
          <StreamStatusBar stream={stream} shown={logs.length} />
          {linked && (
            <div className="flex flex-wrap items-center gap-2 text-sm" role="status" data-testid="linked-selection">
              <span>
                Highlighted:{' '}
                {[
                  service && `service ${service}`,
                  country && `${countryName(country)} (${country})`,
                  bucket && `${formatTime(new Date(bucket.start).toISOString())} for ${span(bucket.stepMs)}`,
                ]
                  .filter(Boolean)
                  .join(' · ')}
                . {linkedCount.toLocaleString('en-US')} of {logs.length.toLocaleString('en-US')} loaded records match.
              </span>
              {exploreSelection && (
                <Button appearance="secondary" size="small" onClick={exploreSelection}>
                  Explore requests
                </Button>
              )}
              <Button appearance="secondary" size="small" onClick={() => selectionStore.clear()}>
                Clear selection
              </Button>
            </div>
          )}
          <DataTable
            columns={columns}
            data={tableData}
            searchKey="RequestPath"
            searchPlaceholder="Search by path, IP, service..."
            onRowClick={setSelectedLog}
            getRowId={(row, index) => (row as Partial<StreamLog>).key ?? String(index)}
            sorting={sorting}
            onSortingChange={(next) => user && prefsStore.setLogPrefs(user.id, { sorting: next.map((s) => ({ id: s.id, desc: s.desc })) })}
            columnVisibility={columnVisibility}
            onColumnVisibilityChange={(next) => user && prefsStore.setLogPrefs(user.id, { columns: next })}
            virtualizeRows
            isRowLinked={linked ?? undefined}
            rowHeight={40}
            maxHeight="450px"
            label="Recent requests, newest first"
          />
        </CardContent>
      </Card>

      {stream?.agentId &&
        (hasPermission(user, 'logs:read-sensitive') ? (
          <ArchiveSearch key={stream.agentId} agentId={stream.agentId} />
        ) : (
          <p className="text-sm text-content-subtle" data-testid="archive-note">
            Older requests exist only as summaries on Overview and Traffic. Searching raw archived requests needs the
            logs:read-sensitive permission.
          </p>
        ))}

      <LogDetailSheet
        log={selectedLog}
        open={!!selectedLog}
        onOpenChange={(open) => !open && setSelectedLog(null)}
      />
    </section>
  );
}

export default memo(LogsSection);
