import { useCallback, useContext, useMemo, useState } from 'react'
import type { CSSProperties, ComponentPropsWithRef, ReactNode } from 'react'
import { Collapsible as CollapsiblePrimitive } from '@base-ui/react/collapsible'
import { PanelLeft } from 'lucide-react'
import type { LucideIcon } from 'lucide-react'

import { cn } from '../../lib/cn'
import { useNavShell } from '../AppShell/context'
import { ResizeHandle } from '../Resize'
import { dismissesOverlay } from './dismiss'
import { findSelected } from './selected'
import { Popover } from '../Popover'
import { Tooltip } from '../Tooltip'
import { NavContext, type NavContextValue } from './context'
import { NavItem } from './NavItem'
import { navSurface } from './styles'
import { Text } from '../Text'

/**
 * SideNav — the vertical navigation rail of an application.
 *
 * Mirrors the Figma component set "Side Navigation" (`40004484:25806`, the
 * `Collapsed` × `Floating` axes) together with "Nav Section List"
 * (`40004504:29320`) and "Nav Section Header" (`40004511:33365`, itself now a
 * set with a `Collapsed` axis), which are its `Section`. Composed
 * API, like Tabs, Menu and Accordion:
 *
 *     <SideNav aria-label="Main">
 *       <SideNav.Section header="Workspace">
 *         <NavItem href="/" startIcon={Home} selected>Home</NavItem>
 *         <SideNav.Group label="Projects" startIcon={Folder}>
 *           <NavItem href="/p/atlas">Atlas</NavItem>
 *         </SideNav.Group>
 *       </SideNav.Section>
 *     </SideNav>
 *
 * **`aria-label` is required by the type.** A `<nav>` is a landmark, an app
 * with a side rail almost always has a second one in the header, and two
 * unnamed landmarks of the same role are indistinguishable in a screen
 * reader's list. Cheap to demand at the point where the answer is known.
 *
 * **The logo and the utilities are props, not children.** Figma draws them as
 * slots rather than as free content, and it pins the utilities to the bottom —
 * which a child cannot be relied on to do, because it depends on being last.
 * As props they are placed by the component, `TopNav` takes the same two, and
 * `children` means one thing in both bars: the pages.
 *
 * **Nineteenth Base UI component, and the standalone `Collapsible` the library
 * had deliberately left out.** `Accordion` skipped it on the grounds that
 * "Figma draws only the accordion, and a disclosure with no group around it is
 * a different component". Figma has since drawn one: `Nav Item`'s `Expand` /
 * `Expand Open` / `Indent` booleans are a disclosure, and `SideNav.Group` is
 * it. The open and close are one CSS transition on Base UI's measured
 * `--collapsible-panel-height`, exactly as Accordion's panel is.
 *
 * **Collapsed, the rail is 56px and every label becomes a tooltip.** That part
 * is `NavItem`'s doing; see its note on why an unlabelled icon is not shippable
 * even though Figma draws no tooltip.
 *
 * **`resizable` puts a `ResizeHandle` on the rail's right edge.** Inside a
 * framed `AppShell` the handle *is* the shell's 8px gap — the same width,
 * sitting exactly in it; docked, or outside a shell, it straddles the seam,
 * 4px each side, as `Table`'s does. It sets the **expanded** width, between
 * `minWidth` and `maxWidth`; the collapsed rail is always 56. Resizing a
 * collapsed rail expands it: the handle reports the rail's real width, so
 * the edge follows the hand, and the first change lands on `minWidth` — a
 * rail cannot be expanded to less than that — after which the edge tracks
 * the pointer. Shrinking a collapsed rail does nothing. The width goes in a
 * custom property a utility reads back (`w-(--side-nav-width)`), never an
 * inline `width`, and the rail's width transition is switched off for the
 * length of a pointer drag so the edge does not trail the hand.
 */

const sideNav = {
  root: 'flex h-full flex-col gap-3 p-2',
  // The collapse and the keyboard steps ease; a pointer drag switches it off
  // (`transition-none`) so the edge does not trail the hand by 410ms.
  transition: 'transition-[width] duration-medium ease-standard',
  // 224px and 56px, Figma's two variants. w-14 is the 40px item plus the root's
  // 8px padding either side.
  expanded: 'w-56',
  // A width the user has set. The value lives in the variable, the width in
  // the class: Popover's arrangement, so nothing here is an inline `width` a
  // responsive rule could not reach past.
  sized: 'w-(--side-nav-width)',
  collapsed: 'w-14',
}

