// The release the server runs. The web app is served by that server, so this
// is the one version to show (#227).
import { api, type Schemas } from './client';

/** GET /version (public). */
export function getServerVersion(signal?: AbortSignal): Promise<Schemas['Version']> {
  return api<Schemas['Version']>('GET', '/version', undefined, { signal });
}
