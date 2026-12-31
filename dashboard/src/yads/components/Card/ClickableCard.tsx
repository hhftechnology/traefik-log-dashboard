import type { ComponentPropsWithRef, ReactNode, Ref } from 'react'
import { useRender } from '@base-ui/react/use-render'

import { cn } from '../../lib/cn'
import { clickableCard, type CardPadding, type ClickableCardEmphasis } from './styles'

/**
 * ClickableCard — a card that is itself the hit target.
 *
 * Mirrors the Figma component set `Clickable Card` (`40004251:16237`), whose
 * axes are `Emphasis` default | ghost × `State` default | hover | focus |
 * disabled. Figma's kanban composition (`40004220:13045`) is a column of these
 * inside a `ContentBlock`.
 *
 * **A separate component from `Card`, because the file draws two sets and the
 * axes do not overlap.** `accent` and `floating` exist only on the static card;
 * `ghost` only on this one. A single component would have to accept `accent`
 * together with `ghost`, which no variant in the file draws and no caller wants.
 *
 * **The element follows what you pass** — the library's rule about deriving a
 * variant from a value that already says it. `href` makes an `<a>`, `render`
 * hands it to a router link, and everything else is a `<button>`. That is
 * `useRender` from `@base-ui/react/use-render`, the same contract `Link`,
 * `Tooltip.Trigger` and `Menu.Trigger` already expose, so the library still has
 * one polymorphism idiom and no `asChild`. Thirteenth Base UI component, and
 * the second that is a hook rather than a component.
 *
 * **Nested interactive elements work.** A Button or Link inside the card
 * handles its own click and stops it there — a product card that navigates with
 * an "Add to cart" button in it is fine, and the `NestedInteractive` story shows
 * it. What is *not* fine is nesting one hit target inside another: an `<a>`
 * inside a `<button>` is invalid HTML and axe will say so.
 */
export interface ClickableCardProps
  extends Omit<ComponentPropsWithRef<'button'>, 'type' | 'disabled'> {
  /** Whatever the card is about. Stacked, with 8px between children. */
  children: ReactNode
  /**
   * Which surface the card draws. `ghost` has no visible edge — the list row,
   * for a mail list or a nav. It disappears on a `surface-background-primary` parent
   * and is a white block on the canvas, so check what is behind it.
   */
  emphasis?: ClickableCardEmphasis
  /**
   * Inner padding, as a spacing token step — the same names the file binds, so
   * `padding={4}` is `spacing/4`. `3` is what Figma draws. Use `0` for content
   * that has to reach the border.
   */
  padding?: CardPadding
  /** Makes the card an `<a>`. Without it, it is a `<button type="button">`. */
  href?: string
  /**
   * Renders the card at 40% opacity, out of the tab order, and inert. A card
   * that is a link becomes a `<span>`, and `render` is dropped.
   */
  disabled?: boolean
  /**
   * Marks this as the one currently being viewed — the open message in a mail
   * list, the active item in a nav. Sets `aria-current`.
   *
   * Deliberately **not** `aria-pressed`: this is a navigation state, not a
   * toggle. A card picked as one of a set is `Radio.Card`, which wears this
   * card's selected surface with `aria-checked` instead.
   */
  selected?: boolean
  /**
   * Renders the card as your own link, a router's usually:
   * `render={<NextLink href="/mail/1" />}`. Base UI's `render` contract. The
   * card counts as a link, so it takes no `type` and no `disabled` attribute.
   */
  render?: useRender.RenderProp
}

export function ClickableCard({
  children,
  emphasis = 'default',
  padding = 3,
  href,
  disabled = false,
  selected = false,
  render,
  className,
  ref,
  ...props
}: ClickableCardProps) {
  const isLink = href !== undefined || render !== undefined
  const disabledLink = isLink && disabled

  return useRender({
    /*
      A disabled link is not a link. `<a>` has no disabled attribute and
      `pointer-events-none` alone would leave it in the tab order, so a disabled
      link becomes a `<span>`, which cannot be tabbed to or followed. Link's
      answer, and Breadcrumbs' before it. `render` is dropped too, because a
      router link still follows its own `to`. A disabled button keeps its element
      and takes the native attribute.
    */
    render: disabledLink ? undefined : render,
    ref: ref as Ref<HTMLElement>,
    defaultTagName: disabledLink ? 'span' : isLink ? 'a' : 'button',
    props: {
      // The span keeps the role, as Button's does: a card can be named by
      // `aria-label`, which a bare span may not carry.
      ...(disabledLink && { role: 'link' }),
      ...props,
      className: cn(clickableCard({ emphasis, padding, selected, disabled }), className),
      // Only when there is one: an explicit undefined would overwrite the `href`
      // a router link in `render` works out for itself.
      ...(href !== undefined && !disabled && { href }),
      // Not `submit`, which is what a bare <button> inside a form defaults to.
      type: isLink ? undefined : 'button',
      disabled: isLink ? undefined : disabled || undefined,
      /*
        On the <span> path there is no native attribute to carry it, and this is
        not decoration: `opacity-40` puts the text below 4.5:1, and axe only
        exempts an inactive component by walking up from the text looking for a
        disabled control or `aria-disabled`. Link's finding, Slider's before it.
      */
      'aria-disabled': disabledLink ? true : undefined,
      // `true` rather than `page`: the card is an item in a list, not the
      // navigation entry for the page you are on.
      'aria-current': selected ? true : undefined,
      children,
    },
  })
}

ClickableCard.displayName = 'ClickableCard'
