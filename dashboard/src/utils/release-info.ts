// What the release information card shows, worked out from the update
// checker's status (T23.2, #227) without any React: the version rows, the
// warnings, the state of the last check, the refresh cooldown and the
// commands an operator can copy. Every value from the server is shown as
// text; a command is only ever text to copy, never something the app runs.
import type { InstalledAgentRelease, LatestRelease, ReleaseCheckFailure, ReleaseStatus } from '@/api/releases';

/** The only page a release link may point to: this project's release of that tag. */
export const RELEASE_PAGE = 'https://github.com/hhftechnology/traefik-log-dashboard/releases/tag/';

const TAG = /^v(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)(-[0-9A-Za-z.-]+)?$/;
const DIGEST = /^sha256:[0-9a-f]{64}$/;
const REPOSITORY = /^[a-z0-9]+([._-][a-z0-9]+)*(\.[a-z0-9-]+)*(\/[a-z0-9]+([._-][a-z0-9]+)*)+$/;

/** How the documented Helm install names its release (charts/traefik-log-dashboard/values.yaml). */
export const HELM_RELEASE = 'tld';
export const HELM_CHART = 'charts/traefik-log-dashboard';

export type RowState = 'current' | 'update' | 'unsafe' | 'unknown';

export interface VersionRow {
  key: string;
  component: string;
  installed: string | null;
  /** Why installed is empty, when it is. */
  installedNote: string | null;
  available: string | null;
  minimumSafe: string | null;
  state: RowState;
}

function rowState(below: boolean | null | undefined, update: boolean | null | undefined): RowState {
  if (below === true) return 'unsafe';
  if (update === true) return 'update';
  if (update === false) return 'current';
  return 'unknown';
}

/** One row each for the dashboard, every agent the caller may see, and the CLI. */
export function versionRows(status: ReleaseStatus): VersionRow[] {
  const latest = status.latest;
  const rows: VersionRow[] = [
    {
      key: 'dashboard',
      component: 'Dashboard',
      installed: status.installed.dashboard,
      installedNote: null,
      available: latest?.version ?? null,
      minimumSafe: latest?.minimumSafe.dashboard ?? null,
      state: rowState(status.belowMinimumSafe.dashboard, status.updateAvailable),
    },
  ];
  for (const agent of status.installed.agents) {
    rows.push({
      key: `agent:${agent.agentId}`,
      component: `Agent ${agent.name}`,
      installed: agent.version,
      installedNote: agent.version === null ? 'Not reported yet' : null,
      available: latest?.version ?? null,
      minimumSafe: latest?.minimumSafe.agent ?? null,
      state: rowState(agent.belowMinimumSafe, agent.updateAvailable),
    });
  }
  rows.push({
    key: 'cli',
    component: 'CLI',
    installed: null,
    installedNote: 'Runs on your own computer: traefik-log-dashboard --version',
    available: latest?.version ?? null,
    minimumSafe: latest?.minimumSafe.cli ?? null,
    state: 'unknown',
  });
  return rows;
}

export const STATE_LABEL: Record<RowState, string> = {
  current: 'Up to date',
  update: 'Update available',
  unsafe: 'Below minimum safe',
  unknown: 'Unknown',
};

function agentWarning(agent: InstalledAgentRelease, latest: LatestRelease | null): string {
  const min = latest?.minimumSafe.agent;
  return min
    ? `Agent ${agent.name} runs ${agent.version ?? 'an unknown release'}, older than ${min}, the oldest agent release without a known security problem. Upgrade it.`
    : `Agent ${agent.name} runs a release with a known security problem. Upgrade it.`;
}

/** One sentence for each component below its minimum safe release. */
export function safetyWarnings(status: ReleaseStatus): string[] {
  const out: string[] = [];
  const latest = status.latest;
  if (status.belowMinimumSafe.dashboard === true) {
    const min = latest?.minimumSafe.dashboard;
    out.push(
      min
        ? `This dashboard runs ${status.installed.dashboard}, older than ${min}, the oldest dashboard release without a known security problem. Upgrade it.`
        : 'This dashboard runs a release with a known security problem. Upgrade it.',
    );
  }
  for (const agent of status.installed.agents) {
    if (agent.belowMinimumSafe === true) out.push(agentWarning(agent, latest));
  }
  return out;
}

const FAILURE_TEXT: Record<ReleaseCheckFailure, string> = {
  unavailable: 'GitHub could not be reached, or answered with an error.',
  rate_limited: 'GitHub’s rate limit was reached.',
  invalid_metadata: 'The latest release’s metadata was not valid, so it was not used.',
  redirect_refused: 'A release download redirected to a place it may not, so it was not followed.',
  too_large: 'An answer from GitHub was larger than 2 MiB, so it was not read.',
};

