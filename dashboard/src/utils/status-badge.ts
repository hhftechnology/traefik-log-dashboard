// The one place that decides which YADS Badge hue a status gets.
//
// YADS Badge takes a `color` from its decorative ramp (18 hues) and nothing
// else, so every status, HTTP class, method and severity in the dashboard maps
// to a hue here. Call sites pass the hue; they never pick a color class.
//
// | Meaning                         | Hue     |
// |---------------------------------|---------|
// | 2xx, success, healthy, online   | green   |
// | 3xx, info, GET                  | blue    |
// | 4xx, warning, PUT               | amber   |
// | 5xx, error, critical, DELETE    | red     |
// | POST                            | emerald |
// | PATCH                           | violet  |
// | 1xx, unknown, neutral, counts   | neutral |
import type { BadgeProps } from '@/yads/components/Badge';

export type BadgeHue = NonNullable<BadgeProps['color']>;

/** The legacy shadcn badge variants, kept as meanings rather than styles. */
export type StatusTone = 'neutral' | 'info' | 'success' | 'warning' | 'danger';

export const TONE_HUE: Record<StatusTone, BadgeHue> = {
  neutral: 'neutral',
  info: 'blue',
  success: 'green',
  warning: 'amber',
  danger: 'red',
};

/** Hue for an HTTP status code, by class. Anything outside 2xx-5xx is neutral. */
export function httpStatusHue(status: number): BadgeHue {
  return TONE_HUE[httpStatusTone(status)];
}

export function httpStatusTone(status: number): StatusTone {
  if (status >= 200 && status < 300) return 'success';
  if (status >= 300 && status < 400) return 'info';
  if (status >= 400 && status < 500) return 'warning';
  if (status >= 500 && status < 600) return 'danger';
  return 'neutral';
}

/** Hue for an HTTP method. Unknown methods are neutral. */
export function httpMethodHue(method: string | undefined): BadgeHue {
  switch (method?.toUpperCase()) {
    case 'GET':
      return 'blue';
    case 'POST':
      return 'emerald';
    case 'PUT':
      return 'amber';
    case 'PATCH':
      return 'violet';
    case 'DELETE':
      return 'red';
    default:
      return 'neutral';
  }
}

/** Hue for a usage percentage: under 50 is fine, under 75 a warning, else danger. */
export function usageHue(percentage: number): BadgeHue {
  if (percentage < 50) return TONE_HUE.success;
  if (percentage < 75) return TONE_HUE.warning;
  return TONE_HUE.danger;
}

/**
 * The legacy shadcn badge variant names, still used as status words by data
 * helpers (health segments, parser health). Maps each to its hue.
 */
export type LegacyBadgeVariant =
  | 'default'
  | 'secondary'
  | 'outline'
  | 'info'
  | 'success'
  | 'warning'
  | 'destructive';

const VARIANT_TONE: Record<LegacyBadgeVariant, StatusTone> = {
  default: 'info',
  secondary: 'neutral',
  outline: 'neutral',
  info: 'info',
  success: 'success',
  warning: 'warning',
  destructive: 'danger',
};

export function variantHue(variant: LegacyBadgeVariant): BadgeHue {
  return TONE_HUE[VARIANT_TONE[variant]];
}

/**
 * Fill for a chart mark that carries a status: a status-class bar, a meter.
 * The same tones as the badge hues above, as the theme's status colors, which
 * follow light and dark. Text beside the mark never takes this color.
 */
export const TONE_FILL: Record<StatusTone, string> = {
  neutral: 'var(--content-subtle)',
  info: 'var(--info)',
  success: 'var(--success)',
  warning: 'var(--warning)',
  danger: 'var(--content-danger)',
};

/** Tone for a usage percentage, the same steps as usageHue. */
export function usageTone(percentage: number): StatusTone {
  if (percentage < 50) return 'success';
  if (percentage < 75) return 'warning';
  return 'danger';
}
