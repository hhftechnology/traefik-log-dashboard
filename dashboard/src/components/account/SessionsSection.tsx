import { LogOut, Smartphone, Monitor } from 'lucide-react';
import { Badge } from '@/yads/components/Badge';
import { Banner } from '@/yads/components/Banner';
import { Button } from '@/yads/components/Button';
import { Table, type TableColumn } from '@/yads/components/Table';
import { api, errorText, type Schemas, type Session } from '@/api/client';
import { useApiResource } from '@/hooks/useApiResource';
import { toast } from '@/utils/toast';
import { AccountSection } from './AccountSection';
import { formatWhen } from './format';
import { ConfirmDialog } from './ConfirmDialog';

function deviceName(session: Session): string {
  if (session.deviceLabel) return session.deviceLabel;
  if (!session.userAgent) return 'Unknown browser';
  return session.userAgent.length > 60 ? `${session.userAgent.slice(0, 57)}…` : session.userAgent;
}

export function SessionsSection() {
  const sessions = useApiResource((signal) =>
    api<Schemas['SessionList']>('GET', '/sessions', undefined, { signal }).then((list) => list.items),
  );

  const revoke = async (session: Session) => {
    try {
      await api('DELETE', `/sessions/${encodeURIComponent(session.id)}`);
      toast.success('Device signed out');
    } catch (err) {
      toast.error('Couldn’t sign that device out', { description: errorText(err) });
    }
    await sessions.reload();
  };

  const revokeOthers = async () => {
    try {
      await api('DELETE', '/sessions');
      toast.success('Signed out everywhere else');
    } catch (err) {
      toast.error('Couldn’t sign the other devices out', { description: errorText(err) });
    }
    await sessions.reload();
  };

  const columns: TableColumn<Session>[] = [
    {
      key: 'device',
      header: 'Device',
      renderCell: (s) => (
        <span className="flex min-w-0 flex-wrap items-center gap-2">
          <span className="flex min-w-0 items-center gap-2">
            {s.kind === 'device' ? (
              <Smartphone className="size-4 shrink-0" aria-hidden />
            ) : (
              <Monitor className="size-4 shrink-0" aria-hidden />
            )}
            <span className="min-w-0 wrap-anywhere">{deviceName(s)}</span>
          </span>
          {s.current && <Badge color="green">This device</Badge>}
        </span>
      ),
    },
    { key: 'ipPrefix', header: 'Network', renderCell: (s) => s.ipPrefix ?? '—' },
    { key: 'lastSeenAt', header: 'Last active', renderCell: (s) => formatWhen(s.lastSeenAt) },
    { key: 'expiresAt', header: 'Expires', renderCell: (s) => formatWhen(s.expiresAt) },
    {
      key: 'actions',
      header: <span className="sr-only">Actions</span>,
      align: 'right',
      renderCell: (s) =>
        s.current ? null : (
          <ConfirmDialog
            trigger={<Button appearance="ghost" size="small">Sign out</Button>}
            title="Sign this device out?"
            description={`${deviceName(s)} will have to sign in again.`}
            confirmLabel="Sign out device"
            onConfirm={() => revoke(s)}
          />
        ),
    },
  ];

  const others = (sessions.data ?? []).filter((s) => !s.current).length;

  return (
    <AccountSection
      id="sessions"
      title="Devices and sessions"
      description="Browsers and phones signed in to your account."
      action={
        others > 0 ? (
          <ConfirmDialog
            trigger={<Button appearance="secondary" startIcon={LogOut}>Sign out everywhere else</Button>}
            title="Sign out every other device?"
            description={`${others} other ${others === 1 ? 'session ends' : 'sessions end'}. This device stays signed in.`}
            confirmLabel="Sign them out"
            onConfirm={revokeOthers}
          />
        ) : null
      }
    >
      {sessions.error ? (
        <Banner type="danger" title="Couldn’t load your sessions" action={<Button size="small" onClick={sessions.reload}>Try again</Button>}>
          {errorText(sessions.error)}
        </Banner>
      ) : (
        <Table
          label="Your sessions"
          columns={columns}
          data={sessions.data ?? []}
          idKey="id"
          emptyState={sessions.loading ? 'Loading…' : 'No sessions.'}
        />
      )}
    </AccountSection>
  );
}
