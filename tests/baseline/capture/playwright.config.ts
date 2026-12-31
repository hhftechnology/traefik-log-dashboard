import { defineConfig } from '@playwright/test';

export default defineConfig({
  testDir: '.',
  testMatch: '**/screens.spec.ts',
  timeout: 120_000,
  workers: 2,
  reporter: [['list']],
  use: {
    browserName: 'chromium',
    headless: true,
    // The stack runs in a network namespace with only loopback, so the
    // browser has no route out; requests off 127.0.0.1 are also aborted.
    serviceWorkers: 'block',
  },
});
