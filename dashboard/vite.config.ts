import { defineConfig } from 'vite';
import react from '@vitejs/plugin-react';
import tailwindcss from '@tailwindcss/vite';
import path from 'node:path';

// The Go dashboard serves the API on port 3000 by default, so the dev server
// keeps Vite's own default port (5173) and the two can run side by side.
// VITE_DEV_API_TARGET points the proxy somewhere else.
const DEFAULT_DEV_API_TARGET = 'http://127.0.0.1:3000';

export default defineConfig(({ mode }) => {
  // The default relative base lets one build serve any base path: the Go
  // dashboard adds <base href> for DASHBOARD_BASE_PATH to index.html when it
  // starts (server/internal/web), and modules, dynamic imports, workers and
  // stylesheets resolve against their own URLs. VITE_BASE_PATH still fixes
  // an absolute base where a build needs one (the browser tests use it).
  const basePath = process.env.VITE_BASE_PATH || './';
  const devApiTarget = process.env.VITE_DEV_API_TARGET || DEFAULT_DEV_API_TARGET;

  return {
    base: basePath,
    // Tailwind v4 through its Vite plugin (no PostCSS config).
    plugins: [react(), tailwindcss()],
    resolve: {
      alias: {
        '@': path.resolve(__dirname, 'src'),
        // Types generated from the v1 API contract (api/openapi.yaml).
        '@api': path.resolve(__dirname, 'src/api'),
      },
    },
    // The dev server keeps Vite's defaults for host (localhost only),
    // fs.strict, allowedHosts and cors. Do not loosen them.
    server: {
      proxy: {
        '/api': {
          target: devApiTarget,
          changeOrigin: true,
        },
      },
    },
    worker: {
      format: 'es',
    },
    build: {
      // Vite 5's default browser targets, with Safari 14.1 in place of 14.0:
      // the bundler cannot rewrite destructuring for Safari 14.0.
      target: ['es2020', 'edge88', 'firefox78', 'chrome87', 'safari14.1'],
      outDir: 'dist',
      sourcemap: mode !== 'production',
    },
  };
});
