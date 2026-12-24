// Latency thresholds for the response-time meters and the p95 KPI: below
// warnMs is within target, from warnMs a warning, from criticalMs critical.
//
// The client settings contract has no latency field, so the values live
// here, in one place, until the server offers them. The meters' scale is
// worked out from them and from the largest percentile shown.
import type { StatusTone } from '@/utils/status-badge';

export interface LatencyThresholds {
  warnMs: number;
  criticalMs: number;
}

export const DEFAULT_LATENCY_THRESHOLDS: LatencyThresholds = { warnMs: 200, criticalMs: 500 };

export function latencyTone(ms: number, t: LatencyThresholds = DEFAULT_LATENCY_THRESHOLDS): StatusTone {
  if (ms >= t.criticalMs) return 'danger';
  if (ms >= t.warnMs) return 'warning';
  return 'success';
}

/** The tone in words, shown beside the value so color is never the only sign. */
export function latencyStatus(ms: number, t: LatencyThresholds = DEFAULT_LATENCY_THRESHOLDS): string {
  if (ms >= t.criticalMs) return `At or above ${t.criticalMs} ms`;
  if (ms >= t.warnMs) return `At or above ${t.warnMs} ms`;
  return `Under ${t.warnMs} ms`;
}

/** 1, 2 or 5 times a power of ten, at or above n. */
export function niceCeil(n: number): number {
  if (!(n > 0)) return 1;
  const power = 10 ** Math.floor(Math.log10(n));
  for (const step of [1, 2, 5, 10]) {
    if (step * power >= n) return step * power;
  }
  return 10 * power;
}

/** The meters' common scale: twice the critical threshold, or more when a percentile is above it. */
export function latencyScaleMax(values: readonly (number | null)[], t: LatencyThresholds = DEFAULT_LATENCY_THRESHOLDS): number {
  const largest = Math.max(0, ...values.filter((v): v is number => v !== null));
  return niceCeil(Math.max(t.criticalMs * 2, largest));
}
