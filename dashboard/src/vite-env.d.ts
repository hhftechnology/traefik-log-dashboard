/// <reference types="vite/client" />

// The one build-time variable the app still reads: the base path for builds
// served by something other than the dashboard server (the e2e builds).
interface ImportMetaEnv {
  readonly VITE_BASE_PATH?: string;
}

interface ImportMeta {
  readonly env: ImportMetaEnv;
}

declare interface Window {
  /**
   * Written by runtime-config.js: the contract's ClientSettings. Unchecked
   * here on purpose; read it through getRuntimeConfig(), which validates it.
   */
  __DASHBOARD_CONFIG__?: unknown;
}