/** Figma's drawn width; the default when nobody has resized. */
export const SIDE_NAV_WIDTH = 224
/** The icon rail: the 40px item plus 8px of padding either side. Not resizable. */
export const SIDE_NAV_COLLAPSED_WIDTH = 56
export const SIDE_NAV_MIN_WIDTH = 192
export const SIDE_NAV_MAX_WIDTH = 400


export interface SideNavProps
  extends Omit<ComponentPropsWithRef<'nav'>, 'children' | 'className'> {
  /** The sections. `SideNav.Section` and `SideNav.Group`, or bare `NavItem`s. */
  children: ReactNode
  /**
   * Names the landmark. Required: a page with a side rail almost always has a
   * second `<nav>` in its header.
   */
  'aria-label': string
  /** The brand mark, in the 40px square at the top of the rail. */
  logo?: ReactNode
  /**
   * The rows pinned to the bottom — help, notifications, the account. They
   * default to `size="small"`, which is Figma's Secondary.
   */
  utilities?: ReactNode
  /** Collapsed to the 56px icon rail. Controlled. */
  collapsed?: boolean
  /** The starting state when `collapsed` is not controlled. */
  defaultCollapsed?: boolean
  /** Called with the next state when the collapse toggle is pressed. */
  onCollapsedChange?: (collapsed: boolean) => void
  /**
   * Extra content directly under the header — Figma's Top Slot. Several rows
   * stack with no gap between them, as the file's `Top Slot Content` does; the
   * rail's 12px comes before and after the slot, not inside it.
   */
  top?: ReactNode
  /** Extra content directly above the utilities — Figma's Bottom Slot. Stacked like `top`. */
  bottom?: ReactNode
  /**
   * Whether the rail is lifted off the page. Figma's `Floating` axis, and it is
   * **only the drop shadow** — the radius and padding are identical either way.
   * `false`, the default, is the rail inset inside the app window, still
   * rounded, just not casting onto it.
   *
   * Inside an `AppShell` the default comes from the shell: lifted in
   * `floating`, flush in `contained` and whenever the frame is off. Setting it
   * here overrides that. Outside a shell it is `false`.
   */
  floating?: boolean
  /**
   * Draws a `ResizeHandle` on the right edge so the user can set the expanded
   * width. Inside a framed `AppShell` the handle is the shell's 8px gap; docked
   * or outside a shell it straddles the seam. Collapsed, the rail stays 56 and
   * any resize expands it.
   */
  resizable?: boolean
  /** The expanded width in pixels. Controlled; clamped to `minWidth`..`maxWidth`. */
  width?: number
  /** The starting expanded width when `width` is not controlled. Figma's 224. */
  defaultWidth?: number
  /** Called with the next width as the handle moves — every step of a drag, so persist on your own schedule. */
  onWidthChange?: (width: number) => void
  /** The narrowest the expanded rail can be made. 192 (`w-48`). */
  minWidth?: number
  /** The widest. 400 (`w-100`). */
  maxWidth?: number
  className?: string
}

