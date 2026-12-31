// What the alert screens need to know about rules, without React: the
// parameter catalog, plain-language labels, the form's values and checks,
// the body the server takes, and a preview of when a rule is evaluated.
//
// The checks mirror the server's (server/internal/alerts/rule.go Normalize),
// so a rule the form accepts is one the server accepts, and a refusal the
// server sends is put on the same field.
import type {
  AlertDeliveryStatus,
  AlertInterval,
  AlertMatch,
  AlertParameter,
  AlertRule,
  AlertRuleCreate,
  AlertRuleParameterInput,
  AlertRuleState,
  AlertTriggerType,
  DeliveryStatus,
  DestinationType,
} from './types/alerting';
import { nameProblem, textProblem } from './validate';

export interface ParameterInfo {
  parameter: AlertParameter;
  label: string;
  description: string;
  /** threshold parameters are numbers a threshold compares; list parameters are shown in reports. */
  kind: 'threshold' | 'list';
  unit?: string;
  /** Why v4 has no value for it; it can still be kept on a rule. */
  unavailable?: string;
}

export const PARAMETERS: readonly ParameterInfo[] = [
  { parameter: 'request_count', label: 'Total requests', description: 'Requests in the window.', kind: 'threshold', unit: 'requests' },
  { parameter: 'request_rate', label: 'Request rate', description: 'Requests per second over the window.', kind: 'threshold', unit: 'per second' },
  { parameter: 'error_rate', label: 'Error rate', description: '4xx and 5xx responses, as a percent of requests.', kind: 'threshold', unit: '%' },
  { parameter: 'response_time', label: 'Response time', description: 'Mean response time; reports also show p95 and p99.', kind: 'threshold', unit: 'ms' },
  { parameter: 'parser_unknown_ratio', label: 'Unrecognized lines', description: 'Log lines in an unknown format, as a percent of lines read.', kind: 'threshold', unit: '%' },
  { parameter: 'parser_error_ratio', label: 'Unreadable lines', description: 'Log lines that could not be read, as a percent of lines read.', kind: 'threshold', unit: '%' },
  { parameter: 'top_status_codes', label: 'Top status codes', description: 'Status codes by request count.', kind: 'list' },
  { parameter: 'top_routes', label: 'Top paths', description: 'Most requested paths.', kind: 'list' },
  { parameter: 'top_routers', label: 'Top routers', description: 'Traefik routers by request count.', kind: 'list' },
  { parameter: 'top_services', label: 'Top services', description: 'Backend services by request count.', kind: 'list' },
  { parameter: 'top_hosts', label: 'Top hosts', description: 'Request hosts by request count.', kind: 'list' },
  { parameter: 'top_user_agents', label: 'Top user agents', description: 'Browser and client families.', kind: 'list' },
  { parameter: 'top_locations', label: 'Top countries', description: 'Client countries by request count.', kind: 'list' },
  {
    parameter: 'top_ips',
    label: 'Top IPs',
    description: 'Client addresses by request count.',
    kind: 'list',
    unavailable: 'No values in v4: summaries keep no client addresses.',
  },
  {
    parameter: 'top_client_ips',
    label: 'Top client IPs',
    description: 'Client addresses by request count.',
    kind: 'list',
    unavailable: 'No values in v4: summaries keep no client addresses.',
  },
  {
    parameter: 'top_request_addresses',
    label: 'Top request addresses',
    description: 'Addresses requests were sent to.',
    kind: 'list',
    unavailable: 'No values in v4: request addresses are not summarized.',
  },
];

const PARAMETER_BY_NAME = new Map(PARAMETERS.map((p) => [p.parameter, p]));

export function parameterInfo(parameter: AlertParameter): ParameterInfo {
  return PARAMETER_BY_NAME.get(parameter) ?? { parameter, label: parameter, description: '', kind: 'list' };
}

export const TRIGGER_LABELS: Record<AlertTriggerType, string> = {
  threshold: 'Threshold',
  interval: 'Interval report',
  daily_summary: 'Daily summary',
};

export const INTERVALS: ReadonlyArray<{ value: AlertInterval; label: string; minutes: number }> = [
  { value: '5m', label: '5 minutes', minutes: 5 },
  { value: '15m', label: '15 minutes', minutes: 15 },
  { value: '30m', label: '30 minutes', minutes: 30 },
  { value: '1h', label: '1 hour', minutes: 60 },
  { value: '6h', label: '6 hours', minutes: 360 },
  { value: '12h', label: '12 hours', minutes: 720 },
  { value: '24h', label: '24 hours', minutes: 1440 },
];

export const DESTINATION_TYPE_LABELS: Record<DestinationType, string> = {
  webhook: 'Webhook',
  discord: 'Discord',
  slack: 'Slack',
  telegram: 'Telegram',
  apprise: 'Apprise',
};

