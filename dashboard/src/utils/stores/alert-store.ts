// The alert rules the user may see, on the v1 API (listAlertRules,
// createAlertRule, updateAlertRule, deleteAlertRule, testAlertRule,
// createAlertRun). This replaces the localStorage store: rules live on the
// server, which evaluates them whether or not a browser is open.
//
// Changes show at once and roll back when the server refuses them.
import { alertApiClient, type AlertApi } from '../alert-api-client';
import type { AlertRule, AlertRuleCreate, AlertRuleParameterInput, AlertRuleUpdate } from '../types/alerting';
import { createCollectionStore } from './collection-store';

/** A parameter input as the stored rule would show it. */
export function toStoredParameter(p: AlertRuleParameterInput): AlertRule['parameters'][number] {
  return { parameter: p.parameter, enabled: p.enabled ?? true, limit: p.limit ?? null, threshold: p.threshold ?? null };
}

/** The rule with a change applied, for showing it before the server answers. */
export function applyRuleUpdate(rule: AlertRule, patch: AlertRuleUpdate): AlertRule {
  const next: AlertRule = { ...rule };
  if (patch.name !== undefined) next.name = patch.name;
  if (patch.description !== undefined) next.description = patch.description;
  if (patch.enabled !== undefined) next.enabled = patch.enabled;
  if (patch.agentId !== undefined) next.agentId = patch.agentId;
  if (patch.destinationIds !== undefined) next.destinationIds = patch.destinationIds;
  if (patch.triggerType !== undefined) next.triggerType = patch.triggerType;
  if (patch.interval !== undefined) next.interval = patch.interval;
  if (patch.scheduleTimeUtc !== undefined) next.scheduleTimeUtc = patch.scheduleTimeUtc;
  if (patch.windowMinutes !== undefined) next.windowMinutes = patch.windowMinutes;
  if (patch.match !== undefined) next.match = patch.match;
  if (patch.parameters !== undefined) next.parameters = patch.parameters.map(toStoredParameter);
  return next;
}

export function createAlertStore(alertApi: AlertApi = alertApiClient) {
  const base = createCollectionStore<AlertRule>(() => alertApi.listRules());
  const update = (id: string, patch: AlertRuleUpdate): Promise<AlertRule> =>
    base.update(id, (rule) => applyRuleUpdate(rule, patch), () => alertApi.updateRule(id, patch));
  return {
    subscribe: base.subscribe,
    getSnapshot: base.getSnapshot,
    load: base.load,

    async create(input: AlertRuleCreate): Promise<AlertRule> {
      const rule = await alertApi.createRule(input);
      base.insert(rule);
      return rule;
    },

    update,

    setEnabled: (id: string, enabled: boolean): Promise<AlertRule> => update(id, { enabled }),

    remove: (id: string): Promise<void> => base.remove(id, () => alertApi.deleteRule(id)),

    /** Measures the rule's latest closed window; nothing is sent. */
    test: (id: string) => alertApi.testRule(id),

    /** Asks the server to evaluate the enabled rules now. */
    run: (ruleIds?: string[]) => alertApi.startRun(ruleIds),
  };
}

export type AlertStore = ReturnType<typeof createAlertStore>;
