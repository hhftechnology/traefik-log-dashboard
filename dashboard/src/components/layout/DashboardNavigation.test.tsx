import { describe, expect, it } from 'vitest';
import { render } from 'vitest-browser-react';
import { page, userEvent } from 'vitest/browser';
import {
  RouterProvider,
  createMemoryHistory,
  createRootRoute,
  createRouter,
} from '@tanstack/react-router';
import { AppShell } from '@/yads/components/AppShell';
import { setTheme } from '@/test/theme';
import { textContrast } from '@/test/contrast';
import { PROJECT_URLS, releaseNotesUrl } from '@/utils/project-links';
import { DashboardNavigation } from './DashboardSidebar';

async function renderAt(pathname: string, showDemoPage = false, can?: (permission: string) => boolean, version?: string) {
  const rootRoute = createRootRoute({
    component: () => (
      <AppShell>
        <DashboardNavigation pathname={pathname} showDemoPage={showDemoPage} can={can} version={version} />
        <AppShell.Page>
          <AppShell.Content>Synthetic page</AppShell.Content>
        </AppShell.Page>
      </AppShell>
    ),
  });
  const router = createRouter({
    routeTree: rootRoute,
    history: createMemoryHistory({ initialEntries: [pathname] }),
  });
  const screen = await render(<RouterProvider router={router as never} />);
  await expect.element(screen.getByText('Synthetic page')).toBeVisible();
  return screen;
}

describe('DashboardNavigation on YADS SideNav and MobileNav', () => {
  it('shows one named navigation landmark with every page and marks the current one', async () => {
    await page.viewport(1440, 900);
    const screen = await renderAt('/settings/agents');
    const nav = screen.getByRole('navigation', { name: 'Main' });

    await expect.element(nav).toBeVisible();
    for (const name of ['Dashboard', 'General', 'Agents', 'Alerts', 'Filters', 'Account']) {
      await expect.element(nav.getByRole('link', { name, exact: true })).toBeVisible();
    }
    await expect.element(nav.getByRole('link', { name: 'Agents', exact: true })).toHaveAttribute('aria-current', 'page');
    await expect.element(nav.getByRole('link', { name: 'Dashboard', exact: true })).not.toHaveAttribute('aria-current');
    await expect.element(nav.getByRole('link', { name: 'Agents', exact: true })).toHaveAttribute('href', '/settings/agents');
  });

  it('lists the demo page only when it is turned on', async () => {
    await page.viewport(1440, 900);
    let screen = await renderAt('/dashboard');
    expect(screen.getByRole('link', { name: 'Demo mode' }).elements()).toHaveLength(0);
    await screen.unmount();

    screen = await renderAt('/dashboard', true);
    await expect.element(screen.getByRole('navigation', { name: 'Main' }).getByRole('link', { name: 'Demo mode' })).toBeVisible();
  });

  it('collapses the rail from the keyboard and keeps every link named', async () => {
    await page.viewport(1440, 900);
    const screen = await renderAt('/dashboard');
    const nav = screen.getByRole('navigation', { name: 'Main' });
    const toggle = nav.getByRole('button', { name: /collapse/i });

    (toggle.element() as HTMLElement).focus();
    await userEvent.keyboard('{Enter}');
    await expect.element(nav.getByRole('button', { name: /expand/i })).toBeVisible();
    await expect.element(nav.getByRole('link', { name: 'Alerts', exact: true })).toBeInTheDocument();
    // The rail animates its width; wait for it to settle at the 56px icon rail.
    await expect.poll(() => (nav.element() as HTMLElement).getBoundingClientRect().width).toBeLessThan(80);
  });

  it('names the external links and lists no coming-soon entry (issue 213)', async () => {
    await page.viewport(1440, 900);
    const screen = await renderAt('/dashboard');
    const nav = screen.getByRole('navigation', { name: 'Main' });

    for (const [name, href] of [
      ['Documentation', PROJECT_URLS.docs],
      ['Source on GitHub', PROJECT_URLS.source],
      ['Community forum', PROJECT_URLS.forum],
      ['Discord', PROJECT_URLS.discord],
      ['Android app', PROJECT_URLS.androidApp],
    ]) {
      const link = nav.getByRole('link', { name: `${name} (opens in new tab)` });
      await expect.element(link).toHaveAttribute('href', href);
      await expect.element(link).toHaveAttribute('target', '_blank');
      await expect.element(link).toHaveAttribute('rel', 'noopener noreferrer');
    }
    expect(nav.getByText(/coming soon/i).elements()).toHaveLength(0);
  });

  it("shows the server's release, and no version until it is known", async () => {
    await page.viewport(1440, 900);
    let screen = await renderAt('/dashboard');
    expect(screen.getByRole('link', { name: /^Version/ }).elements()).toHaveLength(0);
    await screen.unmount();

    screen = await renderAt('/dashboard', false, undefined, 'v4.0.0');
    const link = screen.getByRole('navigation', { name: 'Main' }).getByRole('link', { name: 'Version v4.0.0 (opens in new tab)' });
    await expect.element(link).toBeVisible();
    await expect.element(link).toHaveAttribute('href', releaseNotesUrl('v4.0.0'));
  });

  it('shows the HHF mark, which leads home open and collapsed', async () => {
    await page.viewport(1440, 900);
    const screen = await renderAt('/dashboard');
    const home = screen.getByRole('navigation', { name: 'Main' }).getByRole('link', { name: 'Traefik Log Dashboard home' });
    await expect.element(home).toHaveAttribute('href', '/dashboard');
    expect(home.element().querySelector('svg')).not.toBeNull();
    await userEvent.click(screen.getByRole('button', { name: /collapse/i }));
    await expect.element(home).toBeVisible();
  });

  it('hides the pages the session lacks permission for', async () => {
    await page.viewport(1440, 900);
    const screen = await renderAt('/settings', false, (permission) => permission === 'alerts:read');
    const nav = screen.getByRole('navigation', { name: 'Main' });

    await expect.element(nav.getByRole('link', { name: 'Alerts', exact: true })).toBeVisible();
    await expect.element(nav.getByRole('link', { name: 'Account', exact: true })).toBeVisible();
    expect(nav.getByRole('link', { name: 'Agents', exact: true }).elements()).toHaveLength(0);
  });

  it('switches to the phone bar below 768px', async () => {
    await page.viewport(375, 812);
    const screen = await renderAt('/settings/alerts');
    const navs = screen.getByRole('navigation', { name: 'Main' }).elements();

    expect(navs).toHaveLength(1);
    await expect.poll(() => screen.getByRole('navigation', { name: 'Main' }).element().textContent).toContain('Alerts');
    await page.viewport(1440, 900);
  });

  it.each(['light', 'dark'] as const)('keeps navigation text readable in the %s theme', async (theme) => {
    setTheme(theme);
    await page.viewport(1440, 900);
    const screen = await renderAt('/dashboard');
    const nav = screen.getByRole('navigation', { name: 'Main' });

    expect(textContrast(nav.getByText('Settings', { exact: true }).element())).toBeGreaterThanOrEqual(4.5);
    expect(textContrast(nav.getByText('Alerts', { exact: true }).element())).toBeGreaterThanOrEqual(4.5);
    expect(textContrast(nav.getByText('Traefik Log Dashboard', { exact: true }).element())).toBeGreaterThanOrEqual(4.5);
  });
});
