// The time range the overview and traffic sections read (#187), and what the
// server says it actually covered: the effective from and to (the server
// widens a range to whole buckets), whether part of it isn't summarized yet,
// and the bytes sent in it (#19).
import { useState } from 'react';
import { SegmentedControl } from '@/yads/components/SegmentedControl';
import { Field } from '@/yads/components/Field';
import { Badge } from '@/yads/components/Badge';
import { Button } from '@/yads/components/Button';
import { Input } from '@/yads/components/Input';
import type { Schemas } from '@/api/client';
import { useFormCheck } from '@/hooks/useFormCheck';
import { RANGE_PRESETS, rangeKey, type RangePreset, type SummaryRange } from '@/hooks/useSummaries';
import { formatBytes } from '@/utils/utils';
import { MAX_RANGE_DAYS, rangeProblems } from '@/utils/validate';

type Interval = Schemas['Interval'];

const PRESET_LABEL: Record<RangePreset, string> = {
  '1h': '1 hour',
  '24h': '24 hours',
  '7d': '7 days',
  '30d': '30 days',
};

const GRANULARITY_LABEL: Record<NonNullable<Interval['granularity']>, string> = {
  minute: 'minute summaries',
  hour: 'hourly summaries',
  day: 'daily summaries',
};

const dateTime = new Intl.DateTimeFormat(undefined, { dateStyle: 'medium', timeStyle: 'short' });

export function formatRangeEnd(iso: string): string {
  const date = new Date(iso);
  return Number.isNaN(date.getTime()) ? iso : dateTime.format(date);
}

/** A datetime-local value (local time, minutes) for an ISO time. */
function toLocalInput(iso: string): string {
  const date = new Date(iso);
  if (Number.isNaN(date.getTime())) return '';
  const offset = date.getTimezoneOffset() * 60_000;
  return new Date(date.getTime() - offset).toISOString().slice(0, 16);
}

export interface TimeRangeControlProps {
  value: SummaryRange;
  onChange: (range: SummaryRange) => void;
  /** What the server answered for; null while nothing has arrived. */
  interval: Interval | null;
  /** Bytes sent in the interval; null when unknown, undefined to leave it out. */
  sizeBytes?: number | null;
  /** Used for the default custom range and in tests. */
  now?: () => Date;
}

export default function TimeRangeControl({ value, onChange, interval, sizeBytes, now = () => new Date() }: TimeRangeControlProps) {
  const [editing, setEditing] = useState(value.kind === 'custom');
  const [from, setFrom] = useState(() => toLocalInput(value.kind === 'custom' ? value.from : new Date(now().getTime() - 24 * 60 * 60_000).toISOString()));
  const [to, setTo] = useState(() => toLocalInput(value.kind === 'custom' ? value.to : now().toISOString()));
  const problems = rangeProblems(from, to, { now: now().getTime(), required: true, maxDays: MAX_RANGE_DAYS });
  const check = useFormCheck({ from: problems.from, to: problems.to });

  // The range also changes from outside (Back, a link): start over from it.
  const [shown, setShown] = useState(rangeKey(value));
  if (shown !== rangeKey(value)) {
    setShown(rangeKey(value));
    setEditing(value.kind === 'custom');
    check.reset();
    if (value.kind === 'custom') {
      setFrom(toLocalInput(value.from));
      setTo(toLocalInput(value.to));
    }
  }

  const selected = editing ? 'custom' : value.kind === 'preset' ? value.preset : 'custom';

  function choose(next: string) {
    if (next === 'custom') {
      setEditing(true);
      return;
    }
    setEditing(false);
    check.reset();
    onChange({ kind: 'preset', preset: next as RangePreset });
  }

  function apply() {
    onChange({ kind: 'custom', from: new Date(from).toISOString(), to: new Date(to).toISOString() });
  }

  return (
    <div className="flex flex-col gap-2" data-testid="time-range">
      <div className="flex flex-wrap items-center gap-2">
        <SegmentedControl aria-label="Time range" size="small" value={selected} onValueChange={(next) => choose(String(next))}>
          {RANGE_PRESETS.map((preset) => (
            <SegmentedControl.Item key={preset} value={preset}>
              {PRESET_LABEL[preset]}
            </SegmentedControl.Item>
          ))}
          <SegmentedControl.Item value="custom">Custom</SegmentedControl.Item>
        </SegmentedControl>
        {interval && !interval.complete && (
          <Badge color="amber" title="Part of this range isn't summarized yet, so its figures may still grow.">
            Incomplete
          </Badge>
        )}
      </div>

      {selected === 'custom' && (
        <form
          className="flex flex-wrap items-start gap-2"
          noValidate
          onSubmit={(event) => {
            event.preventDefault();
            if (check.passes(event.currentTarget)) apply();
          }}
        >
          <Field label="From" className="w-full sm:w-52" error={check.error('from')}>
            <Input size="small" type="datetime-local" {...check.field('from', from, setFrom)} />
          </Field>
          <Field label="To" className="w-full sm:w-52" error={check.error('to')}>
            <Input size="small" type="datetime-local" {...check.field('to', to, setTo)} />
          </Field>
          {/* Level with the inputs, below their 24px labels and 8px gap. */}
          <Button type="submit" size="small" appearance="secondary" className="sm:mt-8">
            Apply
          </Button>
        </form>
      )}

      <p className="text-sm text-content-subtle" aria-live="polite">
        {interval ? (
          <>
            <span>
              {formatRangeEnd(interval.from)} to {formatRangeEnd(interval.to)}
            </span>
            {interval.granularity && <span> · from {GRANULARITY_LABEL[interval.granularity]}</span>}
            {sizeBytes !== undefined && (
              <span> · {sizeBytes === null ? 'bytes sent unknown' : `${formatBytes(sizeBytes)} sent`}</span>
            )}
          </>
        ) : (
          <span>Reading the selected range…</span>
        )}
      </p>
    </div>
  );
}
