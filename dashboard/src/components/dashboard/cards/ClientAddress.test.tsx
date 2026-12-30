// A client address is shown in full (issue 232): every group of an IPv6 address
// is in the text, the accessible name and the tooltip, a long address wraps
// rather than being cut, and the copy button copies the whole value.
import { describe, expect, it, vi } from 'vitest';
import { render } from 'vitest-browser-react';
import { userEvent } from 'vitest/browser';
import { setTheme } from '@/test/theme';
import { textContrast } from '@/test/contrast';
import ClientAddress from './ClientAddress';

const LONG = '2001:db8:1:2:3:4:5:6';

describe('ClientAddress', () => {
  it('shows every group of an IPv6 address as selectable text', async () => {
    const screen = await render(<ClientAddress address={LONG} />);
    const text = screen.getByText(LONG, { exact: true });
    await expect.element(text).toBeVisible();
    await expect.element(text).toHaveAttribute('title', LONG);
    expect(text.element().textContent).toBe(LONG);
    expect(getComputedStyle(text.element()).userSelect).not.toBe('none');
  });

  it('wraps a long address in a narrow box instead of cutting it', async () => {
    const screen = await render(
      <div style={{ width: 80 }}>
        <ClientAddress address={LONG} copyable={false} />
      </div>,
    );
    const text = screen.getByText(LONG, { exact: true }).element() as HTMLElement;
    expect(text.textContent).toBe(LONG);
    expect(text.scrollWidth).toBeLessThanOrEqual(text.clientWidth + 1);
  });

  it('copies the whole address', async () => {
    const writeText = vi.fn().mockResolvedValue(undefined);
    // An own property shadows the browser's clipboard for this test only.
    Object.defineProperty(navigator, 'clipboard', { value: { writeText }, configurable: true });
    try {
      const screen = await render(<ClientAddress address={LONG} />);
      await userEvent.click(screen.getByRole('button', { name: `Copy ${LONG}` }));
      expect(writeText).toHaveBeenCalledWith(LONG);
      await expect.element(screen.getByRole('button', { name: `Copied ${LONG}` })).toBeVisible();
    } finally {
      Reflect.deleteProperty(navigator, 'clipboard');
    }
  });

  it('shows an IPv4 address unchanged', async () => {
    const screen = await render(<ClientAddress address="192.0.2.10" copyable={false} />);
    await expect.element(screen.getByText('192.0.2.10', { exact: true })).toBeVisible();
    expect(screen.getByRole('button').elements()).toHaveLength(0);
  });

  it.each(['light', 'dark'] as const)('keeps the address readable in the %s theme', async (theme) => {
    setTheme(theme);
    const screen = await render(<ClientAddress address={LONG} />);
    const text = screen.getByText(LONG, { exact: true });
    await expect.element(text).toBeVisible();
    expect(textContrast(text.element())).toBeGreaterThanOrEqual(4.5);
    setTheme('light');
  });
});
