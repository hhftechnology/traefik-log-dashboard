import { Link } from '@tanstack/react-router';
import {
  Server,
  Bell,
  Filter,
  ChevronRight,
  UserCog,
} from 'lucide-react';
import { useSession } from '@/hooks/useSession';
import { DashboardShell } from '@/components/layout/DashboardShell';
import { Card, CardContent } from '@/components/layout/SectionCard';
import { ReleaseInfoCard } from '@/components/settings/ReleaseInfoCard';

const settingsItems = [
  {
    title: 'Agent Management',
    description: 'Configure and monitor your Traefik log agents',
    icon: Server,
    href: '/settings/agents',
  },
  {
    title: 'Alert Configuration',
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
      <div className="max-w-4xl mx-auto">
        <div className="mb-6">
          <p className="text-muted-foreground">
            Configure your Traefik Log Dashboard
          </p>
        </div>

        <div className="grid grid-cols-1 md:grid-cols-2 gap-4">
          {visible.map((item) => {
            const Icon = item.icon;
            return (
              <Link key={item.href} to={item.href}>
                <Card className="h-full hover:shadow-md hover:border-primary/50 transition-all cursor-pointer group">
                  <CardContent className="p-6">
                    <div className="flex items-start justify-between">
                      <div className="flex-1">
                        <div className="flex items-center gap-3 mb-3">
                          <div className="p-3 bg-primary/10 rounded-lg">
                            <Icon className="w-6 h-6 text-primary" />
                          </div>
                          <h2 className="text-lg font-semibold group-hover:text-primary transition-colors">
                            {item.title}
                          </h2>
                        </div>
                        <p className="text-sm text-muted-foreground">
                          {item.description}
                        </p>
                      </div>
                      <ChevronRight className="w-5 h-5 text-muted-foreground group-hover:text-primary transition-colors flex-shrink-0 mt-1" />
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
