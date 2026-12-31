// Horizontal bars for a breakdown: one row per value, its label and count as
// text, a thin bar on one shared baseline, and an "Other" row that carries
// everything not listed, so the rows always add up to the whole (#188).
//
// The whole comes from the server (`total`), never from the bars, and every
// share is a share of it. Each bar is a button: Tab reaches the list, the
// arrow keys move between bars, Enter or Space selects one (again clears),
// and onSelect hears it. A Chart | Table switch shows the same rows with
// their shares and the total, and a text summary is linked to the chart.
// Nothing animates.
import { memo, useId, useMemo, useRef, useState, type KeyboardEvent, type ReactNode } from 'react';
import { ChevronRight } from 'lucide-react';
import { Icon } from '@/yads/components/Icon';
import { Table, type TableColumn } from '@/yads/components/Table';
import { ChartSwatch, categorical, placeholder, formatFullNumber } from '@/yads/components/Chart';
import { Button } from '@/yads/components/Button';
import { cn } from '@/yads/lib/cn';
import { focusRing } from '@/yads/lib/focus';
import ViewSwitch, { type ChartView } from './ViewSwitch';

export interface BarDatum {
  /** Stable identity, also what onSelect reports. */
  key: string;
  /** Shown text; the key when omitted. */
  label?: string;
  /** Null when the server doesn't know the count: shown as "—", no bar. */
  value: number | null;
  /** The bar's fill when the color means something (a status class); one hue otherwise. */
  color?: string;
}

export interface BarChartProps {
  /** What the bars show, as a short phrase: the list's and the table's accessible name. */
  label: string;
  rows: readonly BarDatum[];
  /** Everything not in rows, from the server. Shown when not zero; null when unknown. */
  other?: { label: string; value: number | null } | null;
  /** The whole the rows and Other add up to, from the server; null when unknown. */
  total: number | null;
  /** What the values count, such as "requests". */
  unit: string;
  /** The first table column's heading, such as "Service". */
  keyHeader?: string;
  /** Rows are largest first (a ranking); false keeps their own order (status classes). */
  ranked?: boolean;
  /** Labels in the monospace face (paths). */
  mono?: boolean;
  /** The selected row key, when the parent owns the selection. */
  selection?: string | null;
  onSelect?: (key: string | null) => void;
  /**
   * Opens the requests behind a row. A row then opens them itself, or, when
   * the parent owns the selection, selects as before and gets a button of
   * its own beside it that opens them.
   */
  onExplore?: (key: string) => void;
  /** Rows onExplore takes; every row when omitted. */
  canExplore?: (key: string) => boolean;
  /** Drawn before a row's name, such as a country's flag; decoration only. */
  mark?: (key: string) => ReactNode;
  /** Start on the table instead of the bars. */
  defaultView?: ChartView;
  /** Prefix for test ids: `<id>-other`, `<id>-chart-summary`, `<id>-table`. */
  testId?: string;
}

const NONE = '—';

function share(value: number | null, total: number | null): string {
  if (value === null || total === null || total <= 0) return NONE;
  return `${((value / total) * 100).toFixed(1)}%`;
}

function count(value: number | null): string {
  return value === null ? NONE : formatFullNumber(value);
}

interface TableRow {
  key: string;
  label: string;
  value: number | null;
  kind: 'row' | 'other' | 'total';
  mark?: ReactNode;
}

/** The chart's text summary: the largest value (or every class), Other and the whole. */
function describeBars(
  label: string,
  rows: readonly BarDatum[],
  other: BarChartProps['other'],
  total: number | null,
  unit: string,
  ranked: boolean,
): string {
  const named = rows.map((r) => ({ name: (r.label ?? r.key) || '(none)', value: r.value }));
  const parts: string[] = [];
  if (named.length === 0) parts.push(`${label}: nothing listed.`);
  else if (ranked) {
    const top = named[0];
    parts.push(`${label.replace(/, largest first$/, '')}: ${named.length} shown, largest first. Largest is ${top.name} with ${count(top.value)} ${unit} (${share(top.value, total)}).`);
  } else {
    parts.push(`${label}: ${named.map((n) => `${n.name} ${count(n.value)} (${share(n.value, total)})`).join(', ')}.`);
  }
  if (other && other.value !== 0) parts.push(`${other.label}: ${count(other.value)} ${unit}.`);
  parts.push(total === null ? 'Total not known.' : `Total ${formatFullNumber(total)} ${unit}.`);
  return parts.join(' ');
}

