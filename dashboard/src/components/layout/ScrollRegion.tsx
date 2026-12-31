// A fixed-height list that scrolls, on native overflow.
//
// Replaces the legacy Radix scroll area. YADS
// has no scroll-area primitive and the dashboard needs no custom scrollbar, so
// this is a plain overflow box on YADS tokens. It takes keyboard focus, with the
// YADS focus ring, so keyboard users can scroll it (axe: scrollable-region-
// focusable), and it is a named region when given a label.
import type { ComponentPropsWithRef } from 'react';
import { cn } from '@/yads/lib/cn';
import { focusRing } from '@/yads/lib/focus';

export interface ScrollRegionProps extends ComponentPropsWithRef<'div'> {
  /** Names the region for assistive technology. */
  label?: string;
}

export function ScrollRegion({ label, className, children, ...props }: ScrollRegionProps) {
  return (
    <div
      tabIndex={0}
      role={label ? 'region' : undefined}
      aria-label={label}
      className={cn('overflow-y-auto overscroll-contain rounded-container-inner', focusRing, className)}
      {...props}
    >
      {children}
    </div>
  );
}
