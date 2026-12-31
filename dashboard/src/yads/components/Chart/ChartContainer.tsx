import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type FocusEvent,
  type KeyboardEvent,
  type ReactElement,
  type ReactNode,
} from 'react'
import { ResponsiveContainer } from 'recharts'

import { cn } from '../../lib/cn'
import { focusRing, focusRingOnPlot } from '../../lib/focus'
import { CHART_BREAKPOINT } from './axes'
import { ChartRowHeader } from './ChartClickParts'
import { enterMarks, indexOfRow, leaveMarks, walkMarks, type ChartWalk } from './clicks'
import { ChartContext, resolveSeries, type ChartSeries } from './context'
import type { ChartSwatchShape } from './Swatch'

/**
 * ChartContainer — what every chart in the library sits in.
 *
 * It owns the four things no individual chart should have to solve twice: the
 * size the plot gets, whether that size counts as wide, the resolved series list
 * its legend and tooltip need, and the accessible alternative to a picture made
 * of paths.
 *
 * ## Why there is no `ChartStyle`
 *
 * shadcn/ui's container of the same name injects a `<style>` element per chart,
 * mapping names like `--color-desktop` onto hex values, one block per theme.
 * That exists because its charts are handed raw colors with nowhere
 * theme-aware to put them. This library has somewhere: `--data-viz-*` are
 * semantic tokens, already defined at `:root` and already redefined in `.dark`.
 * A mark painted with one follows the theme with no injected CSS, no second
 * palette and no JavaScript. Porting `ChartStyle` here would add a worse copy of
 * a tier that already exists — see `palette.ts`.
 *
 * ## The accessible alternative is a table, not just a label
 *
 * `role="img"` plus an `aria-label` gets a chart past an automated check and
 * leaves a screen reader user with a sentence where everyone else has thirty-one
 * days of data. So the container renders both: the plot, labeled, and a
 * visually hidden `<table>` carrying every value.
 *
 * The order matters and is easy to get backwards. `role="img"` makes an
 * element's whole subtree opaque to assistive technology, so a table *inside*
 * it would be announced to no one. The table is therefore a **sibling** of the
 * labeled plot, not a child of it.
 *
 * ## Sizing, and the trap under it
 *
 * Recharts' `ResponsiveContainer` measures its parent. Given a parent of zero
 * width it renders **nothing at all** — not a small chart, an empty one — which
 * looks exactly like a broken component and has cost this project time before.
 * So `height` is a required number rather than a percentage, and the wrapper
 * carries an explicit `min-w-0` so a flex or grid parent cannot collapse it.
 */