function BarChart({
  label,
  rows,
  other = null,
  total,
  unit,
  keyHeader = 'Name',
  ranked = true,
  mono = false,
  selection,
  onSelect,
  onExplore,
  canExplore,
  mark,
  defaultView = 'chart',
  testId = 'bar',
}: BarChartProps) {
  const [view, setView] = useState<ChartView>(defaultView);
  const [ownSelection, setOwnSelection] = useState<string | null>(null);
  const summaryId = useId();
  const listRef = useRef<HTMLOListElement>(null);
  const selected = selection === undefined ? ownSelection : selection;

  const otherRow = other !== null && other.value !== 0 ? other : null;
  const max = Math.max(1, ...rows.map((r) => r.value ?? 0), otherRow?.value ?? 0);
  const summary = useMemo(() => describeBars(label, rows, other, total, unit, ranked), [label, rows, other, total, unit, ranked]);
  const colored = rows.some((r) => r.color);

  const select = (key: string) => {
    const next = selected === key ? null : key;
    if (selection === undefined) setOwnSelection(next);
    onSelect?.(next);
  };

  // Up and Down move between the bars, Home and End jump to the ends.
  const onKeyDown = (event: KeyboardEvent<HTMLOListElement>) => {
    const buttons = Array.from(listRef.current?.querySelectorAll<HTMLButtonElement>('button[data-bar]') ?? []);
    const at = buttons.findIndex((b) => b === document.activeElement);
    if (at < 0) return;
    const to =
      event.key === 'ArrowDown' ? Math.min(buttons.length - 1, at + 1)
      : event.key === 'ArrowUp' ? Math.max(0, at - 1)
      : event.key === 'Home' ? 0
      : event.key === 'End' ? buttons.length - 1
      : -1;
    if (to < 0) return;
    event.preventDefault();
    buttons[to].focus();
  };

  const tableRows: TableRow[] = [
    ...rows.map((r): TableRow => ({ key: `row:${r.key}`, label: (r.label ?? r.key) || '(none)', value: r.value, kind: 'row', mark: mark?.(r.key) })),
    ...(otherRow ? [{ key: 'other', label: otherRow.label, value: otherRow.value, kind: 'other' as const }] : []),
    { key: 'total', label: 'Total', value: total, kind: 'total' },
  ];
  const linked = selection !== undefined;
  const explorable = (row: BarDatum) => !!row.value && (canExplore?.(row.key) ?? true);

  const columns: TableColumn<TableRow>[] = [
    {
      key: 'label',
      header: keyHeader,
      renderCell: (r) => (
        <span className={cn(r.mark && 'inline-flex items-center gap-2', r.kind === 'total' && 'font-semibold', mono && r.kind === 'row' && 'font-mono text-xs')}>
          {r.mark}
          {r.label}
        </span>
      ),
    },
    { key: 'value', header: `${unit[0].toUpperCase()}${unit.slice(1)}`, numeric: true, align: 'right', renderCell: (r) => count(r.value) },
    { key: 'share', header: 'Share of total', numeric: true, align: 'right', renderCell: (r) => share(r.value, total) },
  ];

  return (
    <div className="space-y-3">
      <div className="flex justify-end">
        <ViewSwitch label={label} value={view} onChange={setView} />
      </div>
      {view === 'table' ? (
        <div className="max-h-96 overflow-auto" data-testid={`${testId}-table`}>
          <Table label={label} columns={columns} data={tableRows} idKey="key" density="compact" />
        </div>
      ) : (
        <ol ref={listRef} className="space-y-1" aria-label={label} aria-describedby={summaryId} onKeyDown={onKeyDown}>
          {rows.map((row) => {
            const name = (row.label ?? row.key) || '(none)';
            const fill = row.color ?? categorical(0);
            const explore = onExplore && explorable(row) ? () => onExplore(row.key) : null;
            const opens = explore !== null && !linked;
            const pressed = !opens && selected === row.key;
            return (
              <li key={row.key} className="flex items-center gap-1">
                <button
                  type="button"
                  data-bar=""
                  aria-pressed={opens ? undefined : pressed}
                  aria-label={opens ? `Explore ${name}, ${count(row.value)} ${unit}` : undefined}
                  title={`${name}: ${count(row.value)} ${unit} (${share(row.value, total)})`}
                  onClick={opens ? explore : () => select(row.key)}
                  className={cn('min-w-0 flex-1 cursor-pointer rounded-input px-2 py-1.5 text-left hover:bg-surface-canvas-overlay', pressed && 'bg-surface-canvas-overlay', focusRing)}
                >
                  <span className="flex items-center gap-2">
                    {colored && <ChartSwatch color={fill} aria-hidden className="shrink-0" />}
                    {mark?.(row.key)}
                    <span className={`flex-1 min-w-0 truncate ${mono ? 'font-mono text-sm' : 'text-sm font-semibold'}`}>{name}</span>
                    <span className="text-sm font-semibold tabular-nums shrink-0">{count(row.value)}</span>
                    {opens && <Icon icon={ChevronRight} className="text-content-subtle" />}
                  </span>
                  <span className="mt-1 block h-1.5 w-full" aria-hidden>
                    {row.value !== null && row.value > 0 && (
                      <span className="block h-full rounded-r-xs" data-bar-fill="" style={{ width: `${(row.value / max) * 100}%`, backgroundColor: fill }} />
                    )}
                  </span>
                </button>
                {linked && explore && (
                  <Button appearance="ghost" size="small" startIcon={ChevronRight} aria-label={`Explore ${name}, ${count(row.value)} ${unit}`} onClick={explore} />
                )}
              </li>
            );
          })}
          {otherRow && (
            <li className="px-2 py-1.5 border-t border-dashed" data-testid={`${testId}-other`}>
              <span className="flex items-center gap-2">
                {colored && <ChartSwatch color={placeholder} aria-hidden className="shrink-0" />}
                <span className="flex-1 min-w-0 text-sm text-content-subtle">{otherRow.label}</span>
                <span className="text-sm font-semibold tabular-nums shrink-0">{count(otherRow.value)}</span>
              </span>
              <span className="mt-1 block h-1.5 w-full" aria-hidden>
                {otherRow.value !== null && otherRow.value > 0 && (
                  <span className="block h-full rounded-r-xs bg-content-subtle" style={{ width: `${(otherRow.value / max) * 100}%` }} />
                )}
              </span>
            </li>
          )}
        </ol>
      )}
      <p id={summaryId} className="text-sm text-content-subtle" data-testid={`${testId}-chart-summary`}>
        {summary}
      </p>
    </div>
  );
}

export default memo(BarChart);
