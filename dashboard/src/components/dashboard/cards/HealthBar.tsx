'use client';

import { memo } from 'react';
import { Card, CardContent, CardHeader, CardTitle } from '@/components/layout/SectionCard';
import { Badge } from '@/yads/components/Badge';
import { variantHue } from '@/utils/status-badge';

interface Segment {
  label: string;
  /** Null when the server doesn't know; never drawn as zero. */
  count: number | null;
  color: string;
  variant: 'success' | 'warning' | 'destructive' | 'neutral';
}

interface HealthBarProps {
  label: string;
  segments: Segment[];
  /** What the share at the right is called, such as "online". */
  shareLabel?: string;
  /** Shown in place of the bar when nothing is known or counted. */
  emptyText?: string;
}

function HealthBar({ label, segments, shareLabel = 'healthy', emptyText = 'Nothing to show for this range.' }: HealthBarProps) {
  const known = segments.every((s) => s.count !== null);
  const total = segments.reduce((sum, s) => sum + (s.count ?? 0), 0);
  // No figure at all is "unknown", never 100%: an empty range isn't healthy.
  const healthPercentage = known && total > 0
    ? Math.round(((segments.find((s) => s.variant === 'success')?.count ?? 0) / total) * 100)
    : null;

  return (
    <Card className="hover:shadow-md transition-shadow" role="group" aria-label={label}>
      <CardHeader className="pb-2">
        <div className="flex items-center justify-between">
          <CardTitle className="text-sm font-semibold uppercase tracking-wide">{label}</CardTitle>
          {healthPercentage !== null && (
            <span
              className={`text-lg font-bold tabular-nums ${
                healthPercentage >= 80 ? 'text-success' : healthPercentage >= 50 ? 'text-warning' : 'text-destructive'
              }`}
              title={`${healthPercentage}% ${shareLabel}`}
            >
              {healthPercentage}% <span className="text-xs font-medium text-muted-foreground">{shareLabel}</span>
            </span>
          )}
        </div>
      </CardHeader>
      <CardContent>
        {healthPercentage === null ? (
          <p className="text-sm text-muted-foreground">{known ? emptyText : 'Not known for this range yet.'}</p>
        ) : (
          <div className="flex h-3 w-full overflow-hidden rounded-full bg-muted" aria-hidden>
            {segments.map((segment) => {
              if (!segment.count) return null;
              return (
                <div
                  key={segment.label}
                  className="h-full transition-all duration-500 motion-reduce:transition-none"
                  style={{ width: `${(segment.count / total) * 100}%`, backgroundColor: segment.color }}
                />
              );
            })}
          </div>
        )}

        <div className="flex flex-wrap items-center gap-3 mt-3">
          {segments.map((segment) => (
            <Badge
              key={segment.label}
              color={segment.variant === 'neutral' ? 'neutral' : variantHue(segment.variant)}
              className="gap-1.5 text-xs"
            >
              {segment.count === null ? '—' : segment.count.toLocaleString()} {segment.label}
            </Badge>
          ))}
        </div>
      </CardContent>
    </Card>
  );
}

export default memo(HealthBar);