export interface ChartContainerProps {
  /** The series, in a fixed order. Color and marker are assigned from position here. */
  series: readonly ChartSeries[]
  /**
   * The rows the chart plots. Also what the hidden table is built from, so it
   * has to be the same array the chart is given.
   */
  data: readonly Record<string, unknown>[]
  /** The property in each row holding the x value. */
  xKey: string
  /**
   * What this chart shows, as a sentence. Becomes the plot's accessible name and
   * the hidden table's caption — required, because a chart without one is a
   * picture with no alt text.
   */
  label: string
  /** Plot height in px. A number, never a percentage — see the sizing note above. */
  height?: number
  /** How an x value reads in the table. Defaults to `String`. */
  formatX?: (value: unknown) => string
  /** How a y value reads in the table. Defaults to `String`. */
  formatY?: (value: unknown) => string
  /** The Recharts chart element, or any node when `responsive` is `false`. */
  children: ReactElement
  /** Rendered above the plot — this is where a legend goes. */
  header?: ReactNode
  /**
   * The legend key for series that do not name a marker.
   *
   * Pass `'colorSwatch'` from any chart whose marks are areas rather than points
   * on a line — an area fill, a bar segment, a slice. Leaving it unset keeps the
   * line chart's behavior, where each series gets a rule with its own point
   * shape on it.
   */
  swatch?: ChartSwatchShape
  /**
   * Whether a marker key draws the line under its shape. On by default.
   *
   * A marker swatch is a *point on a line* — Figma's `_Swatch` draws every
   * marker style that way, and it is right for every chart whose points sit
   * on one. `Scatter` passes `false`: its points sit on nothing, and a key
   * with a line under it would describe a mark the plot does not have. The
   * legend and the tooltip both read it from context.
   */
  swatchLine?: boolean
  /**
   * Let the reader switch series off by clicking the legend.
   *
   * Figma models this as `Chart Legend Buttons` and puts it on Donut, Gauge and
   * Radar — the charts where series overlap and hiding one is how you read the
   * others. It works on any chart here, and is off by default because a legend
   * that looks clickable and is not is worse than a plain one.
   *
   * Uncontrolled: the container holds the hidden set. Nothing needs it lifted
   * yet, and a controlled pair can be added the day something does.
   */
  interactiveLegend?: boolean
  /**
   * Replace the generated data table.
   *
   * The default builds one row per `data` row with a column per series, which is
   * right for anything with an x axis. A pie is shaped the other way round — one
   * row *is* one slice — so `Donut` and `Gauge` pass their own. Hand in a bare
   * `<table>`: the container hides it, and `sr-only` on a table does not work
   * (see the render below).
   */
  table?: ReactNode
  /**
   * Content laid over the plot — a donut's total, a gauge's figure.
   *
   * It is rendered as a **sibling** of the `role="img"` element, not inside it,
   * for the same reason the data table is: `role="img"` makes its subtree opaque
   * to assistive technology, so a total placed inside would be a number nobody
   * could hear. Being a sibling, it is ordinary content and can be anything the
   * library already has.
   */
  overlay?: ReactNode
  /**
   * Wrap the children in Recharts' `ResponsiveContainer`. On by default.
   *
   * Pass `false` for a plot that is **DOM rather than SVG** — `HeatMap` is a CSS
   * grid of colored cells, and `ResponsiveContainer` requires a Recharts child.
   *
   * Everything else this container does is still wanted there: the series
   * context, the legend header, the `role="img"` labeling, the hidden data
   * table and the overlay slot. Three lines here save a heat map
   * reimplementing the accessibility work, which is the part most likely to be
   * done differently the second time.
   *
   * `Spark` is the other side of this and does not use `ChartContainer` at all —
   * it wants none of those things. The two are different answers to different
   * questions, not the same one at two settings.
   */
  responsive?: boolean
  /**
   * Open one row — the chart takes a click. The container's half of it is the
   * two ways in that are not the pointer: Enter or Space on the focused plot
   * opens the row the tooltip is on, and each row header in the generated table
   * becomes a button. The chart wires the pointer on its own marks and renders
   * `ChartActiveRow` inside the Recharts chart. See `clicks.ts`.
   *
   * `index` is into `data`. A chart passing its own `table` adds the buttons
   * itself, with `ChartRowHeader`.
   */
  onRowActivate?: (index: number) => void
  /**
   * How the arrow keys walk the plot. `'axis'`, the default, is Recharts' own
   * `accessibilityLayer`, which steps along the x axis. `'slices'` (`Donut`,
   * `Gauge`) and `'rows'` (`HorizontalBar`) are the two shapes where Recharts'
   * arrows do nothing at all, so the container walks the marks itself.
   * `'tiles'` (`TreeMap`) is a chart with no keyboard layer at all, so the
   * container also makes the plot a tab stop. `'marks'` (`Sankey`, `Scatter`)
   * keeps Recharts' tab stop and walks the marks the chart tagged with
   * `data-chart-mark`. See `walkMarks` in `clicks.ts`.
   */
  keyboard?: 'axis' | ChartWalk
  className?: string
}

