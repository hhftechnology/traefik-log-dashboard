import { defineConfig } from '@playwright/test';

// End-to-end tests run against production builds only, never the Vite dev
// server. Each project builds the app with its own base path and serves it
// with `vite preview` on 127.0.0.1:
//   root     the app at /
//   subpath  the app at /tld/, as behind a reverse proxy with a path prefix
// Every API call is answered from api/fixtures (tests/ui/support/api-mocks.ts)
// and no request leaves the machine.
//
// Browser: installed Google Chrome with its sandbox on. PLAYWRIGHT_CHANNEL
// picks another installed channel; set it to "chromium" to use Playwright's
// bundled build where Chrome is not installed.
//
// Performance tests (tests/ui/perf, T18.5) run only with TLD_PERF=1
// (pnpm run test:perf): alone, one at a time, against the root build only,
// so other tests and a second server do not share the machine with them.
const channel = process.env.PLAYWRIGHT_CHANNEL || 'chrome';
const ci = !!process.env.CI;
const captureBaseline = process.env.TLD_CAPTURE_BASELINE === '1';
const perf = process.env.TLD_PERF === '1';

const allTargets = [
  { name: 'root', base: '/', port: 4173 },
  { name: 'subpath', base: '/tld/', port: 4174 },
] as const;
const targets = perf ? allTargets.filter((t) => t.name === 'root') : allTargets;

function serve(base: string, port: number): string {
  const outDir = `dist-e2e/${base === '/' ? 'root' : base.replace(/\//g, '')}`;
  // VITE_BASE_PATH is how the app itself learns its prefix (API calls and
  // runtime config); --base sets the asset URLs.
  const basePath = base === '/' ? '' : base.replace(/\/$/, '');
  return [
    `VITE_BASE_PATH=${basePath} pnpm exec vite build --mode production --base ${base} --outDir ${outDir} --emptyOutDir`,
    // Vite 8 allows one preview server per project unless its process lock
    // is bypassed; the two servers here serve different builds and ports.
    `pnpm exec vite preview --host 127.0.0.1 --strictPort --bypass-lock --port ${port} --base ${base} --outDir ${outDir}`,
  ].join(' && ');
}

export default defineConfig({
  testDir: 'tests/ui',
  testMatch: perf ? 'perf/**/*.spec.ts' : '**/*.spec.ts',
  outputDir: 'test-results',
  fullyParallel: !perf,
  forbidOnly: true,
  retries: 0,
  workers: perf ? 1 : ci ? 2 : undefined,
  reporter: ci ? [['list'], ['html', { open: 'never', outputFolder: 'playwright-report' }]] : 'list',
  use: {
    channel,
    launchOptions: { chromiumSandbox: true },
    trace: 'retain-on-failure',
    screenshot: 'only-on-failure',
    serviceWorkers: 'block',
  },
  projects: targets.map((t) => ({
    name: t.name,
    use: { baseURL: `http://127.0.0.1:${t.port}${t.base}` },
    // Baseline screenshots are evidence, taken at the root only and only
    // when asked (test:e2e:baseline).
    testIgnore: [
      ...(captureBaseline && t.name === 'root' ? [] : ['**/baseline.spec.ts']),
      ...(perf ? [] : ['**/perf/**']),
    ],
  })),
  webServer: targets.map((t) => ({
    command: serve(t.base, t.port),
    url: `http://127.0.0.1:${t.port}${t.base}`,
    reuseExistingServer: false,
    timeout: 180_000,
    stdout: 'ignore',
    stderr: 'pipe',
  })),
});
