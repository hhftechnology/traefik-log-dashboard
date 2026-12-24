// The one base-path helper for the router, the API clients and asset links.
// The path the app is served under comes from the runtime config the
// dashboard server writes (DASHBOARD_BASE_PATH), or VITE_BASE_PATH at build
// time. Normalized to '' for the root or '/segment[/segment]' with no
// trailing slash, so `${basePath()}/api/v1` and the router's basepath agree.
import { getRuntimeConfig } from '@/utils/config/runtime-config';

export function normalizeBasePath(raw: string | undefined | null): string {
  const trimmed = (raw ?? '').trim();
  if (trimmed === '' || trimmed === '/' || trimmed === '.' || trimmed === './') return '';
  const withSlash = trimmed.startsWith('/') ? trimmed : `/${trimmed}`;
  return withSlash.replace(/\/+$/, '');
}

export function basePath(): string {
  return normalizeBasePath(getRuntimeConfig().basePath);
}

/**
 * An app-absolute path (with any query) under the base path. A path that
 * already starts with the base path is left as it is.
 */
export function withBasePath(path: string, base: string = basePath()): string {
  const absolute = path.startsWith('/') ? path : `/${path}`;
  if (!base) return absolute;
  const pathname = absolute.split(/[?#]/)[0];
  if (pathname === base || pathname.startsWith(`${base}/`)) return absolute;
  return `${base}${absolute}`;
}

/** The router's basepath: '/' at the root. */
export function routerBasePath(): string {
  return basePath() || '/';
}

/**
 * A safe place to return to after sign-in: an app path that starts with one
 * slash. Anything else (another origin, a protocol-relative URL, a backslash
 * trick, the sign-in or setup page itself) falls back to /dashboard, so a
 * crafted link cannot send the user elsewhere or loop.
 */
export function safeNext(next: unknown, fallback = '/dashboard'): string {
  if (typeof next !== 'string' || next.length === 0 || next.length > 512) return fallback;
  if (!next.startsWith('/') || next.startsWith('//') || next.includes('\\')) return fallback;
  for (const char of next) {
    const code = char.charCodeAt(0);
    if (code < 0x20 || code === 0x7f) return fallback;
  }
  const pathOnly = next.split(/[?#]/)[0];
  if (pathOnly === '/sign-in' || pathOnly === '/setup') return fallback;
  return next;
}
