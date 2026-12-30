// The release information card (T23.3, #227) in each state of the update
// checker (T23.2 fixtures): up to date, update available, below minimum safe,
// checks off, checking, offline with the last good data and its age, rate
// limited until retryAt, malformed metadata, and a reader who may not
// refresh. Also: refresh and its cooldown, copying a command without running
// it, focus order, no animation, and contrast in both themes.
import { afterEach, describe, expect, it, vi } from 'vitest';
import { render } from 'vitest-browser-react';
import { userEvent } from 'vitest/browser';
import { ApiError } from '@/api/client';
import type { ReleaseStatus } from '@/api/releases';
import { textContrast } from '@/test/contrast';
import { setTheme } from '@/test/theme';
import { NOW, checksOff, missingValues, refreshChecksOff, refreshCooldown, staleAfterFailure, valid } from '@/test/release-fixtures';
import { ReleaseInfoCard } from './ReleaseInfoCard';

// After the cooldown of valid, so a refresh is allowed unless a test says otherwise.
const LATER = Date.parse('2026-12-30T06:20:00.000Z');

const upToDate: ReleaseStatus = {
  ...valid,
  installed: { dashboard: 'v4.0.1', agents: [{ ...valid.installed.agents[0] }] },
  updateAvailable: false,
};

function setup(status: ReleaseStatus | (() => Promise<ReleaseStatus>), options: { canRefresh?: boolean; now?: number; refresh?: () => Promise<ReleaseStatus> } = {}) {
  let read: () => Promise<ReleaseStatus>;
  if (typeof status === 'function') {
    read = status;
  } else {
    const value: ReleaseStatus = status;
    read = async () => value;
  }
  const load = vi.fn(read);
  const refresh = vi.fn(options.refresh ?? (async () => valid));
  const now = options.now ?? LATER;
  return {
    load,
    refresh,
    view: () => render(<ReleaseInfoCard canRefresh={options.canRefresh ?? true} load={load} refresh={refresh} now={() => now} />),
  };
}

const statusLine = (screen: Awaited<ReturnType<ReturnType<typeof setup>['view']>>) => screen.getByTestId('release-check-status');

afterEach(() => {
  vi.restoreAllMocks();
});

