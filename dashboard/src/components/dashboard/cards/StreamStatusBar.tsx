// The live stream's state above the log table: whether it is live, paused
// or reconnecting; the loaded, shown and received counts (from the log
// store and the filters, never from table rows); the row limit; pause and
// resume (#80); and a banner for records the view is missing (gaps).
import { Pause, Play } from 'lucide-react';
import { Badge } from '@/yads/components/Badge';
import { Banner } from '@/yads/components/Banner';
import { Button } from '@/yads/components/Button';
import { Select } from '@/yads/components/Select';
import { useConfig } from '@/utils/contexts/ConfigContext';
import type { useOptionalLogContext } from '@/utils/contexts/LogContext';
import { useTimeFormat } from '@/hooks/useTimeFormat';
import { rowLimitChoices } from '@/utils/stores/table-prefs-store';
import type { GapNotice } from '@/utils/utils/log-cursor';
import { formatNumber } from '@/utils/utils';

type Stream = NonNullable<ReturnType<typeof useOptionalLogContext>>;

const GAP_REASON: Record<GapNotice['reason'], string> = {
  rotated: 'the log file was rotated before it was read to the end',
  truncated: 'the log file shrank',
  source_missing: 'the log file went away',
  buffer_overflow: 'the browser read too slowly and the server dropped records',
  cursor_expired: 'the place to resume from was no longer held, so reading restarted with the most recent records',
  missing_seq: 'records were missing from the stream',
  paused_overflow: 'more records arrived while paused than the view keeps',
};

function GapBanner({ gaps }: { gaps: GapNotice[] }) {
  const { formatRange, formatTime } = useTimeFormat();
  const last = gaps[gaps.length - 1];
  if (!last) return null;
  const count = last.approxCount === null ? 'Some records are' : `About ${formatNumber(last.approxCount)} records are`;
  const range = last.from && last.to ? ` (${formatRange(last.from, last.to)})` : last.to ? ` (until ${formatTime(last.to)})` : '';
  const more = gaps.length > 1 ? ` ${gaps.length - 1} earlier gap${gaps.length > 2 ? 's' : ''} too.` : '';
  return (
    <Banner type="warning" title="Records missing from this view">
      {`${count} missing${range}: ${GAP_REASON[last.reason]}.${more}`}
    </Banner>
  );
}

function stateLabel(stream: Stream): { text: string; color: 'green' | 'amber' | 'red' | 'neutral' } {
  if (stream.isPaused) return { text: 'Paused', color: 'amber' };
  switch (stream.status.state) {
    case 'open':
      return { text: 'Live', color: 'green' };
    case 'connecting':
      return { text: 'Connecting', color: 'neutral' };
    case 'retrying':
      return { text: 'Reconnecting', color: 'amber' };
    case 'stopped':
      return { text: 'Stopped', color: 'red' };
  }
}

export default function StreamStatusBar({ stream, shown }: { stream: Stream | undefined; shown: number }) {
  const { config } = useConfig();
  if (!stream) return null;
  const state = stateLabel(stream);
  const loaded = stream.logs.length;
  const choices = rowLimitChoices(Math.max(1, config.maxLogsDisplay));
  if (!choices.includes(stream.limit)) choices.push(stream.limit);
  choices.sort((a, b) => a - b);

  return (
    <div className="space-y-3">
      <div className="flex flex-wrap items-center gap-3">
        <Badge color={state.color} data-testid="stream-state">
          {state.text}
        </Badge>
        <p className="text-sm text-content-subtle tabular-nums" data-testid="log-counts" aria-live="polite">
          {`${formatNumber(shown)} shown · ${formatNumber(loaded)} loaded · ${formatNumber(stream.received)} received`}
          {stream.isPaused && stream.pending > 0 ? ` · ${formatNumber(stream.pending)} waiting` : ''}
        </p>
        <div className="ml-auto flex items-center gap-2">
          <Select
            aria-label="Records to keep"
            value={String(stream.limit)}
            onValueChange={(value) => {
              const next = Number(value);
              if (Number.isInteger(next) && next > 0) stream.setLimit(next);
            }}
            className="w-[150px]"
          >
            {choices.map((n) => (
              <Select.Item key={n} value={String(n)}>
                {`Keep ${formatNumber(n)}`}
              </Select.Item>
            ))}
          </Select>
          <Button
            appearance="secondary"
            size="small"
            startIcon={stream.isPaused ? Play : Pause}
            onClick={() => stream.setIsPaused(!stream.isPaused)}
          >
            {stream.isPaused ? 'Resume' : 'Pause'}
          </Button>
        </div>
      </div>
      {stream.error && <p className="text-sm text-content-danger">{stream.error}</p>}
      <GapBanner gaps={stream.gaps} />
    </div>
  );
}
