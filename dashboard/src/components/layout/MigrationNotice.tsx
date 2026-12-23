import { useState } from 'react';
import { Banner } from '@/yads/components/Banner';
import { api, type Schemas } from '@/api/client';
import { useApiResource } from '@/hooks/useApiResource';
import { useSession } from '@/hooks/useSession';
import { toast } from '@/utils/toast';

const SETUP_URL = 'https://github.com/hhftechnology/traefik-log-dashboard/blob/main/README.md';
const ROLLBACK_URL = 'https://github.com/hhftechnology/traefik-log-dashboard/releases';

function Notice() {
  const settings = useApiResource((signal) => api<Schemas['Settings']>('GET', '/settings', undefined, { signal }));
  const [hidden, setHidden] = useState(false);
  const migration = settings.data?.migration;
  if (hidden || !migration?.legacyDetected || migration.dismissed) return null;

  const dismiss = async () => {
    setHidden(true);
    try {
      await api('PATCH', '/settings', { migrationDismissed: true });
    } catch {
      setHidden(false);
      toast.error('Couldn’t hide the notice. Try again.');
    }
  };

  return (
    <Banner
      type="warning"
      title="Data from version 3 was found"
      onDismiss={dismiss}
      dismissLabel="Dismiss the migration notice"
    >
      Version 4 starts with a new database and doesn’t read the old one. Agents, accounts and alert rules need setting up
      again.{' '}
      <a className="underline" href={SETUP_URL} target="_blank" rel="noopener noreferrer">
        How to set up version 4
      </a>{' '}
      ·{' '}
      <a className="underline" href={ROLLBACK_URL} target="_blank" rel="noopener noreferrer">
        How to go back to version 3
      </a>
    </Banner>
  );
}

/**
 * Shown to administrators when the server found v3 data at startup (T08.1).
 * The notice state is the server's (GET /settings, settings:read), so one
 * administrator's dismissal hides it for every administrator.
 */
export function MigrationNotice() {
  const { can } = useSession();
  if (!can('settings:read')) return null;
  return <Notice />;
}
