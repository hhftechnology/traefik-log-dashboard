// Soak under a live stream (T18.5; 06-Release-gates Stability, 03-Design
// Motion): the stream runs at TLD_SOAK_RATE events a second (100) for
// TLD_SOAK_MINUTES (10) while the test opens the next tab every 10 s and
// switches between two agents every minute. Every 10 s it records, after a
// forced garbage collection, the JavaScript heap, the DOM's node and event
// listener counts (Chrome's Memory.getDOMCounters), the open stream
// connections at the fake server, and the long tasks and dropped frames so
// far. It checks that:
//   - at most one stream is open, the one for the agent on screen, and no
//     agent ever has two at once,
//   - the heap after GC does not keep rising (the last third of the samples
//     against the first third, after the first minute),
//   - the listener count back on Overview with the first agent returns to
//     what it was on Overview in the second and third minutes (within 5% or
//     20 listeners).
//
//   TLD_PERF=1 TLD_SOAK_MINUTES=10 pnpm exec playwright test tests/ui/perf/soak.spec.ts
import { writeFileSync } from 'node:fs';
import { expect, test, type CDPSession, type Page } from '@playwright/test';
import { startRateStream, type RateStream } from '../support/stream-fixture';
import { AGENT_A, AGENT_B, PERF_LAUNCH, chooseAgent, counters, openDashboard } from './perf-page';

const MINUTES = Number(process.env.TLD_SOAK_MINUTES || 10);
const RATE = Number(process.env.TLD_SOAK_RATE || 100);
const STEP_MS = 10_000;
const TABS = ['Overview', 'Traffic', 'Clients', 'Geography', 'System', 'Logs'];
const AGENTS = [AGENT_A, AGENT_B];

test.use({ launchOptions: PERF_LAUNCH, viewport: { width: 1440, height: 900 } });

interface Sample {
  step: number;
  atS: number;
  tab: string;
  agent: string;
  heapMB: number;
  nodes: number;
  listeners: number;
  openStreams: Record<string, number>;
  longTasks: number;
  longTaskMs: number;
  droppedFrames: number;
  frames: number;
}

async function sample(page: Page, cdp: CDPSession, stream: RateStream, step: number, startedAt: number, tab: string, agent: string): Promise<Sample> {
  await cdp.send('HeapProfiler.collectGarbage');
  const { metrics } = await cdp.send('Performance.getMetrics');
  const heap = metrics.find((m) => m.name === 'JSHeapUsedSize')?.value ?? Number.NaN;
  const dom = (await cdp.send('Memory.getDOMCounters')) as { nodes: number; jsEventListeners: number };
  const c = await counters(page);
  return {
    step,
    atS: Math.round((Date.now() - startedAt) / 1000),
    tab,
    agent,
    heapMB: heap / 1024 / 1024,
    nodes: dom.nodes,
    listeners: dom.jsEventListeners,
    openStreams: { ...stream.open },
    longTasks: c.longTasks,
    longTaskMs: Math.round(c.longTaskMs),
    droppedFrames: c.droppedFrames,
    frames: c.frames,
  };
}

const median = (xs: number[]) => {
  const s = [...xs].sort((a, b) => a - b);
  return s.length === 0 ? Number.NaN : s[Math.floor((s.length - 1) / 2)];
};

/** Least-squares slope of y over x. */
function slope(points: { x: number; y: number }[]): number {
  const n = points.length;
  if (n < 2) return 0;
  const mx = points.reduce((s, p) => s + p.x, 0) / n;
  const my = points.reduce((s, p) => s + p.y, 0) / n;
  const num = points.reduce((s, p) => s + (p.x - mx) * (p.y - my), 0);
  const den = points.reduce((s, p) => s + (p.x - mx) ** 2, 0);
  return den === 0 ? 0 : num / den;
}

