import { describe, expect, it, vi } from 'vitest';
import { render } from 'vitest-browser-react';
import { userEvent } from 'vitest/browser';
import { setTheme } from '@/test/theme';
import { textContrast } from '@/test/contrast';
import { themeStore } from '@/utils/stores/theme-store';

vi.mock('@/components/agents/AgentSelector', () => ({ default: () => <span>Synthetic agent picker</span> }));

const { DashboardHeader } = await import('./DashboardHeader');

describe('DashboardHeader on YADS', () => {
  it('shows the page as the current breadcrumb', async () => {
    const screen = await render(<DashboardHeader title="Synthetic page" />);
    const breadcrumbs = screen.getByRole('navigation', { name: /breadcrumb/i });
    await expect.element(breadcrumbs).toBeVisible();
    await expect.element(breadcrumbs.getByText('Synthetic page')).toHaveAttribute('aria-current', 'page');
  });

  it('switches the theme with the YADS theme control', async () => {
    themeStore().setTheme('light');
    const screen = await render(<DashboardHeader />);

    await userEvent.click(screen.getByRole('button', { name: /dark theme/i }));
    expect(document.documentElement.classList.contains('dark')).toBe(true);
    await expect.element(screen.getByRole('button', { name: /light theme/i })).toBeVisible();

    await userEvent.click(screen.getByRole('button', { name: /light theme/i }));
    expect(document.documentElement.classList.contains('dark')).toBe(false);
    themeStore().setTheme('system');
  });

  it('names every icon-only control and reports the pause and filter state', async () => {
    const onTogglePause = vi.fn();
    const onToggle = vi.fn();
    const screen = await render(
      <DashboardHeader
        showControls
        connected={false}
        isPaused
        onTogglePause={onTogglePause}
        hideInternalTraffic
        onToggleHideInternalTraffic={onToggle}
        onLoadRecent={() => {}}
      />,
    );

    await userEvent.click(screen.getByRole('button', { name: 'Resume updates' }));
    expect(onTogglePause).toHaveBeenCalledOnce();
    await expect.element(screen.getByRole('button', { name: 'Internal Hidden' })).toHaveAttribute('aria-pressed', 'true');
    await expect.element(screen.getByRole('button', { name: 'Load recent' })).toBeInTheDocument();
    await expect.element(screen.getByText('Disconnected')).toBeInTheDocument();
  });

  it.each(['light', 'dark'] as const)('keeps the title readable in the %s theme', async (theme) => {
    setTheme(theme);
    const screen = await render(
      <div className="bg-surface-background-primary">
        <DashboardHeader title="Synthetic page" />
      </div>,
    );
    expect(textContrast(screen.getByText('Synthetic page').element())).toBeGreaterThanOrEqual(4.5);
  });
});
