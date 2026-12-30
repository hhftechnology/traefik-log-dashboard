// Measures how long the page takes to paint after an interaction: from the
// input event's own timestamp to the first animation frame after it, both on
// the page's performance clock, so Playwright's round trips are not counted.
//
//   await startLatencyProbe(page);
//   for (let i = 0; i < 20; i++) await page.getByRole('button', { name: 'Pause' }).click();
//   const { p95, n } = await readLatency(page);
//
// The probe lives until the page navigates; call startLatencyProbe again
// after a navigation.
import type { Page } from '@playwright/test';

export interface LatencySummary {
  /** Number of samples. */
  n: number;
  /** Nearest-rank percentiles and the maximum, in milliseconds. */
  p50: number;
  p95: number;
  max: number;
}

declare global {
  interface Window {
    __tldLatency?: number[];
  }
}

/** Nearest-rank percentile (p from 0 to 100) of a list of samples. */
export function percentile(samples: readonly number[], p: number): number {
  if (samples.length === 0) return Number.NaN;
  if (p < 0 || p > 100) throw new RangeError(`percentile ${p} is outside 0 to 100`);
  const sorted = [...samples].sort((a, b) => a - b);
  const rank = Math.max(1, Math.ceil((p / 100) * sorted.length));
  return sorted[rank - 1];
}

export function summarize(samples: readonly number[]): LatencySummary {
  return {
    n: samples.length,
    p50: percentile(samples, 50),
    p95: percentile(samples, 95),
    max: samples.length === 0 ? Number.NaN : Math.max(...samples),
  };
}

/**
 * Records, for every event of the given types, the time from the event to the
 * next frame. Two nested animation frames are used: the first callback runs
 * before the frame that shows the change, the second once it has been drawn.
 */
export async function startLatencyProbe(
  page: Page,
  eventTypes: readonly string[] = ['pointerdown', 'keydown'],
): Promise<void> {
  await page.evaluate((types) => {
    window.__tldLatency = [];
    for (const type of types) {
      window.addEventListener(
        type,
        (event) => {
          const start = event.timeStamp;
          requestAnimationFrame(() => {
            requestAnimationFrame(() => {
              window.__tldLatency?.push(performance.now() - start);
            });
          });
        },
        { capture: true },
      );
    }
  }, [...eventTypes]);
}

/** Waits for pending frames, then returns the samples so far as a summary. */
export async function readLatency(page: Page): Promise<LatencySummary & { samples: number[] }> {
  const samples = await page.evaluate(
    () =>
      new Promise<number[]>((resolve) => {
        requestAnimationFrame(() => requestAnimationFrame(() => resolve([...(window.__tldLatency ?? [])])));
      }),
  );
  return { ...summarize(samples), samples };
}

/** What the page shows once an interaction has taken effect. */
export type Expectation =
  /** The first element matching selector has this attribute value; null means the attribute is absent. */
  | { selector: string; attribute: string; value: string | null }
  /** The first element matching selector does (present) or does not contain this text. */
  | { selector: string; text: string; present: boolean };

declare global {
  interface Window {
    __tldResult?: { done: boolean; ms: number };
  }
}

/**
 * Times one interaction to the frame that shows its result (T18.5): from the
 * timeStamp of the next `eventType` event, through animation frames until
 * the expectation holds, then one more frame, so the change has been drawn.
 * Unlike startLatencyProbe it waits for the result itself, which may come
 * from a state update scheduled after the event (a map click, for example).
 *
 *   await armResultProbe(page, 'pointerdown', { selector: '[data-testid="geo-map"]', attribute: 'data-selected', value: 'US' });
 *   await page.mouse.click(x, y);
 *   const ms = await readResult(page);   // Infinity if it never showed
 */
export async function armResultProbe(page: Page, eventType: string, expectation: Expectation, timeoutMs = 5000): Promise<void> {
  await page.evaluate(
    ({ type, want, timeout }) => {
      const result = { done: false, ms: Number.NaN };
      window.__tldResult = result;
      const holds = (): boolean => {
        const el = document.querySelector(want.selector);
        if (!el) return false;
        if ('attribute' in want) return el.getAttribute(want.attribute) === want.value;
        return (el.textContent ?? '').includes(want.text) === want.present;
      };
      window.addEventListener(
        type,
        (event) => {
          const start = event.timeStamp;
          const check = () => {
            if (holds()) {
              requestAnimationFrame(() => {
                result.ms = performance.now() - start;
                result.done = true;
              });
            } else if (performance.now() - start > timeout) {
              result.ms = Number.POSITIVE_INFINITY;
              result.done = true;
            } else {
              requestAnimationFrame(check);
            }
          };
          requestAnimationFrame(check);
        },
        { capture: true, once: true },
      );
    },
    { type: eventType, want: expectation, timeout: timeoutMs },
  );
}

/** Waits for the armed probe and returns its time in ms (Infinity when the result never showed). */
export async function readResult(page: Page): Promise<number> {
  await page.waitForFunction(() => window.__tldResult?.done === true, undefined, { timeout: 30_000 });
  return page.evaluate(() => window.__tldResult!.ms);
}