export function SideNav({
  children,
  logo,
  utilities,
  collapsed: collapsedProp,
  defaultCollapsed = false,
  onCollapsedChange,
  top,
  bottom,
  floating: floatingProp,
  resizable = false,
  width: widthProp,
  defaultWidth = SIDE_NAV_WIDTH,
  onWidthChange,
  minWidth = SIDE_NAV_MIN_WIDTH,
  maxWidth = SIDE_NAV_MAX_WIDTH,
  className,
  ...props
}: SideNavProps) {
  const shell = useNavShell()
  // The shell knows what the rail is sitting in and the rail does not, so the
  // default is the ancestor's to state — once, on the shell, rather than again
  // here. An explicit prop still wins.
  const floating = floatingProp ?? (shell ? shell.page === 'floating' && shell.frame : false)
  // Square corners against the window edge. Only the shell can say it.
  const docked = shell ? !shell.frame : false
  const [uncontrolled, setUncontrolled] = useState(defaultCollapsed)
  const collapsed = collapsedProp ?? uncontrolled

  const setCollapsed = useCallback(
    (next: boolean) => {
      if (collapsedProp === undefined) setUncontrolled(next)
      onCollapsedChange?.(next)
    },
    [collapsedProp, onCollapsedChange],
  )
  const toggle = useCallback(() => setCollapsed(!collapsed), [collapsed, setCollapsed])

  const clampWidth = (next: number) => Math.max(minWidth, Math.min(maxWidth, next))
  const [uncontrolledWidth, setUncontrolledWidth] = useState(defaultWidth)
  const width = clampWidth(widthProp ?? uncontrolledWidth)
  const setWidth = (next: number) => {
    if (widthProp === undefined) setUncontrolledWidth(next)
    onWidthChange?.(next)
  }
  // A pointer drag is in flight: the width transition is off for its length.
  const [resizing, setResizing] = useState(false)
  // Only a rail somebody can resize, or has sized, carries the variable; every
  // other rail renders exactly the `w-56` it always did.
  const sized = resizable || widthProp !== undefined

  const ctx = useMemo<NavContextValue>(
    () => ({ collapsed, size: 'default', indent: false, width }),
    [collapsed, width],
  )
  const utilityCtx = useMemo<NavContextValue>(
    () => ({ collapsed, size: 'small', indent: false, width }),
    [collapsed, width],
  )

  return (
    <nav
      className={cn(
        navSurface({ floating, docked }),
        sideNav.root,
        resizing ? 'transition-none' : sideNav.transition,
        collapsed ? sideNav.collapsed : sized ? sideNav.sized : sideNav.expanded,
        // The handle is positioned off this box.
        resizable && 'relative',
        className,
      )}
      style={sized ? ({ '--side-nav-width': `${width}px` } as CSSProperties) : undefined}
      // The marker an `AppShell` hides below 768 when it also holds a
      // `MobileNav`. Only a marker: the breakpoint and the rule are the shell's.
      data-wide-nav=""
      {...props}
    >
      <NavContext.Provider value={ctx}>
        {/*
          Figma's Header frame. Expanded it is a 12px-gapped row with the logo
          and the toggle pushed apart; collapsed it stacks them with **no gap**
          at all, two 40px squares making an 80px block.

          `items-start`, not `items-center`, and that is the whole fix for the
          logo drifting during the collapse. The width animates over 410ms but
          the flex direction flips on the same frame the state does, so for the
          length of the animation the logo is centered in a box that is still
          most of 224px wide and slides left as it shrinks. Left-aligned it
          starts and ends at x=8 and never moves. Figma agrees — the collapsed
          Header's counter-axis alignment is MIN, not CENTER; the two look
          identical at rest only because the box ends up exactly 40 wide.
        */}
        <div
          className={cn(
            'flex shrink-0',
            collapsed ? 'flex-col items-start gap-0' : 'items-center justify-between gap-3',
          )}
        >
          {logo ? (
            <span className="flex size-10 shrink-0 items-center justify-center">{logo}</span>
          ) : null}
          {/*
            Figma draws the toggle as a Nav Item with the label off, which is
            what this is. `aria-expanded` describes the rail it controls, and
            the label names the action rather than the state — "Collapse
            navigation" while it is open.
          */}
          {/*
            Tooltipped in both states, which is the one place a nav tooltip is
            not about the rail being collapsed: the toggle never has a label, so
            it is the only control here that is unexplained even at full width.
            The tooltip text and the accessible name are the same string on
            purpose — a visible label that is not part of the accessible name is
            a WCAG 2.5.3 failure, and keeping them identical makes that
            impossible to get wrong later.
          */}
          <Tooltip label={collapsed ? 'Expand' : 'Collapse'} side="right">
            <NavItem
              startIcon={PanelLeft}
              aria-label={collapsed ? 'Expand' : 'Collapse'}
              aria-expanded={!collapsed}
              onClick={toggle}
            />
          </Tooltip>
        </div>

        {/*
          Figma's Top Slot holds a `Top Slot Content` frame: one column, gap 0.
          The slot's rows go inside it rather than straight into the rail,
          whose children are 12px apart — two rows passed as a fragment came
          out 12px apart (Yet Social's Search and Yak). `shrink-0` so the
          sections, not this, give up height when the rail runs short.
          Bottom is the same slot mirrored, so it gets the same column.
        */}
        {top ? <div className="flex shrink-0 flex-col">{top}</div> : null}

        {/*
          The one scrolling region. `min-h-0` because a flex child will not
          shrink below its content without it, which would push the utilities
          off the bottom instead of scrolling.

          `gap-2` — Figma's Nav Sections slot is 8, in both the expanded and the
          collapsed variant. It is the root that uses 12.

          The negative margins are not a trick: `overflow-y-auto` establishes a
          clip box, and the focus ring paints 4px outside the row it is on, so
          without them the first and last rows lose the outer half of their
          ring. The padding pushes the clip box out by exactly that 4px and the
          margin takes the space back, leaving the layout where it was.
        */}
        <div className="-mx-1 -my-1 flex min-h-0 flex-1 flex-col gap-2 overflow-y-auto px-1 py-1">
          {children}
        </div>

        {bottom ? <div className="flex shrink-0 flex-col">{bottom}</div> : null}

        {utilities ? (
          <NavContext.Provider value={utilityCtx}>
            <div className="flex shrink-0 flex-col">{utilities}</div>
          </NavContext.Provider>
        ) : null}
      </NavContext.Provider>

      {resizable ? (
        /*
          The handle reports the rail's *real* width, so the edge follows the
          hand: collapsed it says 56, with 56 as its floor, and any change from
          there expands the rail — clamped up to `minWidth`, because there is
          no such thing as a 64px expanded rail. Shrinking a collapsed rail
          clamps back to 56 and never fires. `aria-valuemin` moves with the
          state so `valuenow` is never below it.

          Where it sits is the shell's fact, read off the context the rail
          already has: a framed shell has an 8px gap and the handle is that
          gap; docked, or with no shell, there is no gap and it straddles the
          seam — 4px over the rail's own padding, 4px over the page's — which
          is `Table`'s arrangement. `z-10` so the straddling half paints over
          the page's positioned children, as Table's does.
        */
        <ResizeHandle
          label={`Resize ${props['aria-label']}`}
          orientation="vertical"
          value={collapsed ? SIDE_NAV_COLLAPSED_WIDTH : width}
          min={collapsed ? SIDE_NAV_COLLAPSED_WIDTH : minWidth}
          max={maxWidth}
          step={8}
          largeStep={40}
          valueText={(value) => (collapsed ? 'Collapsed' : `${value} pixels`)}
          onResize={(next) => {
            if (collapsed) setCollapsed(false)
            setWidth(clampWidth(next))
          }}
          onResizeStart={() => setResizing(true)}
          onResizeEnd={() => setResizing(false)}
          className={cn(
            'absolute inset-y-0 right-0 z-10 w-2',
            shell?.frame ? 'translate-x-full' : 'translate-x-1/2',
          )}
        />
      ) : null}
    </nav>
  )
}

