import path from 'node:path';
import react from '@vitejs/plugin-react';
import tailwindcss from '@tailwindcss/vite';
import { playwright } from '@vitest/browser-playwright';
import { defineConfig } from 'vitest/config';

const alias = {
  '@': path.resolve(__dirname, 'src'),
  '@api': path.resolve(__dirname, 'src/api'),
};

// Two projects:
//   unit        *.test.ts in Node: pure functions, stores and the server
//               (dashboard/server/** stays here until it moves out of the
//               dashboard package).
//   components  *.test.tsx in a real Chromium through Playwright, so tests
//               see layout, focus and real events instead of a DOM emulation.
// Each project sets its own settings (extends: false), so nothing from one
// leaks into the other. The browser test server keeps Vite's default host,
// which is localhost only. No UI or API server is started.
export default defineConfig({
  test: {
    projects: [
      {
        extends: false,
        resolve: { alias },
        test: {
          name: 'unit',
          environment: 'node',
          globals: true,
          include: ['**/*.test.ts'],
          exclude: ['**/node_modules/**', 'dist/**', 'dist-server/**', 'dist-e2e/**'],
        },
      },
      {
        extends: false,
        plugins: [react(), tailwindcss()],
        resolve: { alias },
        // Pre-bundle everything the browser tests can reach before the first
        // test runs. A package Vite finds only mid-run makes it re-optimize and
        // reload the test page, and that file then fails with "Vitest failed to
        // find the runner". The scan covers every source file; the YADS Base UI
        // entry points are listed too, since they are imported by subpath.
        optimizeDeps: {
          entries: ['src/**/*.{ts,tsx}', '!src/**/*.d.ts'],
          include: [
            '@base-ui/react/alert-dialog',
            '@base-ui/react/avatar',
            '@base-ui/react/checkbox',
            '@base-ui/react/checkbox-group',
            '@base-ui/react/collapsible',
            '@base-ui/react/combobox',
            '@base-ui/react/dialog',
            '@base-ui/react/drawer',
            '@base-ui/react/field',
            '@base-ui/react/input',
            '@base-ui/react/menu',
            '@base-ui/react/popover',
            '@base-ui/react/progress',
            '@base-ui/react/radio',
            '@base-ui/react/radio-group',
            '@base-ui/react/select',
            '@base-ui/react/separator',
            '@base-ui/react/tabs',
            '@base-ui/react/toast',
            '@base-ui/react/tooltip',
            '@base-ui/react/use-render',
          ],
        },
        test: {
          name: 'components',
          globals: true,
          include: ['src/**/*.test.tsx'],
          setupFiles: ['./src/test/setup-components.ts'],
          browser: {
            enabled: true,
            headless: true,
            provider: playwright(),
            instances: [{ browser: 'chromium' }],
            screenshotFailures: false,
          },
        },
      },
    ],
  },
});
