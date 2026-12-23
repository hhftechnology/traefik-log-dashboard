import { createContext, useContext, type ReactNode } from 'react'

import type { SelectSize } from './Select'
import type { StartIcon } from '../Icon'

/** One row as the trigger needs it: its value, its label and its icon. */
export interface SelectItemEntry {
  value: unknown
  label: ReactNode
  startIcon?: StartIcon
}

export interface SelectContextValue {
  multiple: boolean
  size: SelectSize
  /**
   * Called by each `Select.Item` as it renders, so a row inside a wrapper
   * component, which `collectItems` can't see into, still names its value in
   * the trigger once the list has opened. Unset outside a `Select`.
   */
  registerItem?: (entry: SelectItemEntry) => void
}

/**
 * What a `Select` tells the items inside it.
 *
 * Two things travel down, and neither is a prop on `Select.Item` for the same
 * reason `size` is not a prop on an InputGroup addon: an item cannot be a
 * different size from the select it sits in, and it cannot disagree with it
 * about whether the select takes one value or several. Letting a caller say so
 * would only let the two contradict each other.
 *
 * `multiple` is what swaps the item's anatomy — a trailing check for a single
 * select, a leading checkbox for a multi one, which is Figma's `Type` property
 * on the Select Menu Item set.
 *
 * The third, `registerItem`, travels up: see `SelectContextValue`.
 *
 * Deliberately not exported from the package.
 */
export const SelectContext = createContext<SelectContextValue>({
  multiple: false,
  size: 'default',
})

export function useSelect(): SelectContextValue {
  return useContext(SelectContext)
}