export interface SideNavSectionProps
  extends Omit<ComponentPropsWithRef<'div'>, 'children' | 'className'> {
  /** The rows. */
  children: ReactNode
  /**
   * The group label above the rows — Figma's Nav Section Header. Dropped
   * entirely when the rail is collapsed, which is what the Figma variant does:
   * there is no room for it, and a heading over an unlabelled icon says
   * nothing anyway.
   */
  header?: string
  className?: string
}

function SideNavSection({ children, header, className, ...props }: SideNavSectionProps) {
  const { collapsed } = useContext(NavContext)

  return (
    /*
      `gap-2` only when collapsed, and only between the rule and the rows —
      which is why the rows need their own wrapper below. Expanded, Figma's
      Nav Section List is gap 0: the header text sits straight on top of the
      first row.

      **Collapsed, the 8px is what centres the rule.** The space between one
      section's last row and the next section's first row is the Nav Sections
      gap above the rule and this gap below it. Figma currently draws 8 above
      and 12 below, so the rule sits high in that span; 8 on both sides is what
      "vertically centered" actually means, and it keeps both halves on
      `spacing/2` — 10 and 10 would center it too but there is no token for 10.
    */
    <div className={cn('flex flex-col', collapsed && 'gap-2', className)} {...props}>
      {header ? (
        collapsed ? (
          /*
            Collapsed, Figma swaps the header text for a rule — its
            `Nav Section Header / Collapsed=True` is now the 1px line itself,
            where it used to be a 12px band holding one. `aria-hidden`, and not
            the library's `Divider`: that renders `role="separator"`, and a
            separator with no name between two groups of links is noise to a
            screen reader rather than structure — the call Accordion made about
            its own item rules.

            `nav-content-subtle` at 40%: Figma carries the opacity on the
            Divider *instance* rather than on the paint, so the stroke reads as
            a full-strength Nav Content/Subtle and only the node is faded. Both
            halves are needed — the token alone is twice as strong as drawn.
          */
          <span aria-hidden className="h-px w-full shrink-0 bg-nav-content-subtle/40" />
        ) : (
          // px-3 = spacing/3, py-1 = spacing/1, text-sm = 12/20, and the one
          // place `nav-content-subtle` paints text. Not a heading element:
          // these are group labels inside a landmark, and putting four of them
          // in the page outline is noise rather than structure. Tabs reached
          // the same conclusion about its strip.
          <Text render={<span />} size="sm" color="inherit" className="px-3 py-1 text-nav-content-subtle">{header}</Text>
        )
      ) : null}
      {/*
        Figma's Pages slot. It exists here for the same reason it does there:
        the section's gap belongs between the header and the rows, and the rows
        themselves are flush. Without this wrapper `gap-2` would push every row
        in the section apart as well.
      */}
      <div className="flex flex-col">{children}</div>
    </div>
  )
}

