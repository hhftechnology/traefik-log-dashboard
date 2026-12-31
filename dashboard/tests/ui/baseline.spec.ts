// Baseline screenshots of every route, for evidence only: light and dark,
// 375 px and 1440 px wide, and once with reduced motion. Nothing here asserts
// on pixels and the images are never committed; they go to
// test-results/baseline/. Committed baselines arrive with the change that
// introduces the approved UI.
//
// Runs only when asked: pnpm run test:e2e:baseline
import { test } from '@playwright/test';
import { mockApi } from './support/api-mocks';

const routes = [
  '',
  'dashboard',
  'dashboard/demo',
  'settings',
  'settings/agents',
  'settings/alerts',
  'settings/filters',
];
const widths = [375, 1440] as const;
const themes = ['light', 'dark'] as const;

function fileName(route: string): string {
  return route === '' ? 'home' : route.replace(/\//g, '-');
}

for (const route of routes) {
  test(`baseline /${route}`, async ({ page }, info) => {
    await mockApi(page);
    const shots: Array<{ theme: (typeof themes)[number]; width: number; motion: 'reduce' | 'no-preference' }> = [];
    for (const theme of themes) for (const width of widths) shots.push({ theme, width, motion: 'no-preference' });
    shots.push({ theme: 'light', width: 1440, motion: 'reduce' });

    for (const shot of shots) {
      await page.setViewportSize({ width: shot.width, height: 900 });
      await page.emulateMedia({ colorScheme: shot.theme, reducedMotion: shot.motion });
      await page.goto(route);
      await page.waitForLoadState('networkidle');
      const suffix = shot.motion === 'reduce' ? '-reduced-motion' : '';
      await page.screenshot({
        path: info.outputPath(`../baseline/${fileName(route)}-${shot.theme}-${shot.width}${suffix}.png`),
        fullPage: true,
        animations: 'disabled',
      });
    }
  });
}
