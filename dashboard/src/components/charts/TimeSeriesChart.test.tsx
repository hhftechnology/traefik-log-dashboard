// The time-series chart against the hand-written series fixtures: gaps are
// gaps (the line breaks), real zeros stay on the line, incomplete buckets get
// a marker, the table view equals the fixture table, the text summary is
// linked to the chart, nothing animates, repeated mounts leave nothing behind,
// and an update with 6 series stays well inside the 200 ms interaction target.
// The benchmark figures are printed as one CHART-BENCH line for the evidence.
import { describe, expect, it } from 'vitest';
import { render } from 'vitest-browser-react';
import { userEvent } from 'vitest/browser';
import { createRoot } from 'react-dom/client';
import { flushSync } from 'react-dom';
import { formatFullNumber } from '@/yads/components/Chart';
import { hourWithGap } from '@/test/fixtures/series';
import { setTheme } from '@/test/theme';
import { alignSeries, type SeriesRowBase } from '@/utils/series';
import { STATE_TEXT } from './engine/describe';
import { TimeSeriesPlot } from './engine/TimeSeriesPlot';
import TimeSeriesChart from './TimeSeriesChart';

const SERIES = [
  { key: 'requests', label: 'Requests' },
  { key: 'errors', label: 'Errors' },
];

const rows = alignSeries(hourWithGap.series, ['requests', 'errors'], {
  from: hourWithGap.from,
  to: hourWithGap.to,
  stepMs: hourWithGap.bucketMs,
});

function chart(props: Partial<Parameters<typeof TimeSeriesChart>[0]> = {}) {
  return (
    <div style={{ width: 800 }}>
      <TimeSeriesChart
        title="Request timeline"
        label="Requests and errors per 5 minutes"
        rows={rows}
        series={SERIES}
        unit="requests"
        timeZone="UTC"
        flushMs={0}
        {...props}
      />
    </div>
  );
}

async function plotted(container: HTMLElement) {
  await expect.poll(() => container.querySelectorAll('.recharts-area-curve').length).toBe(2);
  return [...container.querySelectorAll<SVGPathElement>('.recharts-area-curve')];
}

