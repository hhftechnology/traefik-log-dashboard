import { useState } from 'react';
import { describe, expect, it } from 'vitest';
import { render } from 'vitest-browser-react';
import { userEvent } from 'vitest/browser';
import { setTheme } from '@/test/theme';
import { textContrast } from '@/test/contrast';
import type { TraefikLog } from '@/utils/types';
import LogDetailSheet from './LogDetailSheet';

const log = {
  RequestMethod: 'GET',
  RequestPath: '/synthetic/path',
  RequestHost: 'app.example.com',
  DownstreamStatus: 503,
  Duration: 2_500_000,
  ServiceName: 'synthetic-service',
  ClientAddr: '192.0.2.10:52100',
  StartUTC: '2026-12-23T12:00:00Z',
} as unknown as TraefikLog;

function Harness() {
  const [open, setOpen] = useState(false);
  return (
    <div className="bg-surface-canvas p-4">
      <button type="button" onClick={() => setOpen(true)}>
        open details
      </button>
      <span>{open ? 'is open' : 'is closed'}</span>
      <LogDetailSheet log={log} open={open} onOpenChange={setOpen} />
    </div>
  );
}

describe('LogDetailSheet on YADS Drawer', () => {
  it('renders nothing without a log', async () => {
    const screen = await render(<LogDetailSheet log={null} open onOpenChange={() => {}} />);
    expect(screen.container.textContent).toBe('');
  });

  it('opens as a named dialog with the request fields and closes from the keyboard', async () => {
    const screen = await render(<Harness />);
    await userEvent.click(screen.getByRole('button', { name: 'open details' }));

    const dialog = screen.getByRole('dialog', { name: 'GET 503' });
    await expect.element(dialog).toBeVisible();
    await expect.element(dialog.getByText('/synthetic/path').first()).toBeVisible();
    await expect.element(dialog.getByText('synthetic-service')).toBeVisible();
    await expect.element(dialog.getByText('2.5ms').first()).toBeVisible();

    await userEvent.keyboard('{Escape}');
    await expect.element(screen.getByText('is closed')).toBeVisible();
    await expect.element(screen.getByRole('dialog')).not.toBeInTheDocument();
  });

  it('closes from its close button', async () => {
    const screen = await render(<Harness />);
    await userEvent.click(screen.getByRole('button', { name: 'open details' }));
    await userEvent.click(screen.getByRole('button', { name: 'Close' }));
    await expect.element(screen.getByText('is closed')).toBeVisible();
  });

  it.each(['light', 'dark'] as const)('keeps labels and values readable in the %s theme', async (theme) => {
    setTheme(theme);
    const screen = await render(<Harness />);
    await userEvent.click(screen.getByRole('button', { name: 'open details' }));
    const dialog = screen.getByRole('dialog');
    await expect.element(dialog).toBeVisible();

    expect(textContrast(dialog.getByText('Service', { exact: true }).first().element())).toBeGreaterThanOrEqual(4.5);
    expect(textContrast(dialog.getByText('synthetic-service').element())).toBeGreaterThanOrEqual(4.5);
  });
});
