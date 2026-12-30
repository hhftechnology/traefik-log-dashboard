// Alert and notification types, taken from the v1 contract (api/openapi.yaml)
// so the screens and the server agree on every field. The server evaluates
// rules and delivers notifications; nothing here runs a rule or sends one.
import type { components } from '@/api/schema';

type S = components['schemas'];

export type AlertRule = S['AlertRule'];
export type AlertRuleCreate = S['AlertRuleCreate'];
export type AlertRuleUpdate = S['AlertRuleUpdate'];
export type AlertRuleParameter = S['AlertRuleParameter'];
export type AlertRuleParameterInput = S['AlertRuleParameterInput'];
export type AlertRuleState = S['AlertRuleState'];
export type AlertRuleTestResult = S['AlertRuleTestResult'];
export type AlertMeasure = S['AlertMeasure'];
export type AlertParameter = S['AlertParameter'];
export type AlertTriggerType = AlertRule['triggerType'];
export type AlertInterval = NonNullable<AlertRule['interval']>;
export type AlertMatch = AlertRule['match'];
export type AlertRun = S['AlertRun'];

export type AlertHistoryEntry = S['AlertHistoryEntry'];
export type AlertHistoryDelivery = S['AlertHistoryDelivery'];
export type AlertHistoryPage = S['AlertHistoryPage'];
export type AlertHistoryStats = S['AlertHistoryStats'];
export type AlertDeliveryStatus = AlertHistoryEntry['deliveryStatus'];
export type DeliveryStatus = AlertHistoryDelivery['status'];

export type Destination = S['Destination'];
export type DestinationCreate = S['DestinationCreate'];
export type DestinationUpdate = S['DestinationUpdate'];
export type DestinationType = Destination['type'];
export type DeliveryTestResult = S['DeliveryTestResult'];