SideNavSection.displayName = 'SideNav.Section'

export interface SideNavGroupProps {
  /** The rows revealed when the group opens. They carry the 24px indent. */
  children: ReactNode
  /**
   * The group's name.
   *
   * A `string`, not a `ReactNode`, and the flyout is why: collapsed, this is
   * the trigger's whole accessible name and the panel's as well, and neither
   * can be built out of arbitrary nodes.
   */
  label: string
  /** The trigger's leading glyph. */
  startIcon?: LucideIcon
  /**
   * Open on first render, without controlling it. Applies to the expanded
   * disclosure only — the collapsed rail's flyout owns its own state, because
   * it is a hover-and-click popup rather than a section of the rail.
   *
   * Defaults to whether the group holds the `selected` row, and a group
   * opens on its own when one of its rows becomes selected — the page you are
   * on is never folded away. Pass `false` to start closed regardless.
   */
  defaultOpen?: boolean
  /** Open state of the expanded disclosure, controlled. */
  open?: boolean
  /** Called when the expanded disclosure opens or closes. */
  onOpenChange?: (open: boolean) => void
  className?: string
}

function SideNavGroup({
  children,
  label,
  startIcon,
  defaultOpen,
  open,
  onOpenChange,
  className,
}: SideNavGroupProps) {
  const parent = useContext(NavContext)
  const [flyoutOpen, setFlyoutOpen] = useState(false)

  /*
    Derived, not declared: a group holding the selected row starts open, and
    opens when navigation moves a row inside it to selected. MobileNav's
    trigger reads the same fact from the same tree. The state stays the
    group's own — the user can still fold away the group they are in — so
    this is an adjustment during render on the *change*, React's pattern for
    state that follows a prop, rather than `open` computed from the children
    (which would make the group impossible to close). A `defaultOpen` that
    changes after mount is ignored by Base UI, which is why this cannot be
    left to the caller without making the group fully controlled.
  */
  const holdsSelected = useMemo(() => findSelected(children) !== null, [children])
  const [innerOpen, setInnerOpen] = useState(defaultOpen ?? holdsSelected)
  const [heldSelected, setHeldSelected] = useState(holdsSelected)
  if (holdsSelected !== heldSelected) {
    setHeldSelected(holdsSelected)
    if (holdsSelected) setInnerOpen(true)
  }
  const handleOpenChange = useCallback(
    (next: boolean) => {
      setInnerOpen(next)
      onOpenChange?.(next)
    },
    [onOpenChange],
  )
  const childCtx = useMemo<NavContextValue>(
    () => ({ ...parent, indent: true }),
    [parent],
  )
  /*
    Inside the flyout the rail's collapse does not apply: the rows show their
    labels, and they are not sitting under a visible parent row, so they take no
    indent either. Only the size carries through.
  */
  const flyoutCtx = useMemo<NavContextValue>(
    () => ({ collapsed: false, size: parent.size, indent: false }),
    [parent.size],
  )

  /*
    Collapsed, the panel has nowhere to open into: a 56px rail would hold a
    column of indistinguishable icons. So the group becomes a **flyout** — the
    rows appear beside the rail, at their expanded width, which is the only
    place there is room for them.

    Opens on hover after 200ms and on click, both of which Base UI's Popover
    trigger gives us. Hover is what makes a rail browsable without committing to
    a click, and the 200ms is what stops it firing while the pointer crosses on
    its way somewhere else. Escape and outside-click close it; clicking a row
    closes it too, which is why the open state is held here rather than left
    uncontrolled — a flyout still standing over the page after you have followed
    a link out of it is the thing that makes this pattern feel broken.

    **No tooltip on this trigger, unlike every other collapsed row.** It has no
    children, so `NavItem` does not wrap it — and it must not, because the
    tooltip and the flyout would both answer the same hover. The flyout carries
    the group's name in its own header instead, which is more than the tooltip
    was saying.
  */
  /*
    A parent row hiding the page you are on wears the selected state for it:
    a closed group, or any group on the collapsed rail, where the rows are only
    ever in the flyout. Visual only — the trigger is a button, not the page, so
    `aria-current` stays on the row itself.
  */
  if (parent.collapsed) {
    return (
      <Popover open={flyoutOpen} onOpenChange={setFlyoutOpen}>
        <Popover.Trigger
          openOnHover
          delay={200}
          closeDelay={120}
          render={
            <NavItem
              startIcon={startIcon}
              aria-label={label}
              holdsSelected={holdsSelected}
              className={className}
            />
          }
        />
        <Popover.Popup
          side="right"
          align="start"
          sideOffset={8}
          // The expanded rail's width. The flyout is the group as it would have
          // looked had there been room, so it is the rail's own width — the
          // drawn 224, or whatever the user has resized it to — rather than
          // the Popover's own 324 default.
          width={parent.width ?? SIDE_NAV_WIDTH}
          label={label}
          className={cn(
            // Repainted onto the navigation tier. The rows inside are NavItems,
            // which draw with --nav-*; on the Popover's own semantic surface a
            // `neutral-inverse` label would be near-white text on white. It also
            // reads correctly: the flyout is the rail continuing outward, not a
            // dialog that happens to hold links.
            'border-transparent bg-nav-background p-2 text-nav-content-primary',
            // gap-0, matching an expanded section, where the header sits
            // straight on top of the first row.
            'gap-0',
          )}
        >
          {/*
            Not `Popover.Title`, which renders a real heading. `SideNav.Section`
            already decided against headings for group labels — four of them in
            the page outline is noise rather than structure — and a flyout is the
            same label by another route. The name still reaches assistive tech,
            through the popup's `label`.
          */}
          <Text render={<span />} size="sm" color="inherit" className="px-3 py-1 text-nav-content-subtle">{label}</Text>
          <NavContext.Provider value={flyoutCtx}>
            {/* eslint-disable-next-line jsx-a11y/click-events-have-key-events, jsx-a11y/no-static-element-interactions */}
            <div
              className="flex flex-col"
              onClick={(event) => {
                if (dismissesOverlay(event)) setFlyoutOpen(false)
              }}
            >
              {children}
            </div>
          </NavContext.Provider>
        </Popover.Popup>
      </Popover>
    )
  }

  const isOpen = open ?? innerOpen
  return (
    <CollapsiblePrimitive.Root
      open={isOpen}
      onOpenChange={handleOpenChange}
      className={cn('flex flex-col', className)}
    >
      {/*
        The label goes inside the rendered element rather than on the Trigger.
        Both put it in the same place at runtime, but only this one satisfies
        NavItem's own type: an item with no children has to carry an
        `aria-label`, and children handed to the Trigger are invisible to the
        checker looking at `<NavItem />`.
      */}
      <CollapsiblePrimitive.Trigger
        render={
          <NavItem startIcon={startIcon} expandable holdsSelected={holdsSelected && !isOpen}>
            {label}
          </NavItem>
        }
      />
      <CollapsiblePrimitive.Panel
        // The whole animation. Base UI measures the panel and publishes the
        // result as --collapsible-panel-height; this transitions to it and
        // collapses to zero for the frame before opening and before closing.
        // Accordion's panel, one component over.
        //
        // `overflow-clip` with a 4px clip margin, not `overflow-hidden`: the
        // rows inside are flush with the panel's box, and the focus ring
        // paints 2+2px outside a row, so a plain clip cut the first row's ring
        // at the top and every row's at both sides — permanently, since the
        // class stays after the height returns to `auto`. The margin lets the
        // ring through on every side while still bounding the collapsing
        // content. TreeList's panel, which found it.
        className="h-(--collapsible-panel-height) overflow-clip [overflow-clip-margin:--spacing(1)] transition-[height] duration-fast ease-standard data-[ending-style]:h-0 data-[starting-style]:h-0"
      >
        <NavContext.Provider value={childCtx}>
          <div className="flex flex-col">{children}</div>
        </NavContext.Provider>
      </CollapsiblePrimitive.Panel>
    </CollapsiblePrimitive.Root>
  )
}

SideNavGroup.displayName = 'SideNav.Group'

SideNav.Section = SideNavSection
SideNav.Group = SideNavGroup
SideNav.displayName = 'SideNav'