export type Tone = 'green' | 'red' | 'amber' | 'orange' | 'neutral' | 'blue';

export const ALERT_STATUS: Record<AlertDeliveryStatus, { label: string; tone: Tone; description: string }> = {
  pending: { label: 'Waiting', tone: 'amber', description: 'A delivery is waiting or being retried.' },
  delivered: { label: 'Delivered', tone: 'green', description: 'Every destination got it.' },
  failed: { label: 'Failed', tone: 'red', description: 'A destination did not get it after every attempt.' },
  uncertain: { label: 'Uncertain', tone: 'orange', description: 'A send was cut off; the destination may have it. It is not sent again.' },
  skipped: { label: 'Not sent', tone: 'neutral', description: 'No destination was enabled, or every delivery was cancelled.' },
};

export const DELIVERY_STATUS: Record<DeliveryStatus, { label: string; tone: Tone }> = {
  pending: { label: 'Waiting', tone: 'amber' },
  retrying: { label: 'Retrying', tone: 'amber' },
  delivered: { label: 'Delivered', tone: 'green' },
  failed: { label: 'Failed', tone: 'red' },
  uncertain: { label: 'Uncertain', tone: 'orange' },
  cancelled: { label: 'Cancelled', tone: 'neutral' },
};

/** The server's error classes (it never returns the error text). */
const ERROR_CLASS: Record<string, string> = {
  '4xx': 'refused by the destination (4xx)',
  '5xx': 'destination server error (5xx)',
  '3xx': 'redirect, not followed (3xx)',
  timeout: 'timed out',
  network: 'network error',
  canceled: 'send cut off',
  lease_expired: 'sender stopped',
  expired: 'not delivered within 24 hours',
  cancelled: 'cancelled',
};

export function errorClassLabel(errorClass: string | null): string | null {
  if (!errorClass) return null;
  return ERROR_CLASS[errorClass] ?? errorClass;
}

export const STATE_LABELS: Record<AlertRuleState['status'], { label: string; tone: Tone }> = {
  ok: { label: 'OK', tone: 'green' },
  breached: { label: 'Breached', tone: 'red' },
  unknown: { label: 'Unknown', tone: 'neutral' },
  skipped: { label: 'Skipped', tone: 'amber' },
  reported: { label: 'Reported', tone: 'blue' },
};

const STATE_RANK: Record<AlertRuleState['status'], number> = { breached: 0, unknown: 1, skipped: 2, ok: 3, reported: 4 };

/** The most pressing state of a rule across its agents, or null when never evaluated. */
export function summarizeState(states: readonly AlertRuleState[]): { status: AlertRuleState['status']; count: number; of: number } | null {
  if (states.length === 0) return null;
  const top = [...states].sort((a, b) => STATE_RANK[a.status] - STATE_RANK[b.status])[0];
  return { status: top.status, count: states.filter((s) => s.status === top.status).length, of: states.length };
}

// ---------------------------------------------------------------- form

export interface ParameterField {
  included: boolean;
  threshold: string;
  limit: string;
  /** The rule already holds this parameter; kept (disabled) when unticked. */
  stored: boolean;
}

export interface RuleFormValues {
  name: string;
  description: string;
  enabled: boolean;
  /** null watches every agent. */
  agentId: string | null;
  destinationIds: string[];
  triggerType: AlertTriggerType;
  interval: AlertInterval;
  scheduleTimeUtc: string;
  /** Empty uses the server's default (5 minutes, a day for a daily summary). */
  windowMinutes: string;
  match: AlertMatch;
  parameters: Record<AlertParameter, ParameterField>;
}

export const MAX_NAME = 256;
export const MAX_DESCRIPTION = 2048;
export const MAX_DESTINATIONS = 20;
export const MAX_WINDOW = 1440;
const MAX_THRESHOLD = 1_000_000_000;

function emptyParameters(): Record<AlertParameter, ParameterField> {
  const out = {} as Record<AlertParameter, ParameterField>;
  for (const p of PARAMETERS) out[p.parameter] = { included: false, threshold: '', limit: '', stored: false };
  return out;
}

export function emptyRuleForm(): RuleFormValues {
  return {
    name: '',
    description: '',
    enabled: true,
    agentId: null,
    destinationIds: [],
    triggerType: 'threshold',
    interval: '1h',
    scheduleTimeUtc: '09:00',
    windowMinutes: '5',
    match: 'any',
    parameters: emptyParameters(),
  };
}

