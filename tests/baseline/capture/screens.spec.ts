import { test, type Page } from '@playwright/test';
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const here = path.dirname(fileURLToPath(import.meta.url));
const outDir = process.env.SCREENS_DIR ?? path.join(here, '..', 'out', 'screens');
const instances: Record<string, string> = {
  main: `http://127.0.0.1:${process.env.DASH_PORT}`,
  'no-agents': `http://127.0.0.1:${process.env.DASH_EMPTY_PORT}`,
};
// Five minutes after the last fixture line (12:49:55 UTC), so the logs read as recent.
const clockStart = new Date(process.env.BASELINE_NOW ?? '2026-01-15T12:55:00Z');
const widths = [390, 1280, 1920];
const themes = ['light', 'dark'] as const;

interface Row { id: string; route: string; tab: string; state: string; instance: string; agent: string }

const rows: Row[] = fs.readFileSync(path.join(here, 'manifest.tsv'), 'utf8')
  .split('\n')
  .filter((line) => line.trim() && !line.startsWith('#'))
  .map((line) => {
    const [id, route, tab, state, instance, agent] = line.split('\t');
    return { id, route, tab, state, instance, agent };
  });

async function openTab(page: Page, tab: string): Promise<void> {
  if (tab === '-') return;
  const [main, sub] = tab.split('/');
  if (['agents', 'health', 'bulk'].includes(main)) {
    const label = { agents: /^Agents/, health: /^Health/, bulk: /^Bulk Operations/ }[main]!;
    await page.getByRole('button', { name: label }).first().click();
  } else {
    await page.locator(`[role="tab"][id$="-trigger-${main}"]`).first().click();
  }
  if (sub) {
    await page.locator(`[role="tab"][id$="-trigger-${sub}"]`).first().click();
  }
}

fs.mkdirSync(outDir, { recursive: true });

for (const row of rows) {
  for (const theme of themes) {
    test(`${row.id} ${theme}`, async ({ browser }) => {
      for (const width of widths) {
        const context = await browser.newContext({
          viewport: { width, height: 900 },
          colorScheme: theme,
          reducedMotion: 'reduce',
          locale: 'en-US',
          timezoneId: 'UTC',
        });
        await context.route('**/*', (route) => {
          const host = new URL(route.request().url()).hostname;
          return host === '127.0.0.1' ? route.continue() : route.abort();
        });
        if (row.agent !== '-') {
          await context.addInitScript((id) => sessionStorage.setItem('tld-selected-agent-session', id), row.agent);
        }
        const page = await context.newPage();
        await page.clock.install({ time: clockStart });
        await page.goto(instances[row.instance] + row.route, { waitUntil: 'load' });
        await page.waitForTimeout(row.state === 'loading' ? 1500 : 3000);
        await openTab(page, row.tab);
        if (row.tab !== '-') await page.waitForTimeout(row.state === 'loading' ? 300 : 2000);
        const base = path.join(outDir, `${row.id}__${theme}__${width}`);
        await page.screenshot({ path: `${base}.png`, fullPage: true, animations: 'disabled' });
        fs.writeFileSync(`${base}.aria.txt`, await page.locator('body').ariaSnapshot() + '\n');
        await context.close();
      }
    });
  }
}