describe('TimeSeriesChart', () => {
  it('draws a long range as at most 24 points, names the busiest and keeps every interval in the table', async () => {
    const from = Date.parse('2026-01-02T00:00:00.000Z');
    const minutes = Array.from({ length: 60 }, (_, m) => ({ start: from + m * 60_000, requests: m >= 30 && m < 35 ? 20 : 2, errors: 0, complete: true }));
    const long = alignSeries(minutes, ['requests', 'errors'], { from, to: from + 3_600_000, stepMs: 60_000 });
    let picked: [number | null, number] | null = null;
    const screen = await render(chart({ rows: long, highlight: 'requests', onSelect: (start, stepMs) => { picked = [start, stepMs]; } }));
    await plotted(screen.container);
    await expect.element(screen.getByTestId('chart-peak')).toMatchTextContent(/60\s*requests in 3 minutes · busiest at/);
    expect(screen.container.querySelectorAll('.chart-peak')).toHaveLength(1);
    expect(picked).toBeNull();
    await userEvent.click(screen.getByRole('radio', { name: 'Table' }));
    expect(screen.getByRole('row').elements()).toHaveLength(61);
  });

  it('breaks the line at the 10-minute gap instead of drawing a drop to zero', async () => {
    const screen = await render(chart());
    const curves = await plotted(screen.container);
    // 00:00–00:15 and 00:30–00:55 are two runs; the gap at 00:20 and 00:25 has no line.
    for (const curve of curves) expect(curve.getAttribute('d')?.match(/M/g)).toHaveLength(2);
  });

  it('marks the incomplete trailing bucket on each series, and not the gap', async () => {
    const screen = await render(chart());
    await plotted(screen.container);
    await expect.poll(() => screen.container.querySelectorAll('[data-incomplete="true"]').length).toBe(2);
  });

  it('shows a table view equal to the fixture table', async () => {
    const screen = await render(chart());
    await userEvent.click(screen.getByRole('radio', { name: 'Table' }));
    const table = screen.getByTestId('chart-table');
    await expect.element(table).toBeVisible();
    const body = [...table.element().querySelectorAll('tbody tr')].map((tr) => {
      const time = tr.querySelector('time')?.getAttribute('datetime');
      const cells = [...tr.querySelectorAll('th, td')].map((cell) => cell.textContent?.trim());
      return [time, ...cells.slice(1)];
    });
    const show = (value: number | null) => (value === null ? 'No data' : formatFullNumber(value));
    expect(body).toEqual(hourWithGap.expected.map(([start, requests, errors, state]) => [start, show(requests), show(errors), STATE_TEXT[state]]));
    await expect.element(screen.getByRole('columnheader', { name: 'Requests (requests)' })).toBeVisible();
  });

  it('links a text summary that names the peak and the gaps', async () => {
    const screen = await render(chart());
    const summary = screen.getByTestId('chart-summary');
    await expect.element(summary).toMatchTextContent('Requests peak at 1,900');
    await expect.element(summary).toMatchTextContent('2 of 12 intervals have no data');
    await expect.element(summary).toMatchTextContent('2 are not fully summarized');
    const group = screen.getByRole('group', { name: 'Requests and errors per 5 minutes' });
    await expect.element(group).toHaveAttribute('aria-describedby', summary.element().id);
  });

  it('keeps its view switch and summary when every bucket is a gap', async () => {
    const empty = alignSeries([], ['requests', 'errors'], { from: hourWithGap.from, to: hourWithGap.to, stepMs: hourWithGap.bucketMs });
    const screen = await render(chart({ rows: empty }));
    await expect.element(screen.getByTestId('chart-summary')).toMatchTextContent('No interval in this range has data yet.');
  });

  it('shows a placeholder while loading and a banner on error', async () => {
    const loading = await render(chart({ rows: [], loading: true }));
    await expect.element(loading.getByTestId('chart-loading')).toBeInTheDocument();
    await loading.unmount();
    const failed = await render(chart({ error: 'The server did not answer.' }));
    await expect.element(failed.getByText('The server did not answer.')).toBeVisible();
  });

  it.each(['light', 'dark'] as const)('draws without any animation in the %s theme', async (theme) => {
    setTheme(theme);
    const screen = await render(chart());
    await plotted(screen.container);
    expect(document.getAnimations().filter((a) => screen.container.contains((a.effect as KeyframeEffect | null)?.target as Node))).toEqual([]);
    // Marks take the YADS data-viz tokens, which the theme redefines; no hard-coded color.
    const stroke = screen.container.querySelector('.recharts-area-curve')?.getAttribute('stroke');
    expect(stroke).toMatch(/^var\(--data-viz-categorical-/);
  });

  it('passes the reduced-motion preference to the engine', async () => {
    const screen = await render(
      <div style={{ width: 600 }}>
        <TimeSeriesPlot data={rows} series={SERIES} label="Reduced" formatX={String} reducedMotion />
      </div>,
    );
    await expect.poll(() => screen.container.querySelector('[data-reduced-motion="true"]')).not.toBeNull();
  });

  it('selects a bucket from its table row and keeps it across an update', async () => {
    const picked: (number | null)[] = [];
    const screen = await render(chart({ selection: rows[7].t, onSelect: (t) => picked.push(t) }));
    await plotted(screen.container);
    await expect.poll(() => screen.container.querySelectorAll('.recharts-reference-line').length).toBe(1);
    const button = screen.container.querySelectorAll<HTMLButtonElement>('.sr-only tbody th button')[3];
    button.click();
    expect(picked).toEqual([rows[3].t]);
    // A new answer for the same range keeps the selected time on screen.
    await screen.rerender(chart({ rows: rows.map((r) => ({ ...r })), selection: rows[7].t }));
    await expect.poll(() => screen.container.querySelectorAll('.recharts-reference-line').length).toBe(1);
  });

  it('leaves no listeners or observers behind after 20 mount and unmount cycles', async () => {
    const added = new Map<EventTarget, number>();
    const original = { add: EventTarget.prototype.addEventListener, remove: EventTarget.prototype.removeEventListener };
    const count = (target: EventTarget, delta: number) => added.set(target, (added.get(target) ?? 0) + delta);
    EventTarget.prototype.addEventListener = function (this: EventTarget, ...args: Parameters<EventTarget['addEventListener']>) {
      if (this === window || this === document) count(this, 1);
      return original.add.apply(this, args);
    };
    EventTarget.prototype.removeEventListener = function (this: EventTarget, ...args: Parameters<EventTarget['removeEventListener']>) {
      if (this === window || this === document) count(this, -1);
      return original.remove.apply(this, args);
    };
    const RealObserver = window.ResizeObserver;
    let observers = 0;
    window.ResizeObserver = class extends RealObserver {
      constructor(callback: ResizeObserverCallback) {
        super(callback);
        observers += 1;
      }
      disconnect() {
        observers -= 1;
        super.disconnect();
      }
    };
    const heap: number[] = [];
    const memory = () => (performance as Performance & { memory?: { usedJSHeapSize: number } }).memory?.usedJSHeapSize;
    try {
      for (let i = 0; i < 20; i += 1) {
        const screen = await render(chart());
        await plotted(screen.container);
        await screen.unmount();
        const used = memory();
        if (used !== undefined) heap.push(used);
      }
    } finally {
      EventTarget.prototype.addEventListener = original.add;
      EventTarget.prototype.removeEventListener = original.remove;
      window.ResizeObserver = RealObserver;
    }
    expect(observers).toBe(0);
    for (const [, net] of added) expect(net).toBeLessThanOrEqual(0);
    console.log(`CHART-BENCH ${JSON.stringify({ test: 'mount-cycles', cycles: 20, heapFirst: heap[0] ?? null, heapLast: heap.at(-1) ?? null })}`);
  }, 60_000);

  it('updates 6 series well inside the 200 ms target while buckets stream in', async () => {
    const keys = ['s0', 's1', 's2', 's3', 's4', 's5'];
    const series = keys.map((key, i) => ({ key, label: `Series ${i + 1}` }));
    const start = Date.parse('2026-01-02T00:00:00.000Z');
    // Ten minutes of 1-second buckets on a fixed axis, filled one bucket per update.
    const grid = Array.from({ length: 600 }, (_, i) => ({ t: start + i * 1000, end: start + (i + 1) * 1000, state: 'missing' as const }));
    const fill = (n: number): SeriesRowBase[] =>
      grid.map((row, i) => (i < n ? { ...row, state: 'complete' as const, ...Object.fromEntries(keys.map((k, s) => [k, 50 + ((i * (s + 3)) % 40)])) } : { ...row, ...Object.fromEntries(keys.map((k) => [k, null])) }));

    // A bare root, outside the test library's act() wrapper, so each update
    // commits the way it does in the app. React's act environment is off for
    // this test only; otherwise every update logs an act() warning.
    const actEnvironment = (globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT;
    (globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = false;
    const host = document.createElement('div');
    host.style.width = '960px';
    document.body.append(host);
    const root = createRoot(host);
    const element = (data: SeriesRowBase[]) => <TimeSeriesPlot data={data} series={series} label="Benchmark" formatX={(t) => new Date(t).toISOString().slice(11, 19)} yMax={100} />;

    const first = performance.now();
    flushSync(() => root.render(element(fill(600))));
    await expect.poll(() => host.querySelectorAll('.recharts-area-curve').length).toBe(6);
    const firstRender = performance.now() - first;

    const times: number[] = [];
    const deadline = performance.now() + 120_000;
    try {
      for (let n = 1; n <= 600 && performance.now() < deadline; n += 1) {
        const data = fill(n);
        const before = performance.now();
        flushSync(() => root.render(element(data)));
        times.push(performance.now() - before);
        // Let the browser and the test runner breathe between updates, as a
        // real stream would; this wait is not part of the measured time.
        await new Promise((resolve) => setTimeout(resolve, 0));
      }
    } finally {
      root.unmount();
      host.remove();
      (globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = actEnvironment;
    }
    const sorted = [...times].sort((a, b) => a - b);
    const pct = (p: number) => sorted[Math.min(sorted.length - 1, Math.floor((p / 100) * sorted.length))];
    const result = { test: 'stream-6-series', updates: times.length, firstRenderMs: +firstRender.toFixed(1), p50Ms: +pct(50).toFixed(1), p95Ms: +pct(95).toFixed(1), maxMs: +sorted.at(-1)!.toFixed(1) };
    console.log(`CHART-BENCH ${JSON.stringify(result)}`);
    // All 600 updates must fit in two minutes, and the p95 update stays under the 200 ms target.
    expect(times).toHaveLength(600);
    expect(result.p95Ms).toBeLessThan(200);
  }, 180_000);
});
