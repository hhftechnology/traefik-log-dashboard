'use client';

import { memo } from 'react';
import { ChevronRight, TrendingUp, TrendingDown } from 'lucide-react';
import { Icon } from '@/yads/components/Icon';
import type { LucideIcon } from 'lucide-react';
import { Card, CardContent } from '@/components/layout/SectionCard';
import { Badge } from '@/yads/components/Badge';
import { cn } from '@/yads/lib/cn';
import { variantHue } from '@/utils/status-badge';
import SparklineChart from '@/components/charts/SparklineChart';

interface KpiCardProps {
  title: string;
  value: string;
  description?: string;
  trend?: number;
  /** Values over the range, oldest first; null is a gap. */
  sparklineData?: readonly (number | null)[];
  icon: LucideIcon;
  colorVariant?: 'default' | 'success' | 'warning' | 'destructive' | 'info';
  /**
   * Marks a figure the server flags: incomplete while part of the range isn't
   * summarized yet, estimate when the figure is a bound or an approximation.
   */
  marker?: 'incomplete' | 'estimate';
  /** Where the figure leads; makes the whole card a button. */
  action?: { label: string; onSelect: () => void };
}

const markerText = {
  incomplete: { label: 'Incomplete', title: 'Part of this range isn\u2019t summarized yet, so this figure may still grow.' },
  estimate: { label: 'Estimate', title: 'This figure is an estimate or a lower bound.' },
};

// The card clips its content, so the focus ring is drawn inside the edge.
const focusRingInset = 'outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-focus-focus-outer-border';

const variantStyles = {
  default: 'text-content-primary',
  success: 'text-success',
  warning: 'text-warning',
  destructive: 'text-content-danger',
  info: 'text-info',
};

function KpiCard({
  title,
  value,
  description,
  trend,
  sparklineData,
  icon,
  colorVariant = 'default',
  marker,
  action,
}: KpiCardProps) {
  const tone = variantStyles[colorVariant];

  return (
    <Card className={cn('relative overflow-hidden', action && 'hover:bg-surface-background-subtle')} role="group" aria-label={title}>
      {action && (
        <button
          type="button"
          aria-label={action.label}
          title={action.label}
          onClick={action.onSelect}
          className={cn('absolute inset-0 z-10 cursor-pointer rounded-[inherit]', focusRingInset)}
        />
      )}
      <CardContent className="p-4 pb-0">
        <div className="flex items-start justify-between mb-1">
          <span className="flex min-h-7 flex-wrap items-center gap-1.5 text-sm text-content-subtle">
            {title}
            {marker && (
              <Badge color="amber" title={markerText[marker].title}>
                {markerText[marker].label}
              </Badge>
            )}
          </span>
          <Icon icon={icon} className="mt-1.5 shrink-0 text-content-subtle" />
        </div>
        <div className="flex items-end gap-1 mb-1">
          <span className={`text-2xl font-semibold tabular-nums ${tone}`}>{value}</span>
          {action && <Icon icon={ChevronRight} className="mb-1.5 text-content-subtle" />}
          {trend !== undefined && trend !== 0 && (
            <Badge
              color={variantHue(trend > 0 ? 'success' : 'destructive')}
              className="gap-0.5"
            >
              {trend > 0 ? <Icon icon={TrendingUp} size="small" /> : <Icon icon={TrendingDown} size="small" />}
              {trend > 0 ? '+' : ''}{trend.toFixed(1)}%
            </Badge>
          )}
        </div>
        {description && (
          <p className="mb-3 text-sm text-content-subtle">{description}</p>
        )}
      </CardContent>
      {sparklineData && sparklineData.length >= 2 && (
        <div className="px-0 -mb-1">
          {/* Chart color, not the status color: the figure above carries the status. */}
          <SparklineChart data={sparklineData} height={40} />
        </div>
      )}
    </Card>
  );
}

export default memo(KpiCard);
