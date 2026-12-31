// A value against a scale: the response-time percentiles, a resource's
// used share. A name, a thin bar on a track and the value as text, always
// visible, with a status word beside it so color is never the only sign.
// role="meter" carries the value for assistive tech. A value the server
// doesn't know shows "No data" and no bar, never a bar at zero. Threshold
// ticks sit on the track. Nothing animates (reduced motion has nothing to
// turn off).
import { memo } from 'react';
import { TONE_FILL, type StatusTone } from '@/utils/status-badge';

export interface MeterProps {
  /** The meter's name, such as "p95". */
  label: string;
  /** Null when unknown: "No data", no bar. */
  value: number | null;
  /** The scale's end; the scale starts at 0. */
  max: number;
  /** The value as text, such as "180 ms". */
  valueText: string;
  tone: StatusTone;
  /** The tone in words, such as "Under 200 ms". */
  status?: string;
  /** Points on the scale to mark, such as thresholds. */
  marks?: readonly number[];
  /** A short line under the name, such as "95% of requests". */
  description?: string;
  /** Write the status under the bar; off when the card already shows it (a badge). */
  statusShown?: boolean;
}

function Meter({ label, value, max, valueText, tone, status, marks = [], description, statusShown = true }: MeterProps) {
  const known = value !== null;
  const width = known ? Math.min(100, Math.max(0, (value / max) * 100)) : 0;
  const text = known ? valueText : 'No data';
  return (
    <div className="space-y-1" data-testid="meter">
      <div className="flex items-baseline gap-2">
        <span className="text-sm font-semibold">{label}</span>
        {description && <span className="text-xs text-content-subtle">{description}</span>}
        <span className="ml-auto text-sm font-semibold tabular-nums" data-testid="meter-value">{text}</span>
      </div>
      <div
        className="relative h-2 w-full rounded-full bg-surface-background-subtle"
        {...(known
          ? {
              role: 'meter',
              'aria-label': label,
              'aria-valuemin': 0,
              'aria-valuemax': max,
              'aria-valuenow': Math.min(max, Math.max(0, value)),
              'aria-valuetext': status ? `${valueText}, ${status}` : valueText,
            }
          : { 'aria-hidden': true })}
      >
        {known && width > 0 && (
          <div className="h-full rounded-full" data-tone={tone} style={{ width: `${width}%`, backgroundColor: TONE_FILL[tone] }} />
        )}
        {marks
          .filter((m) => m > 0 && m < max)
          .map((m) => (
            <span key={m} aria-hidden className="absolute -top-0.5 h-3 w-0.5 bg-current text-content-primary opacity-60" style={{ left: `${(m / max) * 100}%` }} />
          ))}
      </div>
      {known && status && statusShown && <p className="text-xs text-content-subtle" data-testid="meter-status">{status}</p>}
    </div>
  );
}

export default memo(Meter);