describe('ReleaseInfoCard', () => {
  it('says everything is up to date', async () => {
    const screen = await setup(upToDate).view();
    const table = screen.getByRole('table', { name: 'Versions' });
    await expect.element(table.getByRole('row', { name: /Dashboard/ })).toMatchTextContent(/v4\.0\.1.*Up to date/);
    await expect.element(statusLine(screen)).toHaveTextContent('Last checked 19 minutes ago.');
    expect(screen.getByRole('alert').elements()).toHaveLength(0);
  });

  it('shows an available update with installed, available and minimum safe versions per component', async () => {
    const screen = await setup(valid).view();
    const table = screen.getByRole('table', { name: 'Versions' });
    await expect.element(table.getByRole('row', { name: /Dashboard/ })).toMatchTextContent(/v4\.0\.0.*v4\.0\.1.*v4\.0\.0.*Update available/);
    await expect.element(table.getByRole('row', { name: /Agent edge-01/ })).toMatchTextContent(/Up to date/);
    await expect.element(table.getByRole('row', { name: /CLI/ })).toMatchTextContent(/traefik-log-dashboard --version/);
    const link = screen.getByRole('link', { name: 'Release notes for v4.0.1 on GitHub' });
    await expect.element(link).toHaveAttribute('href', 'https://github.com/hhftechnology/traefik-log-dashboard/releases/tag/v4.0.1');
    await expect.element(link).toHaveAttribute('rel', 'noopener noreferrer');
    await expect.element(screen.getByTestId('upstream-traefik')).toMatchTextContent(/Latest Traefik release: v3\.9\.0.*External.*tested with v3\.8\.2/);
    await expect.element(screen.getByText('TLD_IMAGE_TAG=v4.0.1')).toBeVisible();
    await expect.element(screen.getByText(/--set dashboard\.image\.tag=v4\.0\.1/)).toBeVisible();
  });

  it('warns with the reason when a component is below its minimum safe release', async () => {
    const screen = await setup(valid).view();
    await expect
      .element(screen.getByRole('alert'))
      .toMatchTextContent('Agent edge-02 runs v3.9.0, older than v4.0.0, the oldest agent release without a known security problem. Upgrade it.');
    await expect.element(screen.getByRole('table', { name: 'Versions' }).getByRole('row', { name: /Agent edge-02/ })).toMatchTextContent(/Below minimum safe/);
  });

  it('says when update checks are off and offers no refresh', async () => {
    const screen = await setup(checksOff).view();
    await expect.element(screen.getByText('Update checks are turned off')).toBeVisible();
    await expect.element(statusLine(screen)).toHaveTextContent('Update checks are off.');
    await expect.element(screen.getByRole('table', { name: 'Versions' }).getByRole('row', { name: /Dashboard/ })).toMatchTextContent(/v4\.0\.0/);
    expect(screen.getByRole('button', { name: /Check for updates|Check again/ }).elements()).toHaveLength(0);
  });

  it('shows a check in progress and does not start another', async () => {
    const screen = await setup({ ...valid, checking: true, retryAt: null }).view();
    await expect.element(statusLine(screen)).toHaveTextContent('Checking for updates…');
    await expect.element(screen.getByRole('button', { name: 'Checking for updates' })).toBeDisabled();
  });

  it('keeps the last good data and says how old it is when GitHub is out of reach', async () => {
    const offline: ReleaseStatus = { ...valid, failure: 'unavailable', stale: true, retryAt: null };
    const screen = await setup(offline, { now: Date.parse('2026-12-30T20:00:00.000Z') }).view();
    await expect.element(screen.getByText('The last update check failed')).toBeVisible();
    await expect.element(screen.getByText(/GitHub could not be reached.*Showing the last good check, from 13 hours ago\./)).toBeVisible();
    await expect.element(screen.getByRole('table', { name: 'Versions' }).getByRole('row', { name: /Dashboard/ })).toMatchTextContent(/v4\.0\.1/);
  });

  it('waits out GitHub’s rate limit until retryAt', async () => {
    const limited: ReleaseStatus = { ...valid, failure: 'rate_limited', retryAt: '2026-12-30T06:45:00.000Z' };
    const screen = await setup(limited, { now: NOW }).view();
    await expect.element(screen.getByRole('button', { name: 'Check again in 40 min' })).toBeDisabled();
    await expect.element(screen.getByText(/rate limit was reached.*Checks resume in 40 min\./)).toBeVisible();
  });

  it('says when the release metadata was malformed and keeps the last good release', async () => {
    const screen = await setup(staleAfterFailure, { now: Date.parse('2026-12-31T08:00:00.000Z') }).view();
    await expect.element(screen.getByText(/metadata was not valid, so it was not used\. Showing the last good check, from 25 hours ago\./)).toBeVisible();
    await expect.element(screen.getByRole('link', { name: 'Release notes for v4.0.1 on GitHub' })).toBeVisible();
  });

  it('keeps unknown values unknown on a dev build before any good check', async () => {
    const screen = await setup(missingValues).view();
    const table = screen.getByRole('table', { name: 'Versions' });
    await expect.element(table.getByRole('row', { name: /Dashboard/ })).toMatchTextContent(/dev.*Not known.*Unknown/);
    await expect.element(table.getByRole('row', { name: /Agent edge-01/ })).toMatchTextContent(/Not reported yet/);
    expect(screen.getByText('TLD_IMAGE_TAG=', { exact: false }).elements()).toHaveLength(0);
  });

  it('is read-only for someone who may not refresh', async () => {
    const screen = await setup(valid, { canRefresh: false }).view();
    await expect.element(screen.getByRole('table', { name: 'Versions' })).toBeVisible();
    expect(screen.getByRole('button', { name: /Check for updates|Check again/ }).elements()).toHaveLength(0);
  });

  it('refreshes, announces the result, and then waits out the cooldown', async () => {
    const after: ReleaseStatus = { ...valid, retryAt: '2026-12-30T06:35:00.000Z' };
    const { view, refresh } = setup({ ...valid, retryAt: null }, { refresh: async () => after });
    const screen = await view();
    await userEvent.click(screen.getByRole('button', { name: 'Check for updates' }));
    expect(refresh).toHaveBeenCalledTimes(1);
    await expect.element(statusLine(screen)).toHaveTextContent('Checked for updates. v4.0.1 is available.');
    await expect.element(screen.getByRole('button', { name: 'Check again in 15 min' })).toBeDisabled();
  });

  it('disables refresh during the cooldown the server reports', async () => {
    const { view, refresh } = setup(
      { ...valid, retryAt: null },
      {
        refresh: async () => {
          throw new ApiError(429, refreshCooldown);
        },
        now: NOW,
      },
    );
    const screen = await view();
    await userEvent.click(screen.getByRole('button', { name: 'Check for updates' }));
    expect(refresh).toHaveBeenCalledTimes(1);
    await expect.element(screen.getByRole('button', { name: 'Check again in 10 min' })).toBeDisabled();
    await expect.element(statusLine(screen)).toHaveTextContent('Updates were checked moments ago. Check again in 10 min.');
  });

  it('says so when checks were turned off since the page opened', async () => {
    const { view } = setup(
      { ...valid, retryAt: null },
      {
        refresh: async () => {
          throw new ApiError(409, refreshChecksOff);
        },
      },
    );
    const screen = await view();
    await userEvent.click(screen.getByRole('button', { name: 'Check for updates' }));
    await expect.element(statusLine(screen)).toHaveTextContent('Update checks are turned off on this server.');
  });

  it('copies a command as text and runs nothing', async () => {
    const writes: string[] = [];
    Object.defineProperty(navigator, 'clipboard', {
      configurable: true,
      value: { writeText: async (text: string) => void writes.push(text) },
    });
    const fetchSpy = vi.spyOn(window, 'fetch');
    const { view, load, refresh } = setup(valid);
    const screen = await view();
    await userEvent.click(screen.getByRole('button', { name: 'Copy Compose image tag' }));
    await userEvent.click(screen.getByRole('button', { name: 'Copy Helm upgrade by digest' }));
    expect(writes).toEqual([
      'TLD_IMAGE_TAG=v4.0.1',
      `helm upgrade tld charts/traefik-log-dashboard --reuse-values \\\n  --set dashboard.image.digest=sha256:${'c'.repeat(64)} \\\n  --set agent.image.digest=sha256:${'b'.repeat(64)}`,
    ]);
    await expect.element(screen.getByRole('button', { name: 'Copied Helm upgrade by digest' })).toBeVisible();
    expect(load).toHaveBeenCalledTimes(1);
    expect(refresh).not.toHaveBeenCalled();
    expect(fetchSpy).not.toHaveBeenCalled();
  });

  it('selects the command for copying by hand when the clipboard is unavailable', async () => {
    Object.defineProperty(navigator, 'clipboard', { configurable: true, value: undefined });
    const screen = await setup(valid).view();
    await userEvent.click(screen.getByRole('button', { name: 'Copy Compose image tag' }));
    await expect.element(screen.getByText('Copying is not available here. The text is selected: press Ctrl+C or ⌘C.')).toBeVisible();
    expect(window.getSelection()?.toString()).toBe('TLD_IMAGE_TAG=v4.0.1');
  });

  it('says so when release information may not be read', async () => {
    const screen = await setup(async () => {
      throw new ApiError(403, { error: 'forbidden', message: 'You don’t have permission for this.' });
    }).view();
    await expect.element(screen.getByText('You don’t have permission to see release information.')).toBeVisible();
  });

  it('moves focus in reading order: refresh, release notes, the version table, then each copy button', async () => {
    const screen = await setup({ ...valid, retryAt: null }).view();
    const refreshButton = screen.getByRole('button', { name: 'Check for updates' });
    await expect.element(refreshButton).toBeVisible();
    (refreshButton.element() as HTMLElement).focus();
    const order: string[] = [];
    for (let i = 0; i < 6; i += 1) {
      await userEvent.keyboard('{Tab}');
      const active = document.activeElement as HTMLElement;
      order.push(active.getAttribute('aria-label') ?? active.textContent ?? '');
    }
    expect(order).toEqual([
      'Release notes for v4.0.1 on GitHub',
      'Versions',
      'Copy Compose image tag',
      'Copy Images by digest',
      'Copy Helm upgrade by tag',
      'Copy Helm upgrade by digest',
    ]);
  });

  it('uses no animation, so reduced motion is respected', async () => {
    const screen = await setup({ ...valid, checking: true }).view();
    await expect.element(statusLine(screen)).toBeVisible();
    const root = screen.container;
    const animated = [root, ...root.querySelectorAll('*')].filter((el) => getComputedStyle(el).animationName !== 'none');
    expect(animated).toEqual([]);
  });

  it.each(['light', 'dark'] as const)('keeps its text readable in the %s theme', async (theme) => {
    setTheme(theme);
    const screen = await setup(valid).view();
    const line = statusLine(screen);
    await expect.element(line).toBeVisible();
    expect(textContrast(line.element())).toBeGreaterThanOrEqual(4.5);
    expect(textContrast(screen.getByText('TLD_IMAGE_TAG=v4.0.1').element())).toBeGreaterThanOrEqual(4.5);
  });
});
