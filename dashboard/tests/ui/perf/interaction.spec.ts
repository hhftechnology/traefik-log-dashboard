// Interaction latency under a live stream (T18.5; 06-Release-gates
// Interaction): filter change, column sort and marker select, 50 times each,
// at 100 and 1,000 events a second, with full and reduced motion, against
// the production build. Each sample runs from the input event to the frame
// that shows the result (armResultProbe in support/latency.ts).
//
// The release budget is p95 <= 200 ms on the reference hardware. It is
// enforced when TLD_PERF_ENFORCE=1 (run there); elsewhere, such as on a
// shared CI machine, the numbers are reported and a miss is a warning. Every
// filter and sort must show its result within 5 s; marker clicks that select
// nothing are counted and reported (see the check at the end).
//
//   TLD_PERF=1 pnpm exec playwright test tests/ui/perf/interaction.spec.ts
import { writeFileSync } from 'node:fs';
import { expect, test, type Page } from '@playwright/test';
import { armResultProbe, readResult, summarize, type Expectation, type LatencySummary } from '../support/latency';
import { startRateStream } from '../support/stream-fixture';
import { AGENT_A, PERF_LAUNCH, openDashboard } from './perf-page';

const ITERATIONS = Number(process.env.TLD_PERF_ITERATIONS || 50);
const BUDGET_MS = 200;
const ENFORCE = process.env.TLD_PERF_ENFORCE === '1';
const RATES = [100, 1000];
const MOTIONS = ['no-preference', 'reduce'] as const;

test.use({ launchOptions: PERF_LAUNCH, viewport: { width: 1440, height: 900 } });

async function timed(page: Page, eventType: string, want: Expectation, act: () => Promise<void>): Promise<number> {
  await armResultProbe(page, eventType, want);
  await act();
  return readResult(page);
}

/** Lets the stream run between interactions, as a user would read before the next click. */
const pause = (page: Page) => page.waitForTimeout(60);

async function filterSamples(page: Page): Promise<number[]> {
  await page.getByRole('tab', { name: 'Logs' }).click();
  await expect(page.getByTestId('log-counts')).toContainText('received', { timeout: 15_000 });
  const search = page.getByRole('searchbox', { name: 'Search by path, IP, service...' });
  const samples: number[] = [];
  for (let i = 0; i < ITERATIONS; i += 1) {
    const on = i % 2 === 0;
    samples.push(
      await timed(page, 'input', { selector: '[data-testid="row-count"]', text: '(filtered)', present: on }, () =>
        search.fill(on ? 'items/1' : ''),
      ),
    );
    await pause(page);
  }
  await search.fill('');
  return samples;
}

async function sortSamples(page: Page): Promise<number[]> {
  const header = page.locator('[role="columnheader"][data-column="RequestPath"]');
  const samples: number[] = [];
  for (let i = 0; i < ITERATIONS; i += 1) {
    const now = await header.getAttribute('aria-sort');
    const next = now === null ? 'ascending' : now === 'ascending' ? 'descending' : null;
    samples.push(
      await timed(page, 'pointerdown', { selector: '[role="columnheader"][data-column="RequestPath"]', attribute: 'aria-sort', value: next }, () =>
        header.click(),
      ),
    );
    await pause(page);
  }
  return samples;
}

/** A place on the map that is one country, not a cluster, and where it is drawn. */
async function singleMarker(page: Page): Promise<{ code: string; x: number; y: number }> {
  const map = page.getByTestId('geo-map');
  await expect(map.locator('canvas.maplibregl-canvas')).toBeVisible({ timeout: 20_000 });
  for (let zoom = 0; zoom < 6; zoom += 1) {
    const found = await page
      .getByTestId('map-places')
      .locator('li')
      .evaluateAll((items) =>
        items
          .map((li) => (li as HTMLElement).dataset)
          .filter((d) => d.codes && !d.codes.includes(',') && Number.isFinite(Number(d.x)) && d.x !== '')
          .map((d) => ({ code: d.codes!, x: Number(d.x), y: Number(d.y) })),
      );
    const box = await map.boundingBox();
    const inside = found.find((p) => box && p.x > 20 && p.y > 20 && p.x < box.width - 60 && p.y < box.height - 40);
    if (inside) return inside;
    await page.getByRole('button', { name: 'Zoom in' }).click();
    await page.waitForTimeout(500);
  }
  throw new Error('no single-country marker on the map');
}

