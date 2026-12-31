/** The product's name as the app writes it. */
export const PRODUCT_NAME = 'Traefik Log Dashboard';

export const REPOSITORY_URL = 'https://github.com/hhftechnology/traefik-log-dashboard';

/** Where the project lives outside the app. */
export const PROJECT_URLS = {
  docs: 'https://forum.hhf.technology/c/docs/traefik-log-dashboard-docs',
  source: REPOSITORY_URL,
  forum: 'https://forum.hhf.technology/c/traefik-plugins-tools/traefik-log-dashboard',
  discord: 'https://discord.gg/HDCt9MjyMJ',
  androidApp: 'https://play.google.com/store/apps/details?id=com.traefik.logdashboard',
} as const;

/**
 * The page that describes a version: its own notes for a release such as
 * v4.0.0, and the list of releases for any other build, which has no notes.
 */
export function releaseNotesUrl(version: string): string {
  const release = /^v?(\d+\.\d+\.\d+)$/.exec(version);
  return release ? `${REPOSITORY_URL}/releases/tag/v${release[1]}` : `${REPOSITORY_URL}/releases`;
}
