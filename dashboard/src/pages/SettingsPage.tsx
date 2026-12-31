import { Link } from '@tanstack/react-router';
import {
  Server,
  Bell,
  Filter,
  ChevronRight,
  UserCog,
} from 'lucide-react';
import { Icon } from '@/yads/components/Icon';
import { cn } from '@/yads/lib/cn';
import { focusRing } from '@/yads/lib/focus';
import { useSession } from '@/hooks/useSession';
import { DashboardShell } from '@/components/layout/DashboardShell';
import { Card, CardContent } from '@/components/layout/SectionCard';
import { ReleaseInfoCard } from '@/components/settings/ReleaseInfoCard';

const settingsItems = [
  {
    title: 'Agent management',
    description: 'Configure and monitor your Traefik log agents',
    icon: Server,
    href: '/settings/agents',
  },
  {
    title: 'Alert configuration',
    description: 'Manage webhooks and alert rules for notifications',
    icon: Bell,
    href: '/settings/alerts',
  },
  {
    title: 'Filters',
    description: 'Configure log filtering and search settings',
    icon: Filter,
    href: '/settings/filters',
  },
  {
    title: 'Account',
    description: 'Password, two-step sign-in, devices and API tokens',
    icon: UserCog,
    href: '/settings/account',
  },
];

// What each card needs to be useful; the server still enforces every call.
const needs: Record<string, string | undefined> = {
  '/settings/agents': 'agents:read',
  '/settings/alerts': 'alerts:read',
};

export default function SettingsPage() {
  const { can } = useSession();
  const visible = settingsItems.filter((item) => {
    const permission = needs[item.href];
    return permission === undefined || can(permission);
  });
  return (
    <DashboardShell title="Settings">
      <div className="mx-auto w-full max-w-4xl">
        <div className="mb-6">
          <p className="text-content-subtle">
            Configure your Traefik Log Dashboard
          </p>
        </div>

        <div className="grid grid-cols-1 md:grid-cols-2 gap-4">
          {visible.map((item) => {
            return (
              <Link key={item.href} to={item.href} className={cn('rounded-container-inner', focusRing)}>
                <Card className="h-full group cursor-pointer transition-colors hover:bg-surface-background-subtle">
                  <CardContent className="p-4">
                    <div className="flex items-start justify-between">
                      <div className="flex-1">
                        <div className="flex items-center gap-2 mb-1">
                          <Icon icon={item.icon} size="large" className="text-content-subtle" />
                          <h2 className="text-base font-semibold text-content-emphasized">
                            {item.title}
                          </h2>
                        </div>
                        <p className="text-sm text-content-subtle">
                          {item.description}
                        </p>
                      </div>
                      <Icon icon={ChevronRight} size="large" className="mt-1 text-content-subtle group-hover:text-content-emphasized" />
                    </div>
                  </CardContent>
                </Card>
              </Link>
            );
          })}
        </div>

        {/* Release information is for administrators (settings:read); only
            settings:write may ask for a check now (T23.3). */}
        {can('settings:read') && (
          <div className="mt-6">
            <ReleaseInfoCard canRefresh={can('settings:write')} />
          </div>
        )}
      </div>
    </DashboardShell>
  );
}
