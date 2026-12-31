// Rule form checks, the body sent to the server, server refusals placed on
// the right field, and the schedule preview.
import { describe, expect, it } from 'vitest';
import {
  describeSchedule,
  emptyRuleForm,
  fieldForServerError,
  formToPayload,
  paramKey,
  ruleToForm,
  summarizeState,
  thresholdProblem,
  validateRuleForm,
  type RuleFormValues,
} from './alert-rules';
import type { AlertRule } from './types/alerting';

const T0 = '2026-01-02T03:04:05.678Z';

function rule(over: Partial<AlertRule> = {}): AlertRule {
  return {
    id: 'rul_synthetic_1',
    name: 'Synthetic errors',
    description: '',
    enabled: true,
    agentId: 'agt_synthetic_1',
    destinationIds: ['dst_synthetic_1'],
    triggerType: 'threshold',
    interval: null,
    scheduleTimeUtc: null,
    windowMinutes: 5,
    match: 'any',
    parameters: [
      { parameter: 'error_rate', enabled: true, limit: null, threshold: 5 },
      { parameter: 'top_routes', enabled: false, limit: 10, threshold: null },
    ],
    state: [],
    lastEvaluatedAt: null,
    lastTriggeredAt: null,
    createdAt: T0,
    updatedAt: T0,
    ...over,
  };
}

function filled(over: Partial<RuleFormValues> = {}): RuleFormValues {
  const v = emptyRuleForm();
  v.name = 'Synthetic rule';
  v.destinationIds = ['dst_synthetic_1'];
  v.parameters.error_rate = { included: true, threshold: '5', limit: '', stored: false };
  return { ...v, ...over };
}

describe('validateRuleForm', () => {
  it('accepts a complete threshold rule', () => {
    expect(validateRuleForm(filled())).toEqual({});
  });

  it('names every missing piece, as the server would', () => {
    const errors = validateRuleForm(emptyRuleForm());
    expect(errors).toMatchObject({
      name: 'Enter a name.',
      destinationIds: 'Choose at least one destination.',
      parameters: 'Turn on at least one parameter.',
    });
  });

  it('refuses a threshold that can never be passed or measured', () => {
    expect(thresholdProblem('')).toBeNull();
    expect(thresholdProblem('2.5', '%')).toBeNull();
    expect(thresholdProblem('1000000000')).toBeNull();
    expect(thresholdProblem('-1')).toMatch(/Enter a number/);
    expect(thresholdProblem('1e3')).toMatch(/Enter a number/);
    expect(thresholdProblem('100', '%')).toBe('Enter a percent below 100.');
    expect(thresholdProblem('1000000001')).toMatch(/too large/);
  });

  it('needs a threshold on a threshold rule, but not on a report', () => {
    const v = filled();
    v.parameters.error_rate = { included: false, threshold: '', limit: '', stored: false };
    v.parameters.top_routes = { included: true, threshold: '', limit: '', stored: false };
    expect(validateRuleForm(v).parameters).toBe('A threshold rule needs a threshold on at least one parameter it measures.');
    expect(validateRuleForm({ ...v, triggerType: 'interval' })).toEqual({});
  });

  it('checks numbers, limits, windows and the daily time', () => {
    const v = filled({ windowMinutes: '1441', triggerType: 'daily_summary', scheduleTimeUtc: '25:00' });
    v.parameters.error_rate.threshold = 'five';
    v.parameters.top_hosts = { included: true, threshold: '', limit: '51', stored: false };
    expect(validateRuleForm(v)).toMatchObject({
      [paramKey('error_rate', 'threshold')]: 'Enter a number, such as 5 or 2.5.',
      [paramKey('top_hosts', 'limit')]: 'Use a whole number from 1 to 50.',
      windowMinutes: 'Use a whole number of minutes from 1 to 1,440.',
      scheduleTimeUtc: 'Use HH:mm in UTC, such as 09:00.',
    });
  });

  it('allows at most 20 destinations and 256-character names', () => {
    const v = filled({ name: 'x'.repeat(257), destinationIds: Array.from({ length: 21 }, (_, i) => `dst_${i}`) });
    expect(validateRuleForm(v)).toMatchObject({
      name: 'Use at most 256 characters.',
      destinationIds: 'Choose at most 20 destinations.',
    });
  });
});