export function ChartContainer({
  series,
  data,
  xKey,
  label,
  height = 280,
  formatX = (v) => String(v ?? ''),
  formatY = (v) => String(v ?? ''),
  children,
  header,
  swatch,
  swatchLine = true,
  interactiveLegend = false,
  table,
  overlay,
  responsive = true,
  onRowActivate,
  keyboard = 'axis',
  className,
}: ChartContainerProps) {
  const resolved = useMemo(() => resolveSeries(series, swatch), [series, swatch])

  const [hidden, setHidden] = useState<ReadonlySet<string>>(() => new Set())

  const toggleSeries = useCallback((key: string) => {
    setHidden((current) => {
      const next = new Set(current)
      if (next.has(key)) next.delete(key)
      else next.add(key)
      return next
    })
  }, [])

  const visibleSeries = useMemo(
    () => (hidden.size === 0 ? resolved : resolved.filter((s) => !hidden.has(s.key))),
    [resolved, hidden],
  )

  const wrapperRef = useRef<HTMLDivElement>(null)
  // Wide until measured. An unmeasured chart still renders once, and starting
  // narrow makes a wide chart visibly shed most of its x labels and put them
  // back a frame later.
  const [wide, setWide] = useState(true)
  const [plotWidth, setPlotWidth] = useState(0)

  useEffect(() => {
    const element = wrapperRef.current
    if (!element) return

    const observer = new ResizeObserver(([entry]) => {
      const width = entry?.contentRect.width ?? 0
      // A zero width means "not laid out yet", not "narrow" — a hidden tab, a
      // pane that has not been sized. Treating it as narrow would flip every
      // label off and back on when the element appears.
      if (width > 0) {
        setWide(width >= CHART_BREAKPOINT)
        setPlotWidth(width)
      }
    })

    observer.observe(element)
    return () => observer.disconnect()
  }, [])

  // A ref, not state: the row changes on every pointer move and nothing renders
  // from it — only the key handler reads it, at the moment of the key.
  const activeRow = useRef<Record<string, unknown> | undefined>(undefined)
  const reportActiveRow = useCallback((row: Record<string, unknown> | undefined) => {
    activeRow.current = row
  }, [])

  // The mark the arrow keys are on, when the container walks them; -1 is none yet.
  const walked = useRef(-1)

  const onPlotKeyDown = useCallback(
    (event: KeyboardEvent<HTMLDivElement>) => {
      if (keyboard !== 'axis' && walkMarks(event, keyboard, walked)) return
      if (!onRowActivate || (event.key !== 'Enter' && event.key !== ' ')) return
      const index = indexOfRow(data, activeRow.current, xKey)
      if (index < 0) return
      // Capture phase, so Recharts' own Enter — which only toggles the tooltip
      // off — never sees it, and Space does not scroll the page.
      event.preventDefault()
      event.stopPropagation()
      onRowActivate(index)
    },
    [keyboard, onRowActivate, data, xKey],
  )

  const onPlotFocus = useCallback(
    (event: FocusEvent<HTMLDivElement>) => {
      const plot =
        keyboard === 'tiles'
          ? event.target === event.currentTarget
          : keyboard === 'marks' && event.target instanceof SVGSVGElement
      if (plot && keyboard !== 'axis')
        enterMarks(event.currentTarget, event.target, keyboard, walked)
    },
    [keyboard],
  )

  const onPlotBlur = useCallback(
    (event: FocusEvent<HTMLDivElement>) => {
      if (keyboard !== 'axis') leaveMarks(event.currentTarget, keyboard, walked)
    },
    [keyboard],
  )

  const value = useMemo(
    () => ({
      series: resolved,
      visibleSeries,
      hidden,
      swatchLine,
      wide,
      plotWidth,
      toggleSeries: interactiveLegend ? toggleSeries : undefined,
      reportActiveRow: onRowActivate ? reportActiveRow : undefined,
    }),
    [
      resolved,
      visibleSeries,
      hidden,
      swatchLine,
      wide,
      plotWidth,
      interactiveLegend,
      toggleSeries,
      onRowActivate,
      reportActiveRow,
    ],
  )

  return (
    <ChartContext.Provider value={value}>
      <div ref={wrapperRef} className={cn('flex w-full min-w-0 flex-col gap-4', className)}>
        {header}

        <div style={{ height }} className="relative w-full min-w-0">
          <div
            role="img"
            aria-label={label}
            // Only a chart with no keyboard layer of its own is made a tab stop
            // here, and wears the ring itself; the others' `<svg>` already is
            // one, and is ringed from here because it carries no class of ours.
            tabIndex={keyboard === 'tiles' ? 0 : undefined}
            className={cn('h-full w-full', keyboard === 'tiles' ? focusRing : focusRingOnPlot)}
            onKeyDownCapture={onRowActivate || keyboard !== 'axis' ? onPlotKeyDown : undefined}
            onFocus={keyboard === 'tiles' || keyboard === 'marks' ? onPlotFocus : undefined}
            onBlur={keyboard !== 'axis' ? onPlotBlur : undefined}
          >
            {responsive ? (
              <ResponsiveContainer width="100%" height="100%">
                {children}
              </ResponsiveContainer>
            ) : (
              children
            )}
          </div>
          {overlay}
        </div>

        {/*
          The same numbers, reachable. Outside the `role="img"` element on
          purpose: inside it, nothing here would ever be announced.

          `sr-only` goes on a wrapper `div`, never on the `<table>` itself. The
          utility is `position: absolute; height: 1px; overflow: hidden`, and a
          table treats `height` as a minimum — so a table wearing it stays as
          tall as its rows, invisible but 800px of absolutely positioned box
          hanging below the chart. With nothing positioned between it and the
          document that box became *document* overflow: a full-height AppShell
          grew a page scrollbar, and the page scrolled when the pointer was over
          the nav. A div respects the 1px and clips the table inside it. Every
          chart that hands in its own `table` is wrapped here too, so none of
          them carries the class.
        */}
        <div className="sr-only">
          {table ?? (
            <table>
              <caption>{label}</caption>
              <thead>
                <tr>
                  <th scope="col">{xKey}</th>
                  {resolved.map((s) => (
                    <th key={s.key} scope="col">
                      {s.label}
                    </th>
                  ))}
                </tr>
              </thead>
              <tbody>
                {data.map((row, index) => (
                  <tr key={index}>
                    <ChartRowHeader
                      onActivate={onRowActivate ? () => onRowActivate(index) : undefined}
                    >
                      {formatX(row[xKey])}
                    </ChartRowHeader>
                    {resolved.map((s) => (
                      <td key={s.key}>{formatY(row[s.key])}</td>
                    ))}
                  </tr>
                ))}
              </tbody>
            </table>
          )}
        </div>
      </div>
    </ChartContext.Provider>
  )
}

ChartContainer.displayName = 'Chart.Container'
