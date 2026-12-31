'use client';

import { memo } from 'react';
import { Card, CardContent, CardHeader, CardTitle } from '@/components/layout/SectionCard';
import { Badge } from '@/yads/components/Badge';
import { Token } from '@/yads/components/Token';
import { variantHue } from '@/utils/status-badge';

interface Segment {
  label: string;
  /** Null when the server doesn't know; never drawn as zero. */
  count: number | null;
  color: string;
  variant: 'success' | 'warning' | 'destructive' | 'neutral' | 'info';
  /** Counts toward the share at the right; by default the success segment does. */
  healthy?: boolean;
  /** Opens the requests behind the segment. */
  onSelect?: () => void;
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
    ? Math.round((segments.reduce((sum, s) => sum + ((s.healthy ?? s.variant === 'success') ? (s.count ?? 0) : 0), 0) / total) * 100)
    : null;

  return (
    <Card className="hover:shadow-md transition-shadow" role="group" aria-label={label}>
      <CardHeader className="pb-2">
        <div className="flex items-center justify-between">
          <CardTitle className="text-sm font-semibold uppercase tracking-wide">{label}</CardTitle>
          {healthPercentage !== null && (
            <span
              className={`text-lg font-bold tabular-nums ${
                healthPercentage >= 80 ? 'text-success' : healthPercentage >= 50 ? 'text-warning' : 'text-content-danger'
              }`}
              title={`${healthPercentage}% ${shareLabel}`}
            >
              {healthPercentage}% <span className="text-sm font-normal text-content-subtle">{shareLabel}</span>
            </span>
          )}
        </div>
      </CardHeader>
      <CardContent>
        {healthPercentage === null ? (
          <p className="text-sm text-content-subtle">{known ? emptyText : 'Not known for this range yet.'}</p>
        ) : (
          <div className="flex h-3 w-full overflow-hidden rounded-full bg-surface-background-subtle" aria-hidden>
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
          {segments.map((segment) => {
            const text = `${segment.count === null ? '—' : segment.count.toLocaleString()} ${segment.label}`;
            // A status is a Badge; one that leads somewhere is a Token.
            return segment.onSelect && segment.count ? (
              <Token
                key={segment.label}
                size="small"
                startIcon={<span className="size-2 rounded-full" style={{ backgroundColor: segment.color }} />}
                onClick={segment.onSelect}
              >
                <span className="sr-only">Explore </span>
                {text}
              </Token>
            ) : (
              <Badge key={segment.label} color={segment.variant === 'neutral' ? 'neutral' : variantHue(segment.variant)}>
                {text}
              </Badge>
            );
          })}
        </div>
      </CardContent>
    </Card>
  );
}

export default memo(HealthBar);
