import { defineConfig } from 'vite';
import react from '@vitejs/plugin-react';
import path from 'path';

export default defineConfig(({ mode }) => {
  const basePath = process.env.VITE_BASE_PATH || '/';
  return {
    base: basePath,
    plugins: [react()],
    resolve: {
      alias: {
        '@': path.resolve(__dirname, 'src'),
      },
    },
    server: {
      port: 3000,
      proxy: {
        '/api': {
          target: 'http://localhost:5000',
          changeOrigin: true,
        },
      },
    },
    build: {
      // Vite 5's default browser targets, with Safari 14.1 in place of 14.0.
      // esbuild 0.28 (the security floor) refuses Safari 14.0, whose
      // destructuring support it treats as broken and cannot rewrite.
      target: ['es2020', 'edge88', 'firefox78', 'chrome87', 'safari14.1'],
      outDir: 'dist',
      sourcemap: mode !== 'production',
    },
  };
});