export function ruleToForm(rule: AlertRule): RuleFormValues {
  const parameters = emptyParameters();
  for (const p of rule.parameters) {
    parameters[p.parameter] = {
      included: p.enabled,
      threshold: p.threshold === null ? '' : String(p.threshold),
      limit: p.limit === null ? '' : String(p.limit),
      stored: true,
    };
  }
  return {
    name: rule.name,
    description: rule.description,
    enabled: rule.enabled,
    agentId: rule.agentId,
    destinationIds: [...rule.destinationIds],
    triggerType: rule.triggerType,
    interval: rule.interval ?? '1h',
    scheduleTimeUtc: rule.scheduleTimeUtc ?? '09:00',
    windowMinutes: String(rule.windowMinutes),
    match: rule.match,
    parameters,
  };
}

const SCHEDULE = /^([01][0-9]|2[0-3]):[0-5][0-9]$/;
const WHOLE = /^[0-9]+$/;

function parseNumber(text: string): number | null {
  const t = text.trim();
  if (t === '') return null;
  const n = Number(t);
  return Number.isFinite(n) ? n : NaN;
}

/** The window the server will use: the default when empty, a day for a short daily summary. */
export function effectiveWindow(values: Pick<RuleFormValues, 'windowMinutes' | 'triggerType'>): number | null {
  const t = values.windowMinutes.trim();
  if (t === '') return values.triggerType === 'daily_summary' ? MAX_WINDOW : 5;
  if (!WHOLE.test(t)) return null;
  const n = Number(t);
  if (n < 1 || n > MAX_WINDOW) return null;
  return values.triggerType === 'daily_summary' && n < 60 ? MAX_WINDOW : n;
}

export type RuleErrors = Record<string, string>;

export const paramKey = (parameter: AlertParameter, field: 'threshold' | 'limit') => `param:${parameter}.${field}`;

/** Counts, rates and times are never negative, and a percent stops at 100. */
export function thresholdProblem(raw: string, unit?: string): string | null {
  const value = raw.trim();
  if (value === '') return null;
  if (!/^[0-9]+(\.[0-9]+)?$/.test(value)) return 'Enter a number, such as 5 or 2.5.';
  const n = Number(value);
  // A breach is a value above the threshold, so 100% could never be passed.
  if (unit === '%') return n < 100 ? null : 'Enter a percent below 100.';
  return n <= MAX_THRESHOLD ? null : 'This number is too large to ever be reached.';
}

/** What to fix before the rule can be saved; empty when nothing. */
export function validateRuleForm(values: RuleFormValues): RuleErrors {
  const errors: RuleErrors = {};
  const name = nameProblem(values.name, MAX_NAME);
  if (name) errors.name = name;
  const description = textProblem(values.description, MAX_DESCRIPTION);
  if (description) errors.description = description;

  if (values.destinationIds.length === 0) errors.destinationIds = 'Choose at least one destination.';
  else if (values.destinationIds.length > MAX_DESTINATIONS) errors.destinationIds = `Choose at most ${MAX_DESTINATIONS} destinations.`;

  let included = 0;
  let withThreshold = 0;
  for (const info of PARAMETERS) {
    const field = values.parameters[info.parameter];
    if (!field.included && !field.stored) continue;
    if (info.kind === 'threshold') {
      const n = parseNumber(field.threshold);
      const problem = thresholdProblem(field.threshold, info.unit);
      if (problem) errors[paramKey(info.parameter, 'threshold')] = problem;
      else if (n !== null && field.included) withThreshold += 1;
    } else if (field.limit.trim() !== '') {
      const t = field.limit.trim();
      if (!WHOLE.test(t) || Number(t) < 1 || Number(t) > 50) errors[paramKey(info.parameter, 'limit')] = 'Use a whole number from 1 to 50.';
    }
    if (field.included) included += 1;
  }
  if (included === 0) errors.parameters = 'Turn on at least one parameter.';
  else if (values.triggerType === 'threshold' && withThreshold === 0) {
    errors.parameters = 'A threshold rule needs a threshold on at least one parameter it measures.';
  }

  const w = values.windowMinutes.trim();
  if (w !== '' && (!WHOLE.test(w) || Number(w) < 1 || Number(w) > MAX_WINDOW)) {
    errors.windowMinutes = 'Use a whole number of minutes from 1 to 1,440.';
  }
  if (values.triggerType === 'daily_summary' && !SCHEDULE.test(values.scheduleTimeUtc.trim())) {
    errors.scheduleTimeUtc = 'Use HH:mm in UTC, such as 09:00.';
  }
  return errors;
}

