import { Link, useNavigate } from '@tanstack/react-router';
import { CircleUser, LogIn, LogOut, UserCog } from 'lucide-react';
import { Button } from '@/yads/components/Button';
import { Menu } from '@/yads/components/Menu';
import { useSession } from '@/hooks/useSession';
import { sessionStore } from '@/utils/stores/session-store';

/** The header's account control: the user's name, account settings and sign-out. */
export function AccountMenu() {
  const { user } = useSession();
  const navigate = useNavigate();
  if (!user) {
    return (
      <Button appearance="secondary" startIcon={LogIn} render={<Link to="/sign-in" search={{ next: '/dashboard' }} />}>
        Sign in
      </Button>
    );
  }
  const name = user.displayName ?? user.username;
  const signOut = async () => {
    await sessionStore().signOut();
    await navigate({ to: '/sign-in', search: {}, replace: true });
  };
  return (
    <Menu>
      <Menu.Trigger
        render={
          <Button appearance="ghost" startIcon={CircleUser} aria-label={`Account: ${name}`}>
            <span className="hidden max-w-32 truncate md:inline">{name}</span>
          </Button>
        }
      />
      <Menu.Popup align="end">
        <Menu.Item startIcon={UserCog} onClick={() => void navigate({ to: '/settings/account' })}>
          Account
        </Menu.Item>
        <Menu.Separator />
        <Menu.Item startIcon={LogOut} onClick={() => void signOut()}>
          Sign out
        </Menu.Item>
      </Menu.Popup>
    </Menu>
  );
}
