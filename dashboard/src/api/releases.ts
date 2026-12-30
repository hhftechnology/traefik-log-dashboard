// The update checker's two calls (T23.2): read what it knows, and ask for a
// check now. Both answer with the whole ReleaseStatus. Nothing in an answer
// is ever run, fetched or applied by the web app: every value is text.
import { api, type Schemas } from './client';

export type ReleaseStatus = Schemas['ReleaseStatus'];
export type LatestRelease = Schemas['LatestRelease'];
export type InstalledAgentRelease = Schemas['InstalledAgentRelease'];
export type ReleaseCheckFailure = Schemas['ReleaseCheckFailure'];

/** GET /releases/status (settings:read). */
export function getReleaseStatus(signal?: AbortSignal): Promise<ReleaseStatus> {
  return api<ReleaseStatus>('GET', '/releases/status', undefined, { signal });
}

/**
 * POST /releases/refresh (settings:write). Rejects with ApiError 429
 * rate_limited (details.retryAt) during the cooldown or GitHub's rate limit,
 * and 409 update_checks_off when checks are turned off.
 */
export function refreshReleaseStatus(): Promise<ReleaseStatus> {
  return api<ReleaseStatus>('POST', '/releases/refresh');
}
