// Serves runtime-config.js the way the dashboard server does, with the
// settings a test needs, so flags such as showDemoPage and skipIntroPage can
// be checked against a production build.
import type { Page } from '@playwright/test';

export async function serveRuntimeConfig(page: Page, settings: Record<string, unknown>): Promise<void> {
  await page.route(/\/runtime-config\.js(\?.*)?$/, (route) =>
    route.fulfill({
      status: 200,
      contentType: 'text/javascript; charset=utf-8',
      headers: { 'Cache-Control': 'no-store' },
      body: `window.__DASHBOARD_CONFIG__ = ${JSON.stringify(settings)};\n`,
    }),
  );
}

/** A URL's path inside the app: no base path and no leading or trailing slash. */
export function appPath(url: string, baseURL: string): string {
  const base = new URL(baseURL).pathname.replace(/\/+$/, '');
  let { pathname } = new URL(url);
  if (base && (pathname === base || pathname.startsWith(`${base}/`))) pathname = pathname.slice(base.length);
  return pathname.replace(/^\/+|\/+$/g, '');
}

/** App paths the main frame went through, in order and without repeats. */
export function trackPaths(page: Page, baseURL: string): () => string[] {
  const seen: string[] = [];
  page.on('framenavigated', (frame) => {
    if (frame !== page.mainFrame()) return;
    const path = appPath(frame.url(), baseURL);
    if (seen[seen.length - 1] !== path) seen.push(path);
  });
  return () => [...seen];
}
