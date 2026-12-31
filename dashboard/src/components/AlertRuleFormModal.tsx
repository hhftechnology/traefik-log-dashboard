// Add or edit an alert rule. Every v3 rule setting is here: the trigger
// (threshold, interval report or daily summary), the report interval or
// daily time, the window, any-or-all matching, and each parameter with its
// threshold or list length. The server evaluates the rule; the preview says
// when it will, and which window the next evaluation measures.
//
// The agent list holds only the agents the user may see. Watching every
// agent needs access to every agent, as the server requires. Checks match
// the server's, and a refusal it sends is shown on the field it names.
import { useState, type FormEvent } from 'react';
import { CalendarClock } from 'lucide-react';
import { Icon } from '@/yads/components/Icon';
import { Banner } from '@/yads/components/Banner';
import { Button } from '@/yads/components/Button';
import { Checkbox } from '@/yads/components/Checkbox';
import { Dialog } from '@/yads/components/Dialog';
import { Field } from '@/yads/components/Field';
import { Input } from '@/yads/components/Input';
import { ApiError, errorText } from '@/api/client';
import { SegmentedControl } from '@/yads/components/SegmentedControl';
import { SelectField } from '@/components/alerts/SelectField';
import { GROUP_ERROR, useFormCheck, type FormCheck } from '@/hooks/useFormCheck';
import {
  DESTINATION_TYPE_LABELS,
  INTERVALS,
  PARAMETERS,
  TRIGGER_LABELS,
  describeSchedule,
  emptyRuleForm,
  fieldForServerError,
  formToPayload,
  paramKey,
  ruleToForm,
  validateRuleForm,
  type ParameterField,
  type ParameterInfo,
  type RuleFormValues,
} from '@/utils/alert-rules';
import type { AlertInterval, AlertRule, AlertRuleCreate, AlertTriggerType, Destination } from '@/utils/types/alerting';

export interface RuleAgentOption {
  id: string;
  name: string;
}

export interface AlertRuleFormModalProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  /** The rule to edit; null adds one. */
  rule: AlertRule | null;
  /** The agents the user may see. */
  agents: readonly RuleAgentOption[];
  /** Whether the user may watch every agent (access to every agent). */
  canWatchEveryAgent: boolean;
  /** The destinations; null when the user may not list them. */
  destinations: readonly Destination[] | null;
  onSubmit: (body: AlertRuleCreate) => Promise<void>;
  /** The clock for the preview; tests pass a fixed one. */
  now?: () => number;
}

const EVERY = '__every__';

function ParameterRow({
  info,
  field,
  onChange,
  check,
}: {
  info: ParameterInfo;
  field: ParameterField;
  onChange: (next: ParameterField) => void;
  check: FormCheck;
}) {
  const key = paramKey(info.parameter, info.kind === 'threshold' ? 'threshold' : 'limit');
  return (
    <div className="flex flex-col gap-2 rounded-lg border border-surface-border p-3 sm:flex-row sm:items-start sm:justify-between">
      <Checkbox
        className="sm:max-w-sm"
        name={`param-${info.parameter}`}
        label={info.label}
        description={info.unavailable ? `${info.description} ${info.unavailable}` : info.description}
        checked={field.included}
        onCheckedChange={(checked: boolean) => onChange({ ...field, included: checked })}
      />
      {info.kind === 'threshold' ? (
        <Field
          className="sm:w-48"
          label={`${info.label} threshold`}
          description={info.unit ? `Alert above this, in ${info.unit}. Empty for none.` : 'Empty for none.'}
          error={check.error(key)}
        >
          <Input
            name={`threshold-${info.parameter}`}
            inputMode="decimal"
            {...check.field(key, field.threshold, (threshold) => onChange({ ...field, threshold }), /[^0-9.\s]/)}
          />
        </Field>
      ) : (
        <Field className="sm:w-48" label={`${info.label} entries`} description="1 to 50; empty shows 5." error={check.error(key)}>
          <Input
            name={`limit-${info.parameter}`}
            inputMode="numeric"
            {...check.field(key, field.limit, (limit) => onChange({ ...field, limit }), /[^0-9\s]/)}
          />
        </Field>
      )}
    </div>
  );
}