/** The body for createAlertRule; updateAlertRule takes the same fields. */
export function formToPayload(values: RuleFormValues): AlertRuleCreate {
  const parameters: AlertRuleParameterInput[] = [];
  for (const info of PARAMETERS) {
    const field = values.parameters[info.parameter];
    if (!field.included && !field.stored) continue;
    const input: AlertRuleParameterInput = { parameter: info.parameter, enabled: field.included };
    if (info.kind === 'threshold') {
      const n = parseNumber(field.threshold);
      input.threshold = n === null || Number.isNaN(n) ? null : n;
    } else {
      input.limit = field.limit.trim() === '' ? null : Number(field.limit.trim());
    }
    parameters.push(input);
  }
  const w = values.windowMinutes.trim();
  const body: AlertRuleCreate = {
    name: values.name.trim(),
    description: values.description.trim(),
    enabled: values.enabled,
    agentId: values.agentId,
    destinationIds: values.destinationIds,
    triggerType: values.triggerType,
    interval: values.triggerType === 'interval' ? values.interval : null,
    scheduleTimeUtc: values.triggerType === 'daily_summary' ? values.scheduleTimeUtc.trim() : null,
    match: values.match,
    parameters,
  };
  if (w !== '') body.windowMinutes = Number(w);
  return body;
}

const FORM_FIELDS = new Set([
  'name',
  'description',
  'destinationIds',
  'parameters',
  'windowMinutes',
  'scheduleTimeUtc',
  'interval',
  'agentId',
  'match',
  'triggerType',
]);

/**
 * The form field a server refusal names: parameters[2].threshold becomes the
 * threshold of the third parameter sent. Null when the form has no such field.
 */
export function fieldForServerError(field: string | null, sent: AlertRuleCreate): string | null {
  if (!field) return null;
  const m = /^parameters\[(\d+)\]\.(threshold|limit|parameter)$/.exec(field);
  if (m) {
    const p = sent.parameters[Number(m[1])];
    if (!p || m[2] === 'parameter') return 'parameters';
    return paramKey(p.parameter, m[2] as 'threshold' | 'limit');
  }
  return FORM_FIELDS.has(field) ? field : null;
}

// ---------------------------------------------------------------- schedule preview

export function formatMinutes(minutes: number): string {
  if (minutes < 60) return minutes === 1 ? '1 minute' : `${minutes} minutes`;
  if (minutes % 60 === 0) return minutes === 60 ? '1 hour' : `${minutes / 60} hours`;
  return `${Math.floor(minutes / 60)} h ${minutes % 60} min`;
}

const MINUTE = 60_000;

function utcClock(ms: number): string {
  return new Date(ms).toISOString().slice(11, 16);
}

function utcDay(ms: number): string {
  return new Date(ms).toISOString().slice(0, 10);
}

export interface SchedulePreview {
  /** When the rule is evaluated and what each evaluation measures. */
  summary: string;
  /** The next evaluation's window, in UTC; null when the form can't say yet. */
  next: string | null;
}

/**
 * When the server will evaluate the rule (T13.1: threshold rules every closed
 * minute; interval windows end on multiples of the interval from midnight
 * UTC; daily summaries at their UTC time), and the next window after `now`.
 */
export function describeSchedule(values: RuleFormValues, now: number): SchedulePreview {
  const window = effectiveWindow(values);
  const span = window === null ? '…' : formatMinutes(window);
  let end: number | null = null;
  let summary: string;
  if (values.triggerType === 'threshold') {
    summary = `Checked every minute. Each check measures the ${span} before the minute that just closed. It alerts when the rule becomes breached, and again only after a window that is not.`;
    end = Math.floor(now / MINUTE) * MINUTE + MINUTE;
  } else if (values.triggerType === 'interval') {
    const info = INTERVALS.find((i) => i.value === values.interval) ?? INTERVALS[3];
    summary = `Sends a report every ${info.label}, at times counted from midnight UTC. Each report measures the ${span} before it.`;
    const step = info.minutes * MINUTE;
    end = Math.floor(now / step) * step + step;
  } else {
    const time = values.scheduleTimeUtc.trim();
    const ok = SCHEDULE.test(time);
    summary = `Sends one report a day at ${ok ? time : 'HH:mm'} UTC, measuring the ${span} before it.`;
    if (ok) {
      const [h, m] = time.split(':').map(Number);
      const d = new Date(now);
      end = Date.UTC(d.getUTCFullYear(), d.getUTCMonth(), d.getUTCDate()) + (h * 60 + m) * MINUTE;
      if (end <= now) end += 1440 * MINUTE;
    }
  }
  if (window === null || end === null) return { summary, next: null };
  const start = end - window * MINUTE;
  const from = utcDay(start) === utcDay(end) ? utcClock(start) : `${utcDay(start)} ${utcClock(start)}`;
  return { summary, next: `Next window: ${from} to ${utcDay(end)} ${utcClock(end)} UTC, sent shortly after it closes.` };
}
