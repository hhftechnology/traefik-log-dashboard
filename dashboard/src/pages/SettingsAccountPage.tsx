import { DashboardShell } from '@/components/layout/DashboardShell';
import { PasswordSection } from '@/components/account/PasswordSection';
import { SessionsSection } from '@/components/account/SessionsSection';
import { TokensSection } from '@/components/account/TokensSection';
import { TotpSection } from '@/components/account/TotpSection';
import { useSession } from '@/hooks/useSession';

const ROLE_NAMES: Record<string, string> = { admin: 'Administrator', operator: 'Operator', viewer: 'Viewer' };

export default function SettingsAccountPage() {
  const { user, can } = useSession();
  if (!user) return null;
  return (
    <DashboardShell title="Account">
      <div className="mx-auto flex max-w-4xl flex-col gap-6">
        <div className="flex flex-col gap-1">
          <p className="text-content-subtle">
            Signed in as <strong className="text-content-primary">{user.displayName ?? user.username}</strong>
            {user.displayName ? ` (${user.username})` : ''} · {ROLE_NAMES[user.role] ?? user.role}
          </p>
        </div>
        <PasswordSection />
        <TotpSection />
        <SessionsSection />
        <TokensSection permissions={user.permissions} canWrite={can('account:write')} />
      </div>
    </DashboardShell>
  );
}