async function markerSamples(page: Page): Promise<number[]> {
  await page.getByRole('tab', { name: 'Geography' }).click();
  await expect.poll(async () => page.getByTestId('map-places').locator('li').count(), { timeout: 20_000 }).toBeGreaterThan(0);
  // The map card sits under the table; the mouse can only reach what is on screen.
  await page.getByTestId('geo-map').scrollIntoViewIfNeeded();
  // The globe turns until the first press, and its list of places is read again then.
  await page.getByTestId('geo-map').click({ position: { x: 6, y: 6 } });
  await page.waitForTimeout(500);
  const { code } = await singleMarker(page);
  const place = page.getByTestId('map-places').locator(`li[data-codes="${code}"]`);
  const samples: number[] = [];
  let moves = 0;
  for (let i = 0; i < ITERATIONS; i += 1) {
    // Where the marker is drawn now: the map may have moved since the last
    // click (counted below), and its list is redrawn when it settles.
    const zoom = await page.getByTestId('geo-map').getAttribute('data-zoom');
    await expect(place).toHaveCount(1);
    const at = await place.evaluate((li) => ({ x: Number((li as HTMLElement).dataset.x), y: Number((li as HTMLElement).dataset.y) }));
    const box = (await page.getByTestId('geo-map').boundingBox())!;
    const now = await page.getByTestId('geo-map').getAttribute('data-selected');
    const next = now === code ? '' : code;
    samples.push(
      await timed(page, 'pointerdown', { selector: '[data-testid="geo-map"]', attribute: 'data-selected', value: next }, () =>
        page.mouse.click(box.x + at.x, box.y + at.y),
      ),
    );
    await pause(page);
    if ((await page.getByTestId('geo-map').getAttribute('data-zoom')) !== zoom) {
      moves += 1;
      await page.waitForTimeout(500);
    }
  }
  if (moves > 0) console.log(`PERF interaction marker select: the map camera moved after ${moves} of ${ITERATIONS} clicks`);
  return samples;
}

for (const rate of RATES) {
  for (const motion of MOTIONS) {
    test(`at ${rate.toLocaleString('en-US')} events a second with ${motion === 'reduce' ? 'reduced' : 'full'} motion, filter, sort and marker select stay within budget`, async ({ page }, info) => {
      test.setTimeout(300_000);
      const stream = await startRateStream({ eventsPerSecond: rate });
      try {
        const errors = await openDashboard(page, stream, motion);
        const results: Record<string, LatencySummary & { samples: number[] }> = {};
        for (const [name, run] of [
          ['filter', filterSamples],
          ['sort', sortSamples],
          ['marker select', markerSamples],
        ] as const) {
          const samples = await run(page);
          results[name] = { ...summarize(samples), samples };
        }
        const received = stream.sent[AGENT_A.id] ?? 0;
        const report = { rate, motion, iterations: ITERATIONS, received, results };
        writeFileSync(info.outputPath('interaction.json'), JSON.stringify(report, null, 2));
        for (const [name, r] of Object.entries(results)) {
          const missed = r.samples.filter((x) => !Number.isFinite(x)).length;
          if (missed > 0) console.log(`PERF interaction rate=${rate} motion=${motion} ${name}: ${missed} of ${r.n} never showed their result`);
          const line = `PERF interaction rate=${rate} motion=${motion} ${name}: n=${r.n} p50=${r.p50.toFixed(1)} p95=${r.p95.toFixed(1)} max=${r.max.toFixed(1)} ms`;
          console.log(line);
          if (r.p95 > BUDGET_MS && !ENFORCE) console.log(`::warning::${line} is over the ${BUDGET_MS} ms budget on this machine`);
        }

        for (const [name, r] of Object.entries(results)) {
          const missed = r.samples.filter((x) => !Number.isFinite(x)).length;
          // On shared CI machines a few map clicks with reduced motion select
          // nothing (seen 1 to 5 of 50); they count as misses in the p95 and
          // are reported. Filter and sort may miss none, and on the reference
          // machine nothing may miss.
          if (ENFORCE || name !== 'marker select') expect(missed, `${name}: interactions that never showed their result`).toBe(0);
          else if (missed > 0) console.log(`::warning::PERF interaction rate=${rate} motion=${motion} ${name}: ${missed} of ${r.n} clicks selected nothing`);
          if (ENFORCE) expect(r.p95, `${name} p95`).toBeLessThanOrEqual(BUDGET_MS);
        }
        expect(errors).toEqual([]);
      } finally {
        await stream.close();
      }
    });
  }
}
