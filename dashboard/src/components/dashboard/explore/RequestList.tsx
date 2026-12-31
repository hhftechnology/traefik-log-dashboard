// The loaded requests, newest first. A row opens in place to show the whole
// record, and each value there narrows the exploration to itself.
import { memo, type ReactNode } from 'react';
import { ChevronRight } from 'lucide-react';
import { Icon } from '@/yads/components/Icon';
import { Badge } from '@/yads/components/Badge';
import { Token } from '@/yads/components/Token';
import { cn } from '@/yads/lib/cn';
import { focusRing } from '@/yads/lib/focus';
import { CountryLabel } from '@/components/geo/CountryFlag';
import { countryName } from '@/utils/geography';
import { useTimeFormat } from '@/hooks/useTimeFormat';
import { httpMethodHue, httpStatusHue } from '@/utils/status-badge';
import { FACETS, facetValue, isFilterable, type AccessLogRecord, type ExploreFilters, type Facet } from '@/utils/explore';
import { formatBytes } from '@/utils/utils';

export const rowId = (id: string) => `request-${id}`;

const FIELD_LABEL: Record<Facet, string> = {
  service: 'Service',
  router: 'Router',
  host: 'Host',
  path: 'Path',
  status: 'Status',
  method: 'Method',
};

export function formatMs(value: number | null): string {
  if (value === null) return '—';
  if (value >= 10_000) return `${(value / 1000).toFixed(1)} s`;
  return `${value < 10 ? Number(value.toFixed(1)) : Math.round(value)} ms`;
}

function Fields({ record, filters, onNarrow }: { record: AccessLogRecord; filters: ExploreFilters; onNarrow: (facet: Facet, value: string) => void }) {
  const { formatDateTime } = useTimeFormat();
  const plain: [string, ReactNode][] = [
    ['Time', formatDateTime(record.time)],
    ['Client address', record.clientIp],
    ['Duration', record.durationMs === null ? null : formatMs(record.durationMs)],
    ['Response size', record.sizeBytes === null ? null : formatBytes(record.sizeBytes)],
    ['Entry point', record.entryPoint],
    ['Country', record.countryCode && <CountryLabel key="country" code={record.countryCode}>{countryName(record.countryCode)}</CountryLabel>],
  ];
  return (
    <dl className="grid grid-cols-[auto_minmax(0,1fr)] items-center gap-x-4 gap-y-2 pt-1 pb-4 pl-8 text-base">
      {FACETS.map((facet) => {
        const value = facetValue(record, facet);
        return (
          <div key={facet} className="contents">
            <dt className="text-sm text-content-subtle">{FIELD_LABEL[facet]}</dt>
            <dd className="min-w-0">
              {isFilterable(facet, value) && value !== filters[facet] ? (
                <Token size="small" className="max-w-full" title={value} onClick={() => onNarrow(facet, value)}>
                  <span className="sr-only">Only {FIELD_LABEL[facet].toLowerCase()} </span>
                  {value}
                </Token>
              ) : (
                <span className="break-all">{value ?? '—'}</span>
              )}
            </dd>
          </div>
        );
      })}
      {plain.map(([label, value]) => (
        <div key={label} className="contents">
          <dt className="text-sm text-content-subtle">{label}</dt>
          <dd className="min-w-0 break-all">{value ?? '—'}</dd>
        </div>
      ))}
    </dl>
  );
}

interface RequestListProps {
  records: AccessLogRecord[];
  filters: ExploreFilters;
  openId: string | null;
  onOpen: (id: string | null) => void;
  onNarrow: (facet: Facet, value: string) => void;
}

function RequestList({ records, filters, openId, onOpen, onNarrow }: RequestListProps) {
  const { formatTime } = useTimeFormat();
  return (
    <ul aria-label="Requests, newest first" className="divide-y divide-surface-border border-y border-surface-border">
      {records.map((record) => {
        const open = record.id === openId;
        const details = `${rowId(record.id)}-details`;
        return (
          <li key={record.id}>
            <button
              type="button"
              id={rowId(record.id)}
              aria-expanded={open}
              aria-controls={open ? details : undefined}
              onClick={() => onOpen(open ? null : record.id)}
              className={cn(
                'flex min-h-10 w-full cursor-pointer flex-wrap items-center gap-x-2 gap-y-1 rounded-input px-2 py-2 text-left hover:bg-surface-canvas-overlay sm:flex-nowrap',
                focusRing,
              )}
            >
              <Icon icon={ChevronRight} className={cn('size-4 shrink-0 text-content-subtle transition-transform motion-reduce:transition-none', open && 'rotate-90')} />
              <Badge color={record.status === null ? 'neutral' : httpStatusHue(record.status)}>{record.status ?? 'No status'}</Badge>
              <Badge color={httpMethodHue(record.method ?? undefined)}>{record.method ?? '—'}</Badge>
              <span className="order-last w-full min-w-0 truncate pl-6 font-mono text-sm sm:order-none sm:w-auto sm:flex-1 sm:pl-0">{record.path ?? '—'}</span>
              <span className="ml-auto shrink-0 text-sm font-semibold tabular-nums">{formatMs(record.durationMs)}</span>
              <time dateTime={record.time} className="shrink-0 text-sm text-content-subtle tabular-nums">
                {formatTime(record.time)}
              </time>
            </button>
            {open && (
              <div id={details}>
                <Fields record={record} filters={filters} onNarrow={onNarrow} />
              </div>
            )}
          </li>
        );
      })}
    </ul>
  );
}

export default memo(RequestList);
