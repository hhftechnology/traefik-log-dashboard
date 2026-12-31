import type { ComponentType, SVGProps } from 'react';
import { Link, useRouterState } from '@tanstack/react-router';
import {
  LayoutDashboard,
  Settings,
  Bell,
  Filter,
  Server,
  Activity,
  Play,
  Tag,
  UserCog,
  GitFork as Github,
  type LucideIcon,
} from 'lucide-react';
import { DiscordIcon, PlayStoreIcon } from '@/components/icons/BrandIcons';
import { NavItem, SideNav, MobileNav } from '@/yads/components/Nav';
import { Tooltip } from '@/yads/components/Tooltip';
import { focusRing } from '@/yads/lib/focus';
import { cn } from '@/yads/lib/cn';
import { useConfig } from '@/utils/contexts/ConfigContext';
import { useSession } from '@/hooks/useSession';
import { useApiResource } from '@/hooks/useApiResource';
import { getServerVersion } from '@/api/version';

type SocialItem = {
  label: string;
  href: string;
  icon: ComponentType<SVGProps<SVGSVGElement>>;
};

/** `permission`: the entry is hidden without it; the server still enforces. */
type NavEntry = { title: string; url: string; icon: LucideIcon; permission?: string };

const baseNavItems: NavEntry[] = [
  {
    title: 'Dashboard',
    url: '/dashboard',
    icon: LayoutDashboard,
  },
];

const demoNavItem: NavEntry = {
  title: 'Demo Mode',
  url: '/dashboard/demo',
  icon: Play,
};

const settingsNavItems: NavEntry[] = [
  {
    title: 'General',
    url: '/settings',
    icon: Settings,
  },
  {
    title: 'Agents',
    url: '/settings/agents',
    icon: Server,
    permission: 'agents:read',
  },
  {
    title: 'Alerts',
    url: '/settings/alerts',
    icon: Bell,
    permission: 'alerts:read',
  },
  {
    title: 'Filters',
    url: '/settings/filters',
    icon: Filter,
  },
  {
    title: 'Account',
    url: '/settings/account',
    icon: UserCog,
  },
];

const socialItems: SocialItem[] = [
  {
    label: 'Play Store',
    href: `https://play.google.com/store/apps/details?id=com.traefik.logdashboard`,
    icon: PlayStoreIcon,
  },
  {
    label: 'Discord',
    href: 'https://discord.gg/HDCt9MjyMJ',
    icon: DiscordIcon,
  },
  {
    label: 'GitHub',
    href: 'https://github.com/hhftechnology/traefik-log-dashboard',
    icon: Github,
  },
];

function NavSections({ main, settings, pathname }: { main: NavEntry[]; settings: NavEntry[]; pathname: string }) {
  return (
    <>
      {[
        { header: 'Main', items: main },
        { header: 'Settings', items: settings },
      ].map((section) => (
        <SideNav.Section key={section.header} header={section.header}>
          {section.items.map((item) => (
            <NavItem
              key={item.url}
              render={<Link to={item.url} />}
              startIcon={item.icon}
              selected={pathname === item.url}
            >
              {item.title}
            </NavItem>
          ))}
        </SideNav.Section>
      ))}
    </>
  );
}

function Logo() {
  return (
    <Link
      to="/dashboard"
      aria-label="Traefik Logs dashboard"
      className={cn('flex min-w-0 items-center gap-2 rounded-button', focusRing)}
    >
      <span className="flex size-8 shrink-0 items-center justify-center rounded-button bg-action-primary-background text-action-primary-foreground">
        <Activity className="size-4" aria-hidden />
      </span>
      <span className="flex min-w-0 flex-col gap-0.5 leading-none">
        <span className="truncate font-semibold text-content-primary">Traefik Logs</span>
        <span className="truncate text-xs text-content-subtle">Dashboard</span>
      </span>
    </Link>
  );
}

const socialLink = cn(
  'inline-flex items-center justify-center rounded-button p-1.5 text-content-subtle transition-colors',
  focusRing,
);

function SocialLinks() {
  return (
    <div className="flex flex-wrap items-center justify-center gap-2 py-1">
      {socialItems.map((item) => (
        <Tooltip key={item.label} label={item.label} side="top">
          <a
            href={item.href}
            target="_blank"
            rel="noopener noreferrer"
            aria-label={item.label}
            className={cn(socialLink, 'hover:bg-surface-canvas-overlay hover:text-content-primary')}
          >
            <item.icon className="size-4" />
          </a>
        </Tooltip>
      ))}
    </div>
  );
}

export function DashboardSidebar() {
  const { config } = useConfig();
  const { can } = useSession();
  const pathname = useRouterState({ select: (state) => state.location.pathname });
  const release = useApiResource(getServerVersion);
  return (
    <DashboardNavigation
      pathname={pathname}
      showDemoPage={Boolean(config.showDemoPage)}
      can={can}
      version={release.data?.version}
    />
  );
}

/** The side rail and the phone bar, without the router and config hooks. */
export function DashboardNavigation({
  pathname,
  showDemoPage,
  can = () => true,
  version,
}: {
  pathname: string;
  showDemoPage: boolean;
  can?: (permission: string) => boolean;
  /** The release the server reports. The entry is left out until it is known. */
  version?: string;
}) {
  const mainNavItems = showDemoPage ? [...baseNavItems, demoNavItem] : baseNavItems;
  const settingsItems = settingsNavItems.filter((item) => !item.permission || can(item.permission));

  const current = [...mainNavItems, ...settingsItems].find((item) => item.url === pathname);
  const sections = <NavSections main={mainNavItems} settings={settingsItems} pathname={pathname} />;
  const utilities = (
    <>
      <SocialLinks />
      {version && (
        <NavItem
          render={<a href="https://github.com/hhftechnology/traefik-log-dashboard" target="_blank" rel="noopener noreferrer" />}
          startIcon={Tag}
        >
          {version}
        </NavItem>
      )}
    </>
  );

  // Both bars render; AppShell shows the rail from 768px up and the mobile bar
  // below it.
  return (
    <>
      <SideNav aria-label="Main" logo={<Logo />} utilities={utilities}>
        {sections}
      </SideNav>
      <MobileNav
        aria-label="Main"
        logo={<Logo />}
        section={current?.title ?? 'Menu'}
        sectionIcon={current?.icon}
      >
        {sections}
        {/* In the sheet, not the bar: beside the page name they left it one letter. */}
        <div className="border-t border-surface-border pt-2">{utilities}</div>
      </MobileNav>
    </>
  );
}