/** "5 minutes", "3 hours", "2 days", or "less than a minute". */
export function age(fromIso: string, now: number): string {
  const ms = Math.max(0, now - Date.parse(fromIso));
  const minutes = Math.floor(ms / 60_000);
  if (minutes < 1) return 'less than a minute';
  if (minutes < 60) return `${minutes} minute${minutes === 1 ? '' : 's'}`;
  const hours = Math.floor(minutes / 60);
  if (hours < 48) return `${hours} hour${hours === 1 ? '' : 's'}`;
  const days = Math.floor(hours / 24);
  return `${days} days`;
}

/** Milliseconds until a refresh is accepted again; 0 when it is now. */
export function cooldownLeft(retryAt: string | null | undefined, now: number): number {
  if (!retryAt) return 0;
  const at = Date.parse(retryAt);
  return Number.isNaN(at) ? 0 : Math.max(0, at - now);
}

/** "12 min" or "40 s", rounded up so it never reads 0 while still waiting. */
export function waitText(ms: number): string {
  if (ms >= 60_000) return `${Math.ceil(ms / 60_000)} min`;
  return `${Math.max(1, Math.ceil(ms / 1000))} s`;
}

export interface CheckNotice {
  type: 'info' | 'warning' | 'danger';
  title: string;
  body: string;
}

/** What the card says about the checker itself; null when the last check went well and is fresh. */
export function checkNotice(status: ReleaseStatus, now: number): CheckNotice | null {
  if (status.disabled) {
    return {
      type: 'info',
      title: 'Update checks are turned off',
      body: 'This server has DASHBOARD_UPDATE_CHECKS=off, so it never contacts GitHub. Installed versions are still shown; compare them with the release page yourself.',
    };
  }
  const kept = status.lastSuccess ? `Showing the last good check, from ${age(status.lastSuccess, now)} ago.` : 'No release information has been read yet.';
  if (status.failure) {
    let body = `${FAILURE_TEXT[status.failure]} ${kept}`;
    if (status.failure === 'rate_limited' && status.retryAt) {
      const left = cooldownLeft(status.retryAt, now);
      if (left > 0) body += ` Checks resume in ${waitText(left)}.`;
    }
    return { type: status.lastSuccess ? 'warning' : 'danger', title: 'The last update check failed', body };
  }
  if (status.stale && status.lastSuccess) {
    return { type: 'warning', title: 'Release information is out of date', body: kept };
  }
  if (!status.lastSuccess && !status.checking) {
    return { type: 'info', title: 'No update check has finished yet', body: 'The first check runs within two minutes of the server starting.' };
  }
  return null;
}

/** The release page, only when it is exactly this project's page for a well-formed tag. */
export function releaseLink(latest: LatestRelease | null): string | null {
  if (!latest || !TAG.test(latest.version)) return null;
  return latest.url === RELEASE_PAGE + latest.version ? latest.url : null;
}

export interface UpgradeCommand {
  id: string;
  label: string;
  hint: string;
  text: string;
}

function imageRef(image: LatestRelease['images']['dashboard']): string | null {
  const repository = image.repositories[0];
  if (!repository || !REPOSITORY.test(repository) || !DIGEST.test(image.digest)) return null;
  return `${repository}@${image.digest}`;
}

/**
 * Text to copy for moving to the latest release: the Compose tag, the images
 * by digest, and the Helm upgrade by tag and by digest. Empty when there is
 * no release, or its tag is not a plain release tag. A digest form is left
 * out when a digest or repository is not well formed.
 */
export function upgradeCommands(latest: LatestRelease | null): UpgradeCommand[] {
  if (!latest || !TAG.test(latest.version)) return [];
  const v = latest.version;
  const out: UpgradeCommand[] = [
    {
      id: 'compose-tag',
      label: 'Compose image tag',
      hint: 'Set in the .env file beside docker-compose.yml, then run docker compose pull and docker compose up -d.',
      text: `TLD_IMAGE_TAG=${v}`,
    },
  ];
  const dashboard = imageRef(latest.images.dashboard);
  const agent = imageRef(latest.images.agent);
  if (dashboard && agent) {
    out.push({
      id: 'digests',
      label: 'Images by digest',
      hint: 'The exact images of this release, for docker pull or your own manifests.',
      text: `${dashboard}\n${agent}`,
    });
  }
  out.push({
    id: 'helm-tag',
    label: 'Helm upgrade by tag',
    hint: `For the chart installed as ${HELM_RELEASE}; change the release name if yours differs.`,
    text: `helm upgrade ${HELM_RELEASE} ${HELM_CHART} --reuse-values \\\n  --set dashboard.image.tag=${v} \\\n  --set agent.image.tag=${v}`,
  });
  if (dashboard && agent) {
    out.push({
      id: 'helm-digest',
      label: 'Helm upgrade by digest',
      hint: 'A digest pins the image exactly; the chart then ignores the tag.',
      text: `helm upgrade ${HELM_RELEASE} ${HELM_CHART} --reuse-values \\\n  --set dashboard.image.digest=${latest.images.dashboard.digest} \\\n  --set agent.image.digest=${latest.images.agent.digest}`,
    });
  }
  return out;
}