function RuleForm({
  rule,
  agents,
  canWatchEveryAgent,
  destinations,
  onSubmit,
  now,
  onDone,
}: Omit<AlertRuleFormModalProps, 'open' | 'onOpenChange'> & { onDone: () => void }) {
  const [values, setValues] = useState<RuleFormValues>(() => (rule ? ruleToForm(rule) : emptyRuleForm()));
  const [busy, setBusy] = useState(false);
  const [formError, setFormError] = useState<string | null>(null);
  const [clock] = useState(() => (now ?? Date.now)());

  const check = useFormCheck(validateRuleForm(values));

  const set = (patch: Partial<RuleFormValues>) => {
    setValues((v) => ({ ...v, ...patch }));
    check.refuse({});
  };
  const setParameter = (info: ParameterInfo, field: ParameterField) =>
    set({ parameters: { ...values.parameters, [info.parameter]: field } });

  const preview = describeSchedule(values, clock);

  const agentOptions = [
    {
      value: EVERY,
      label: canWatchEveryAgent ? 'Every agent' : 'Every agent (needs access to every agent)',
      disabled: !canWatchEveryAgent && values.agentId !== null,
    },
    ...agents.map((a) => ({ value: a.id, label: a.name })),
  ];
  if (values.agentId && !agents.some((a) => a.id === values.agentId)) {
    agentOptions.push({ value: values.agentId, label: `Agent ${values.agentId}`, disabled: false });
  }

  const known = new Set((destinations ?? []).map((d) => d.id));
  const missing = values.destinationIds.filter((id) => !known.has(id));

  const toggleDestination = (id: string, on: boolean) =>
    set({
      destinationIds: on ? [...values.destinationIds.filter((d) => d !== id), id] : values.destinationIds.filter((d) => d !== id),
    });

  const submit = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    if (!check.passes(event.currentTarget)) return;
    const body = formToPayload(values);
    setBusy(true);
    setFormError(null);
    try {
      await onSubmit(body);
      onDone();
    } catch (error) {
      const field = error instanceof ApiError ? fieldForServerError(error.field, body) : null;
      if (field) check.refuse({ [field]: errorText(error) });
      else if (error instanceof ApiError && error.status === 403) {
        setFormError(
          values.agentId === null
            ? 'You don’t have permission to save this rule. A rule over every agent needs access to every agent.'
            : 'You don’t have permission to save this rule for this agent.',
        );
      } else setFormError(errorText(error, 'The rule could not be saved. Try again.'));
    } finally {
      setBusy(false);
    }
  };

  const thresholds = PARAMETERS.filter((p) => p.kind === 'threshold');
  const lists = PARAMETERS.filter((p) => p.kind === 'list');

  return (
    <form className="flex flex-col gap-4" onSubmit={submit} noValidate aria-label={rule ? `Edit ${rule.name}` : 'Add an alert rule'}>
      {formError && <Banner type="danger" title={formError} />}
      <Field label="Name" error={check.error('name')}>
        <Input
          name="ruleName"
          maxLength={256}
          {...check.field('name', values.name, (name) => set({ name }))}
        />
      </Field>
      <Field label="Description" description="Optional." error={check.error('description')}>
        <Input name="ruleDescription" maxLength={2048} {...check.field('description', values.description, (description) => set({ description }))} />
      </Field>
      <Checkbox
        name="ruleEnabled"
        label="Enabled"
        description="The server evaluates enabled rules only."
        checked={values.enabled}
        onCheckedChange={(checked: boolean) => set({ enabled: checked })}
      />

      <SelectField
        label="Agent"
        name="ruleAgent"
        value={values.agentId ?? EVERY}
        options={agentOptions}
        error={check.error('agentId')}
        description="Only agents you can see are listed."
        onChange={(value) => set({ agentId: value === EVERY ? null : value })}
      />

      <fieldset className="flex flex-col gap-2" aria-describedby={check.error('destinationIds') ? 'rule-destinations-error' : undefined}>
        <legend className="mb-1 text-base font-semibold text-content-emphasized">Destinations</legend>
        {destinations === null ? (
          <p className="text-sm text-content-subtle">
            You can’t see notification destinations, so the rule keeps the {values.destinationIds.length} it has.
          </p>
        ) : destinations.length === 0 && missing.length === 0 ? (
          <p className="text-sm text-content-subtle">No destinations yet. An administrator adds them on the Destinations tab.</p>
        ) : (
          <>
            {destinations.map((d) => (
              <Checkbox
                key={d.id}
                name={`destination-${d.id}`}
                label={d.name}
                description={`${DESTINATION_TYPE_LABELS[d.type] ?? d.type}${d.enabled ? '' : ' · disabled, gets nothing'}`}
                checked={values.destinationIds.includes(d.id)}
                onCheckedChange={(checked: boolean) => toggleDestination(d.id, checked)}
              />
            ))}
            {missing.map((id) => (
              <Checkbox
                key={id}
                name={`destination-${id}`}
                label={`Unknown destination ${id}`}
                description="Not in the list; untick it to remove it."
                checked
                onCheckedChange={(checked: boolean) => toggleDestination(id, checked)}
              />
            ))}
          </>
        )}
        {check.error('destinationIds') && (
          <p id="rule-destinations-error" {...GROUP_ERROR} className="text-sm text-content-danger italic outline-none">
            {check.error('destinationIds')}
          </p>
        )}
      </fieldset>

      <fieldset className="flex flex-col gap-3">
        <legend className="mb-1 text-base font-semibold text-content-emphasized">When it runs</legend>
        <SegmentedControl aria-label="Trigger" value={values.triggerType} onValueChange={(next) => set({ triggerType: next as AlertTriggerType })}>
          {(Object.keys(TRIGGER_LABELS) as AlertTriggerType[]).map((t) => (
            <SegmentedControl.Item key={t} value={t}>
              {TRIGGER_LABELS[t]}
            </SegmentedControl.Item>
          ))}
        </SegmentedControl>
        {values.triggerType === 'interval' && (
          <SelectField
            label="Report every"
            name="ruleInterval"
            value={values.interval}
            options={INTERVALS.map((i) => ({ value: i.value, label: i.label }))}
            error={check.error('interval')}
            onChange={(value) => set({ interval: value as AlertInterval })}
          />
        )}
        {values.triggerType === 'daily_summary' && (
          <Field label="Time of day (UTC)" description="HH:mm, 24-hour, in UTC." error={check.error('scheduleTimeUtc')}>
            <Input
              name="ruleScheduleTime"
              placeholder="09:00"
              maxLength={5}
              {...check.field('scheduleTimeUtc', values.scheduleTimeUtc, (scheduleTimeUtc) => set({ scheduleTimeUtc }), /[^0-9:\s]/)}
            />
          </Field>
        )}
        <Field
          label="Window (minutes)"
          description={
            values.triggerType === 'daily_summary'
              ? 'What each report measures, 1 to 1,440. Under 60 measures the whole day. Empty: the whole day.'
              : 'What each evaluation measures, 1 to 1,440. Empty: 5 minutes.'
          }
          error={check.error('windowMinutes')}
        >
          <Input
            name="ruleWindow"
            inputMode="numeric"
            {...check.field('windowMinutes', values.windowMinutes, (windowMinutes) => set({ windowMinutes }), /[^0-9\s]/)}
          />
        </Field>
        <div className="flex items-start gap-2 rounded-lg border border-surface-border p-3" aria-live="polite" data-testid="rule-schedule-preview">
          <Icon icon={CalendarClock} className="mt-0.5 text-content-subtle" />
          <div className="flex flex-col gap-1 text-sm">
            <p className="text-content-primary">{preview.summary}</p>
            {preview.next && <p className="text-content-subtle">{preview.next}</p>}
          </div>
        </div>
      </fieldset>

      <fieldset className="flex flex-col gap-2">
        <legend className="mb-1 text-base font-semibold text-content-emphasized">What it measures</legend>
        {check.error('parameters') && <p {...GROUP_ERROR} className="text-sm text-content-danger italic outline-none">{check.error('parameters')}</p>}
        <div className="flex flex-wrap items-center gap-2 text-sm text-content-primary">
          Alert when
          <SegmentedControl aria-label="Thresholds to exceed" size="small" value={values.match} onValueChange={(next) => set({ match: next === 'all' ? 'all' : 'any' })}>
            <SegmentedControl.Item value="any">Any</SegmentedControl.Item>
            <SegmentedControl.Item value="all">All</SegmentedControl.Item>
          </SegmentedControl>
          {values.match === 'all' ? 'thresholds are exceeded' : 'threshold is exceeded'}
        </div>
        <h3 className="mt-2 text-sm font-semibold text-content-emphasized">Numbers</h3>
        {thresholds.map((info) => (
          <ParameterRow
            key={info.parameter}
            info={info}
            field={values.parameters[info.parameter]}
            onChange={(f) => setParameter(info, f)}
            check={check}
          />
        ))}
        <h3 className="mt-2 text-sm font-semibold text-content-emphasized">Lists in reports</h3>
        {lists.map((info) => (
          <ParameterRow
            key={info.parameter}
            info={info}
            field={values.parameters[info.parameter]}
            onChange={(f) => setParameter(info, f)}
            check={check}
          />
        ))}
      </fieldset>

      <div className="flex justify-end gap-2">
        <Dialog.Close render={<Button appearance="secondary">Cancel</Button>} />
        <Button appearance="primary" type="submit" disabled={busy}>
          {busy ? 'Saving…' : rule ? 'Save changes' : 'Add rule'}
        </Button>
      </div>
    </form>
  );
}

export default function AlertRuleFormModal({ open, onOpenChange, rule, ...rest }: AlertRuleFormModalProps) {
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <Dialog.Popup width={720}>
        <Dialog.Title>{rule ? `Edit “${rule.name}”` : 'Add an alert rule'}</Dialog.Title>
        <Dialog.Body>
          {open && <RuleForm key={rule?.id ?? 'new'} rule={rule} {...rest} onDone={() => onOpenChange(false)} />}
        </Dialog.Body>
      </Dialog.Popup>
    </Dialog>
  );
}
