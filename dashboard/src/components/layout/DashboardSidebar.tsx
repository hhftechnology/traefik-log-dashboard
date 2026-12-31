import { useState, type ReactNode } from 'react';
import { Link, useRouterState } from '@tanstack/react-router';
import {
  ArrowUpRight,
  Bell,
  BookOpen,
  Filter,
  FolderGit2,
  LayoutDashboard,
  MessagesSquare,
  Play,
  Server,
  Settings,
  Tag,
  UserCog,
  type LucideIcon,
} from 'lucide-react';
import { BrandMark } from '@/components/brand/BrandMark';
import { DiscordIcon, PlayStoreIcon } from '@/components/icons/BrandIcons';
import { Icon } from '@/yads/components/Icon';
import { NavItem, SideNav, MobileNav } from '@/yads/components/Nav';
import { Text } from '@/yads/components/Text';
import { focusRing } from '@/yads/lib/focus';
import { cn } from '@/yads/lib/cn';
import { useConfig } from '@/utils/contexts/ConfigContext';
import { useSession } from '@/hooks/useSession';
import { useApiResource } from '@/hooks/useApiResource';
import { getServerVersion } from '@/api/version';
import { PRODUCT_NAME, PROJECT_URLS, releaseNotesUrl } from '@/utils/project-links';

type ExternalEntry = { label: string; href: string } & ({ icon: LucideIcon } | { mark: ReactNode });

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
  title: 'Demo mode',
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

const projectLinks: ExternalEntry[] = [
  { label: 'Documentation', href: PROJECT_URLS.docs, icon: BookOpen },
  { label: 'Source on GitHub', href: PROJECT_URLS.source, icon: FolderGit2 },
  { label: 'Community forum', href: PROJECT_URLS.forum, icon: MessagesSquare },
  { label: 'Discord', href: PROJECT_URLS.discord, mark: <DiscordIcon className="size-4" /> },
  { label: 'Android app', href: PROJECT_URLS.androidApp, mark: <PlayStoreIcon className="size-4" /> },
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

/** The mark as the way home, in the 40px box the rail and the phone bar give a logo. */
function HomeLogo() {
  return (
    <Link
      to="/dashboard"
      aria-label={`${PRODUCT_NAME} home`}
      className={cn('flex size-10 items-center justify-center rounded-lg', focusRing)}
    >
      <BrandMark className="w-10" />
    </Link>
  );
}

/** The product's name under the mark while the rail is open. */
function BrandName() {
  return (
    <Text weight="semibold" color="inherit" truncate className="px-2 text-brand-navy">
      {PRODUCT_NAME}
    </Text>
  );
}

/**
 * A row that leaves the app. It says so the way the design system's Link does:
 * an arrow, and "(opens in new tab)" in its name.
 */
function ExternalItem({ entry }: { entry: ExternalEntry }) {
  return (
    <NavItem
      size="small"
      render={<a href={entry.href} target="_blank" rel="noopener noreferrer" />}
      aria-label={`${entry.label} (opens in new tab)`}
      {...('icon' in entry ? { startIcon: entry.icon } : { start: entry.mark })}
      end={<Icon icon={ArrowUpRight} size="small" />}
    >
      {entry.label}
    </NavItem>
  );
}

/** The project's pages, and the release this server runs once it is known. */
function ProjectSection({ version }: { version?: string }) {
  return (
    <SideNav.Section header="Project">
      {projectLinks.map((entry) => (
        <ExternalItem key={entry.href} entry={entry} />
      ))}
      {version && <ExternalItem entry={{ label: `Version ${version}`, href: releaseNotesUrl(version), icon: Tag }} />}
    </SideNav.Section>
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
  const [collapsed, setCollapsed] = useState(false);
  const mainNavItems = showDemoPage ? [...baseNavItems, demoNavItem] : baseNavItems;
  const settingsItems = settingsNavItems.filter((item) => !item.permission || can(item.permission));

  const current = [...mainNavItems, ...settingsItems].find((item) => item.url === pathname);
  const sections = <NavSections main={mainNavItems} settings={settingsItems} pathname={pathname} />;
  const project = <ProjectSection version={version} />;

  // Both bars render; AppShell shows the rail from 768px up and the mobile bar
  // below it.
  return (
    <>
      <SideNav
        aria-label="Main"
        logo={<HomeLogo />}
        collapsed={collapsed}
        onCollapsedChange={setCollapsed}
        top={collapsed ? undefined : <BrandName />}
        bottom={project}
      >
        {sections}
      </SideNav>
      <MobileNav aria-label="Main" logo={<HomeLogo />} section={current?.title ?? 'Menu'} sectionIcon={current?.icon}>
        {sections}
        {project}
      </MobileNav>
    </>
  );
}
