// What a rule would do on its latest closed window, measured by the server
// (testAlertRule). Nothing is sent or stored: this replaces v3's "test alert",
// which sent real notifications from the browser.
import { Badge } from '@/yads/components/Badge';
import { Banner } from '@/yads/components/Banner';
import { Button } from '@/yads/components/Button';
import { Dialog } from '@/yads/components/Dialog';
import { errorText } from '@/api/client';
import { useTimeFormat } from '@/hooks/useTimeFormat';
import { STATE_LABELS, parameterInfo } from '@/utils/alert-rules';
import type { AlertMeasure, AlertRuleTestResult } from '@/utils/types/alerting';

export interface RuleTestDialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  ruleName: string;
  /** null while the server measures. */
  result: AlertRuleTestResult | null;
  error: unknown;
  agents: ReadonlyArray<{ id: string; name: string }>;
}

const UNAVAILABLE: Record<string, string> = {
  no_data: 'No data in the window.',
  client_ips_not_stored: 'Not available: summaries keep no client addresses.',
  not_summarized: 'Not available: not summarized.',
};

const REASON: Record<string, string> = {
  incomplete_window: 'Part of the window had no data.',
  no_data: 'No data in the window.',
};

function formatValue(value: number): string {
  return Number.isInteger(value) ? value.toLocaleString('en-US') : value.toLocaleString('en-US', { maximumFractionDigits: 2 });
}

function Measure({ m }: { m: AlertMeasure }) {
  const info = parameterInfo(m.parameter);
  const unit = info.unit === '%' ? '%' : info.unit ? ` ${info.unit}` : '';
  let text: string;
  if (m.unavailable) text = UNAVAILABLE[m.unavailable] ?? m.unavailable;
  else if (m.items) text = m.items.length === 0 ? 'Nothing listed.' : m.items.map((i) => `${i.key} (${formatValue(i.count)})`).join(', ');
  else if (m.value !== null) text = `${formatValue(m.value)}${unit}`;
  else text = 'No value.';
  return (
    <li className="flex flex-col gap-0.5">
      <span className="flex flex-wrap items-center gap-2">
        <span className="font-semibold text-content-emphasized">{info.label}</span>
        {m.met === true && <Badge color="red">Over the threshold</Badge>}
        {m.met === false && <Badge color="green">Within the threshold</Badge>}
      </span>
      <span className="text-sm break-words text-content-subtle">
        {text}
        {m.threshold !== null ? ` · threshold ${formatValue(m.threshold)}${unit}` : ''}
      </span>
    </li>
  );
}

export default function RuleTestDialog({ open, onOpenChange, ruleName, result, error, agents }: RuleTestDialogProps) {
  const { formatRange } = useTimeFormat();
  const agentName = (id: string) => agents.find((a) => a.id === id)?.name ?? id;
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <Dialog.Popup width={640}>
        <Dialog.Title>{`Test “${ruleName}”`}</Dialog.Title>
        <Dialog.Body>
          <div className="flex flex-col gap-4" role="status" aria-live="polite">
            <p className="text-sm text-content-subtle">
              The server measured the latest closed window. Nothing was sent and nothing was stored.
            </p>
            {error !== null && error !== undefined ? (
              <Banner type="danger" title="The rule could not be tested">
                {errorText(error)}
              </Banner>
            ) : result === null ? (
              <p className="text-content-subtle">Measuring…</p>
            ) : (
              <>
                <Banner type={result.triggered ? 'warning' : 'success'} title={result.triggered ? 'This window would raise an alert.' : 'This window would not raise an alert.'} />
                {result.agents.length === 0 && <p className="text-content-subtle">No agent you can see is watched by this rule.</p>}
                {result.agents.map((a) => {
                  const state = STATE_LABELS[a.status];
                  return (
                    <section key={a.agentId} aria-label={agentName(a.agentId)} className="flex flex-col gap-2 rounded-lg border border-surface-border p-3">
                      <span className="flex flex-wrap items-center gap-2">
                        <span className="font-semibold text-content-emphasized">{agentName(a.agentId)}</span>
                        <Badge color={state.tone}>{state.label}</Badge>
                      </span>
                      <span className="text-sm text-content-subtle">
                        {formatRange(a.windowStart, a.windowEnd, { noSeconds: true })}
                        {a.reason ? ` · ${REASON[a.reason] ?? a.reason}` : !a.complete ? ' · part of the window had no data' : ''}
                      </span>
                      <ul className="flex flex-col gap-2">
                        {a.measures.map((m) => (
                          <Measure key={m.parameter} m={m} />
                        ))}
                      </ul>
                    </section>
                  );
                })}
              </>
            )}
          </div>
          <div className="mt-4 flex justify-end">
            <Dialog.Close render={<Button appearance="secondary">Close</Button>} />
          </div>
        </Dialog.Body>
      </Dialog.Popup>
    </Dialog>
  );
}
