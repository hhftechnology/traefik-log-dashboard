import { SegmentedControl } from '@/yads/components/SegmentedControl';
import { useTimeFormat } from '@/hooks/useTimeFormat';
import { formatTime } from '@/utils/time-format';
import type { TimeFormatChoice } from '@/utils/stores/preferences-store';
import { AccountSection } from './AccountSection';

// A fixed afternoon time shows the difference between the two clocks.
const SAMPLE = new Date(2026, 0, 15, 15, 30, 0);

const CHOICES: { value: TimeFormatChoice; label: string }[] = [
  { value: 'auto', label: 'Automatic' },
  { value: 'h12', label: '12-hour' },
  { value: 'h23', label: '24-hour' },
];

const isChoice = (v: unknown): v is TimeFormatChoice => CHOICES.some((c) => c.value === v);

/** The user's display preferences: for now, the 12- or 24-hour clock. */
export function DisplaySection() {
  const { choice, setChoice, formatTime: formatOwn } = useTimeFormat();
  const auto = formatTime(SAMPLE, { noSeconds: true });
  return (
    <AccountSection
      id="display"
      title="Display"
      description="How times appear in logs, charts, alerts and section headers. Kept in this browser for your account."
    >
      <div className="flex flex-col gap-2">
        <span className="text-sm font-semibold text-content-primary" aria-hidden>
          Time format
        </span>
        <SegmentedControl
          aria-label="Time format"
          value={choice}
          onValueChange={(value: unknown) => {
            if (isChoice(value)) setChoice(value);
          }}
        >
          {CHOICES.map((c) => (
            <SegmentedControl.Item key={c.value} value={c.value}>
              {c.label}
            </SegmentedControl.Item>
          ))}
        </SegmentedControl>
        <p className="text-sm text-content-subtle" data-testid="time-format-sample">
          {choice === 'auto'
            ? `Automatic follows your browser's language: ${auto}.`
            : `Times look like ${formatOwn(SAMPLE, { noSeconds: true })}.`}
        </p>
      </div>
    </AccountSection>
  );
}
