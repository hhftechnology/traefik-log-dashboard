import { clsx, type ClassValue } from 'clsx'
import { extendTailwindMerge } from 'tailwind-merge'
import { defaultConfig } from 'tailwind-variants'

/**
 * tailwind-merge only knows Tailwind's own scale names. A name YADS adds to the
 * theme, and a caller's override of it, are two unrelated classes to it: both
 * survive, and which one paints is down to stylesheet order. Nothing errors.
 * So every custom name in `theme.css` is listed here, and `tokens.test.ts`
 * holds each list to the generated file.
 */

/** The radius roles from Figma's Border Radius collection (section 2c of `theme.css`). */
export const RADIUS_ROLES = [
  'button',
  'input',
  'input-inner',
  'input-checkbox',
  'container-outer',
  'container-inner',
  'bubble',
  'bubble-tip',
]

/** `--shadow-*`: the elevation scale. */
export const SHADOWS = [
  'extra-low',
  'low',
  'low-top',
  'medium',
  'medium-top',
  'high',
  'high-top',
  'high-right',
  'high-left',
]

/** `--inset-shadow-*`: the scroll-edge shadows. */
export const INSET_SHADOWS = ['top', 'bottom', 'left', 'right']

/** `--transition-duration-*`: the nine motion durations. */
export const DURATIONS = [
  'fast-min',
  'fast',
  'fast-max',
  'medium-min',
  'medium',
  'medium-max',
  'slow-min',
  'slow',
  'slow-max',
]

/** `--ease-*`: the motion curve. */
export const EASES = ['standard']

// Duration is not a theme key in tailwind-merge, so its class group is
// extended instead.
const mergeConfig = {
  extend: {
    theme: { radius: RADIUS_ROLES, shadow: SHADOWS, 'inset-shadow': INSET_SHADOWS, ease: EASES },
    classGroups: { duration: [{ duration: DURATIONS }] },
  },
}

const twMerge = extendTailwindMerge(mergeConfig)

// tailwind-variants carries its own merger, configured from this shared
// object. Mutated in place rather than replaced: every `tv()` already holds a
// reference to it, and it is read at merge time, not when the recipe is made.
Object.assign(defaultConfig.twMergeConfig ?? (defaultConfig.twMergeConfig = {}), mergeConfig)

/**
 * Joins class names and lets a later class win over an earlier one in the same
 * group — so `cn('px-3', 'px-4')` yields `px-4` rather than both. This is what
 * makes a component's `className` prop able to override its own defaults.
 */
export function cn(...inputs: ClassValue[]) {
  return twMerge(clsx(inputs))
}