describe('formToPayload and ruleToForm', () => {
  it('sends only the fields of the trigger type, and the server default window when empty', () => {
    const body = formToPayload(filled({ windowMinutes: '' }));
    expect(body).toEqual({
      name: 'Synthetic rule',
      description: '',
      enabled: true,
      agentId: null,
      destinationIds: ['dst_synthetic_1'],
      triggerType: 'threshold',
      interval: null,
      scheduleTimeUtc: null,
      match: 'any',
      parameters: [{ parameter: 'error_rate', enabled: true, threshold: 5 }],
    });
    expect(formToPayload(filled({ triggerType: 'interval', interval: '15m' }))).toMatchObject({
      interval: '15m',
      scheduleTimeUtc: null,
      windowMinutes: 5,
    });
    expect(formToPayload(filled({ triggerType: 'daily_summary', scheduleTimeUtc: ' 07:30 ' }))).toMatchObject({
      interval: null,
      scheduleTimeUtc: '07:30',
    });
  });

  it('round-trips a stored rule and keeps an unticked stored parameter as disabled', () => {
    const v = ruleToForm(rule());
    expect(v.parameters.top_routes).toEqual({ included: false, threshold: '', limit: '10', stored: true });
    expect(formToPayload(v).parameters).toEqual([
      { parameter: 'error_rate', enabled: true, threshold: 5 },
      { parameter: 'top_routes', enabled: false, limit: 10 },
    ]);
  });
});

describe('fieldForServerError', () => {
  it('puts parameters[i] refusals on that parameter', () => {
    const sent = formToPayload(ruleToForm(rule()));
    expect(fieldForServerError('parameters[0].threshold', sent)).toBe(paramKey('error_rate', 'threshold'));
    expect(fieldForServerError('parameters[1].limit', sent)).toBe(paramKey('top_routes', 'limit'));
    expect(fieldForServerError('parameters[1].parameter', sent)).toBe('parameters');
    expect(fieldForServerError('destinationIds', sent)).toBe('destinationIds');
    expect(fieldForServerError('somethingElse', sent)).toBeNull();
    expect(fieldForServerError(null, sent)).toBeNull();
  });
});

describe('describeSchedule', () => {
  const now = Date.parse('2026-01-02T10:07:30Z');

  it('previews a threshold rule as the next closed minute', () => {
    const p = describeSchedule(filled({ windowMinutes: '15' }), now);
    expect(p.summary).toContain('Checked every minute');
    expect(p.summary).toContain('15 minutes');
    expect(p.next).toBe('Next window: 09:53 to 2026-01-02 10:08 UTC, sent shortly after it closes.');
  });

  it('previews interval windows counted from midnight UTC', () => {
    const p = describeSchedule(filled({ triggerType: 'interval', interval: '6h', windowMinutes: '360' }), now);
    expect(p.summary).toContain('every 6 hours');
    expect(p.next).toBe('Next window: 06:00 to 2026-01-02 12:00 UTC, sent shortly after it closes.');
  });

  it('widens a short daily summary to a day and rolls to tomorrow when the time has passed', () => {
    const p = describeSchedule(filled({ triggerType: 'daily_summary', scheduleTimeUtc: '09:00', windowMinutes: '30' }), now);
    expect(p.summary).toBe('Sends one report a day at 09:00 UTC, measuring the 24 hours before it.');
    expect(p.next).toBe('Next window: 2026-01-02 09:00 to 2026-01-03 09:00 UTC, sent shortly after it closes.');
  });

  it('gives no window while the form is wrong', () => {
    expect(describeSchedule(filled({ windowMinutes: 'x' }), now).next).toBeNull();
  });
});

describe('summarizeState', () => {
  it('shows the most pressing state and how many agents share it', () => {
    const s = (agentId: string, status: AlertRule['state'][number]['status']) => ({
      agentId,
      status,
      reason: null,
      since: null,
      windowEnd: T0,
      firedWindowEnd: null,
      skippedWindows: 0,
    });
    expect(summarizeState([])).toBeNull();
    expect(summarizeState([s('a', 'ok'), s('b', 'breached'), s('c', 'unknown')])).toEqual({ status: 'breached', count: 1, of: 3 });
    expect(summarizeState([s('a', 'ok'), s('b', 'ok')])).toEqual({ status: 'ok', count: 2, of: 2 });
  });
});
