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
