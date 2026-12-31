// The location table with 5,000 rows, with flags and with country outlines
// (T18.4): every row keeps its text, each country row draws one outline,
// private and unknown rows none, the sprite is in the page once and
// scrolling makes no request. Render time and scroll frame times are printed
// as one "T18.4 measure 5000" line for the packet's evidence; they are
// recorded, not asserted, because the budget is the owner's to accept.
import { describe, expect, it } from 'vitest';
import { render } from 'vitest-browser-react';
import manifest from '@/assets/country-outlines.manifest.json';
import { loadFlags } from '@/components/geo/flags';
import { loadOutlineSprite } from '@/components/geo/outline-sprite';
import type { LocationRow } from '@/utils/geography';
import { ConfigContext, toDashboardConfig } from '@/utils/contexts/ConfigContext';
import { getRuntimeConfig } from '@/utils/config/runtime-config';
import LocationTable from './LocationTable';

const ROWS = 5000;
const config = toDashboardConfig(getRuntimeConfig());

function rows(): LocationRow[] {
  const out: LocationRow[] = [];
  for (let i = 0; i < ROWS - 2; i += 1) {
    const code = manifest.codes[i % manifest.codes.length];
    out.push({ key: `r${i}`, kind: 'country', name: `Country ${i} ${code}`, code, requests: ROWS - i });
  }
  out.push({ key: 'private', kind: 'private', name: 'Private network', code: null, requests: 10 });
  out.push({ key: 'unknown', kind: 'unknown', name: 'Unknown location', code: null, requests: 5 });
  return out;
}

async function scroll(box: HTMLElement) {
  const frame = () => new Promise<number>((resolve) => requestAnimationFrame(resolve));
  const steps = 100;
  const range = box.scrollHeight - box.clientHeight;
  const deltas: number[] = [];
  let last = await frame();
  for (let i = 1; i <= steps; i += 1) {
    box.scrollTop = (range * i) / steps;
    // Force style and layout for the new position, as a paint would.
    box.getBoundingClientRect();
    const now = await frame();
    deltas.push(now - last);
    last = now;
  }
  deltas.sort((a, b) => a - b);
  return { p95FrameMs: Math.round(deltas[Math.floor(0.95 * (steps - 1))] * 10) / 10, maxFrameMs: Math.round(deltas[steps - 1] * 10) / 10 };
}

async function run(outlines: boolean) {
  const data = rows();
  const total = data.reduce((sum, row) => sum + (row.requests ?? 0), 0);
  const start = performance.now();
  const screen = await render(
    <ConfigContext.Provider value={{ config: { ...config, countryOutlines: outlines }, loading: false, error: null }}>
      <LocationTable rows={data} total={total} />
    </ConfigContext.Provider>,
  );
  const table = screen.getByRole('table', { name: 'Requests by location' });
  await expect.element(table).toBeVisible();
  await (outlines ? loadOutlineSprite() : loadFlags());
  const renderMs = Math.round(performance.now() - start);
  const box = screen.container.querySelector<HTMLElement>('[data-testid="location-table"] div.overflow-auto')!;
  const resourcesBefore = performance.getEntriesByType('resource').length;
  const timing = await scroll(box);
  const newResources = performance.getEntriesByType('resource').length - resourcesBefore;
  const bodyRows = [...screen.container.querySelectorAll('tbody tr')];
  const result = {
    rows: bodyRows.length,
    outlines: screen.container.querySelectorAll('tbody use').length,
    flags: screen.container.querySelectorAll('tbody img').length,
    rowsWithText: bodyRows.filter((row) => (row.querySelector('td')?.textContent ?? '').trim().length > 0).length,
    newResources,
    renderMs,
    ...timing,
  };
  await screen.unmount();
  return result;
}

describe('LocationTable with 5,000 rows', () => {
  it('keeps every row text, draws one outline per country row and makes no request while scrolling', async () => {
    const without = await run(false);
    const withOutlines = await run(true);
    console.log(`T18.4 measure 5000 ${JSON.stringify({ without, with: withOutlines })}`);

    for (const result of [without, withOutlines]) {
      expect(result.rows).toBe(ROWS);
      expect(result.rowsWithText).toBe(ROWS);
      expect(result.newResources).toBe(0);
    }
    expect(without.outlines).toBe(0);
    expect(without.flags).toBeGreaterThan(ROWS * 0.9);
    expect(withOutlines.flags).toBe(0);
    expect(withOutlines.outlines).toBe(ROWS - 2);
    expect(document.querySelectorAll('[data-country-outlines]')).toHaveLength(1);
  }, 120_000);
});