test(`a ${MINUTES}-minute stream with tab and agent switches keeps streams, heap and listeners bounded`, async ({ page }, info) => {
  test.setTimeout(MINUTES * 60_000 + 180_000);
  const stream = await startRateStream({ eventsPerSecond: RATE });
  try {
    const errors = await openDashboard(page, stream, 'no-preference');
    const cdp = await page.context().newCDPSession(page);
    await cdp.send('Performance.enable');
    await expect(page.getByRole('tab', { name: 'Overview' })).toBeVisible();

    const steps = MINUTES * 6;
    const startedAt = Date.now();
    const samples: Sample[] = [];
    for (let step = 0; step < steps; step += 1) {
      const wait = startedAt + (step + 1) * STEP_MS - Date.now();
      if (wait > 0) await page.waitForTimeout(wait);
      const tab = TABS[step % TABS.length];
      const agent = AGENTS[Math.floor(step / TABS.length) % AGENTS.length];
      samples.push(await sample(page, cdp, stream, step, startedAt, tab, agent.id));

      if (step + 1 === steps) break;
      if ((step + 1) % TABS.length === 0) await chooseAgent(page, AGENTS[Math.floor((step + 1) / TABS.length) % AGENTS.length].name);
      await page.getByRole('tab', { name: TABS[(step + 1) % TABS.length] }).click();
    }

    // Back to where the baseline was taken: the first agent on Overview.
    await chooseAgent(page, AGENT_A.name);
    await page.getByRole('tab', { name: 'Overview' }).click();
    await page.waitForTimeout(3_000);
    let final = await sample(page, cdp, stream, steps, startedAt, 'Overview', AGENT_A.id);

    // The listener count on Overview varies a little with what the live
    // feed shows, so the baseline is the highest Overview count in the
    // second and third minutes (one per agent), or the very first sample in
    // a shorter run. A leak keeps adding listeners on every visit and goes
    // past it.
    const early = samples.filter((s) => s.step === 6 || s.step === 12);
    const baseline = early.length > 0 ? early.reduce((a, b) => (b.listeners > a.listeners ? b : a)) : samples[0];
    const listenerLimit = Math.max(baseline.listeners * 1.05, baseline.listeners + 20);
    // React keeps the tab it removed last (about 400 nodes and 55 listeners)
    // until a later render lets go of it, so a count can be that much higher
    // for some seconds while the document stays the same. Look again before
    // calling it a leak: what leaked never goes away.
    for (let look = 0; look < 15 && final.listeners > listenerLimit; look += 1) {
      await page.waitForTimeout(1_000);
      final = await sample(page, cdp, stream, steps, startedAt, 'Overview', AGENT_A.id);
    }
    samples.push(final);

    const warm = samples.filter((s) => s.step >= 6 && s.step < steps);
    const third = Math.max(1, Math.floor(warm.length / 3));
    const heapFirst = median(warm.slice(0, third).map((s) => s.heapMB));
    const heapLast = median(warm.slice(-third).map((s) => s.heapMB));
    const heapSlope = slope(warm.map((s) => ({ x: s.atS / 60, y: s.heapMB })));
    const summary = {
      minutes: MINUTES,
      rate: RATE,
      samples: samples.length,
      sent: { ...stream.sent },
      connections: { ...stream.connections },
      maxOpen: { ...stream.maxOpen },
      heapMB: { first: heapFirst, last: heapLast, min: Math.min(...warm.map((s) => s.heapMB)), max: Math.max(...warm.map((s) => s.heapMB)), slopePerMinute: heapSlope },
      listeners: { baseline: baseline.listeners, end: final.listeners, max: Math.max(...samples.map((s) => s.listeners)) },
      nodes: { baseline: baseline.nodes, end: final.nodes, max: Math.max(...samples.map((s) => s.nodes)) },
      longTasks: final.longTasks,
      longTaskMs: final.longTaskMs,
      droppedFrames: final.droppedFrames,
      frames: final.frames,
    };
    writeFileSync(info.outputPath('soak.json'), JSON.stringify({ summary, samples }, null, 2));
    console.log(`PERF soak ${JSON.stringify(summary)}`);
    for (const s of samples.filter((x) => x.step % TABS.length === 0 || x.step === steps)) {
      console.log(
        `PERF soak t=${s.atS}s agent=${s.agent} tab=${s.tab} heap=${s.heapMB.toFixed(1)}MB nodes=${s.nodes} listeners=${s.listeners} open=${JSON.stringify(s.openStreams)} longTasks=${s.longTasks} dropped=${s.droppedFrames}/${s.frames}`,
      );
    }

    // Streams: only the agent on screen, never two for one agent.
    for (const s of samples) {
      const open = Object.entries(s.openStreams).filter(([, n]) => n > 0);
      expect(open.length, `t=${s.atS}s open streams ${JSON.stringify(s.openStreams)}`).toBeLessThanOrEqual(1);
      if (open.length === 1) expect(open[0][0], `t=${s.atS}s`).toBe(s.agent);
    }
    for (const n of Object.values(stream.maxOpen)) expect(n).toBeLessThanOrEqual(1);
    expect(stream.sent[AGENT_B.id] ?? 0, 'the second agent streamed too').toBeGreaterThan(0);

    // No upward heap trend after GC.
    expect(heapLast, `heap after GC, first third ${heapFirst.toFixed(1)} MB, last third ${heapLast.toFixed(1)} MB`).toBeLessThanOrEqual(heapFirst * 1.2 + 2);
    // Listeners back to the baseline.
    expect(final.listeners, `listeners baseline ${baseline.listeners}`).toBeLessThanOrEqual(listenerLimit);
    expect(errors).toEqual([]);
  } finally {
    await stream.close();
  }
});
