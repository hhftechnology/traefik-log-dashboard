import type { ComponentType, SVGProps } from 'react';
import { Link, useRouterState } from '@tanstack/react-router';
import packageJson from '../../../package.json';
import {
  LayoutDashboard,
  Settings,
  Bell,
  Filter,
  Server,
  Activity,
  Play,
  Tag,
  GitFork as Github,
  type LucideIcon,
} from 'lucide-react';
import { DiscordIcon, PlayStoreIcon, AppStoreIcon } from '@/components/icons/BrandIcons';
import { NavItem, SideNav, MobileNav } from '@/yads/components/Nav';
import { Tooltip } from '@/yads/components/Tooltip';
import { focusRing } from '@/yads/lib/focus';
import { cn } from '@/yads/lib/cn';
import { useConfig } from '@/utils/contexts/ConfigContext';

type SocialItem = {
  label: string;
  href: string | null;
  icon: ComponentType<SVGProps<SVGSVGElement>>;
  isComingSoon: boolean;
};

type NavEntry = { title: string; url: string; icon: LucideIcon };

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
  },
  {
    title: 'Alerts',
    url: '/settings/alerts',
    icon: Bell,
  },
  {
    title: 'Filters',
    url: '/settings/filters',
    icon: Filter,
  },
];

const socialItems: SocialItem[] = [
  {
    label: 'Play Store',
    href: `https://play.google.com/store/apps/details?id=com.traefik.logdashboard`,
    icon: PlayStoreIcon,
    isComingSoon: false,
  },
  {
    label: 'App Store',
    href: null,
    icon: AppStoreIcon,
    isComingSoon: true,
  },
  {
    label: 'Discord',
    href: 'https://discord.gg/HDCt9MjyMJ',
    icon: DiscordIcon,
    isComingSoon: false,
  },
  {
    label: 'GitHub',
    href: 'https://github.com/hhftechnology/traefik-log-dashboard',
    icon: Github,
    isComingSoon: false,
  },
];

function NavSections({ main, pathname }: { main: NavEntry[]; pathname: string }) {
  return (
    <>
      {[
        { header: 'Main', items: main },
        { header: 'Settings', items: settingsNavItems },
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
      {socialItems.map((item) => {
        const isDisabled = item.isComingSoon || !item.href;
        return (
          <Tooltip key={item.label} label={isDisabled ? `${item.label} (Coming soon)` : item.label} side="top">
            {!isDisabled && item.href ? (
              <a
                href={item.href}
                target="_blank"
                rel="noopener noreferrer"
                aria-label={item.label}
                className={cn(socialLink, 'hover:bg-surface-canvas-overlay hover:text-content-primary')}
              >
                <item.icon className="size-4" />
              </a>
            ) : (
              <button
                type="button"
                aria-disabled="true"
                aria-label={`${item.label} coming soon`}
                className={cn(socialLink, 'cursor-not-allowed opacity-40')}
                onClick={(event) => event.preventDefault()}
              >
                <item.icon className="size-4" />
              </button>
            )}
          </Tooltip>
        );
      })}
    </div>
  );
}

export function DashboardSidebar() {
  const { config } = useConfig();
  const pathname = useRouterState({ select: (state) => state.location.pathname });
  return <DashboardNavigation pathname={pathname} showDemoPage={Boolean(config.showDemoPage)} />;
}

/** The side rail and the phone bar, without the router and config hooks. */
export function DashboardNavigation({ pathname, showDemoPage }: { pathname: string; showDemoPage: boolean }) {
  const appVersion = `v${packageJson.version}`;
  const mainNavItems = showDemoPage ? [...baseNavItems, demoNavItem] : baseNavItems;

  const current = [...mainNavItems, ...settingsNavItems].find((item) => item.url === pathname);
  const sections = <NavSections main={mainNavItems} pathname={pathname} />;
  const utilities = (
    <>
      <SocialLinks />
      <NavItem
        render={<a href="https://github.com/hhftechnology/traefik-log-dashboard" target="_blank" rel="noopener noreferrer" />}
        startIcon={Tag}
      >
        {appVersion}
      </NavItem>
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
        utilities={utilities}
      >
        {sections}
      </MobileNav>
    </>
  );
}
