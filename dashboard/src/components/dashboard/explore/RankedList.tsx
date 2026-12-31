// A ranking whose rows open what is behind them. The bar shows a row's share
// of the largest one; a row that can't be filtered by is plain text, so it
// never looks like it leads somewhere.
import { ChevronRight } from 'lucide-react';
import { Icon } from '@/yads/components/Icon';
import { cn } from '@/yads/lib/cn';
import { focusRing } from '@/yads/lib/focus';
import { formatNumber } from '@/utils/utils';

export interface RankedRow {
  key: string;
  /** Shown in place of an empty key. */
  label?: string;
  count: number;
  /** Set when the row leads to its requests. */
  onSelect?: () => void;
}

interface RankedRowItemProps extends Omit<RankedRow, 'key' | 'label'> {
  label: string;
  max: number;
  mono?: boolean;
  /** Names the action for assistive technology, before the row's value. */
  action?: string;
}

export function RankedRowItem({ label, count, onSelect, max, mono = false, action = 'Explore' }: RankedRowItemProps) {
  const content = (
    <>
      <span
        aria-hidden
        className="absolute inset-y-0 left-0 rounded-input bg-data-viz-categorical-06/20"
        style={{ width: `${(count / Math.max(1, max)) * 100}%` }}
      />
      <span className={cn('relative min-w-0 flex-1 truncate text-left', mono ? 'font-mono text-sm' : 'text-base')} title={label}>
        {label}
      </span>
      <span className="relative shrink-0 text-base font-semibold tabular-nums">{formatNumber(count)}</span>
    </>
  );
  const layout = 'relative flex min-h-8 w-full items-center gap-3 rounded-input px-3 py-1';
  if (!onSelect) {
    return (
      <div className={cn(layout, 'pr-9')}>
        {content}
      </div>
    );
  }
  return (
    <button
      type="button"
      aria-label={`${action} ${label}, ${formatNumber(count)} requests`}
      onClick={onSelect}
      className={cn(layout, 'group cursor-pointer hover:bg-surface-canvas-overlay', focusRing)}
    >
      {content}
      <Icon icon={ChevronRight} className="relative -mr-1 text-content-subtle group-hover:text-content-emphasized" />
    </button>
  );
}

export function RankedList({ rows, label, mono, action }: { rows: RankedRow[]; label: string; mono?: boolean; action?: string }) {
  const max = Math.max(1, ...rows.map((row) => row.count));
  return (
    <ol className="flex flex-col gap-1" aria-label={label}>
      {rows.map((row) => (
        <li key={row.key}>
          <RankedRowItem label={row.label ?? row.key} count={row.count} onSelect={row.onSelect} max={max} mono={mono} action={action} />
        </li>
      ))}
    </ol>
  );
}
