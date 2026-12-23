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
