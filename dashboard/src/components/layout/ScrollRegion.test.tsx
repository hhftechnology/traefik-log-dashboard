import { describe, expect, it } from 'vitest';
import { render } from 'vitest-browser-react';
import { userEvent } from 'vitest/browser';
import { setTheme } from '@/test/theme';
import { ScrollRegion } from './ScrollRegion';

function Sample({ label }: { label?: string }) {
  return (
    <div className="bg-surface-canvas p-4">
      <button type="button">before</button>
      <ScrollRegion label={label} className="h-20" data-testid="region">
        {Array.from({ length: 40 }, (_, i) => (
          <p key={i}>Synthetic row {i + 1}</p>
        ))}
      </ScrollRegion>
    </div>
  );
}

describe('ScrollRegion', () => {
  it('is a named region that overflows and scrolls natively', async () => {
    const screen = await render(<Sample label="Synthetic routes" />);
    const region = screen.getByRole('region', { name: 'Synthetic routes' });

    await expect.element(region).toBeVisible();
    const element = region.element() as HTMLElement;
    expect(element.scrollHeight).toBeGreaterThan(element.clientHeight);
    expect(getComputedStyle(element).overflowY).toBe('auto');
  });

  it('takes keyboard focus with a visible ring so keyboard users can scroll it', async () => {
    const screen = await render(<Sample label="Synthetic routes" />);
    await userEvent.click(screen.getByRole('button', { name: 'before' }));
    await userEvent.keyboard('{Tab}');

    const element = screen.getByTestId('region').element() as HTMLElement;
    expect(document.activeElement).toBe(element);
    expect(getComputedStyle(element).boxShadow).not.toBe('none');

    await userEvent.keyboard('{PageDown}');
    await expect.poll(() => element.scrollTop).toBeGreaterThan(0);
  });

  it('has no region role without a label', async () => {
    const screen = await render(<Sample />);
    expect(screen.getByTestId('region').element().getAttribute('role')).toBeNull();
  });

  it.each(['light', 'dark'] as const)('renders its content in the %s theme', async (theme) => {
    setTheme(theme);
    const screen = await render(<Sample label="Synthetic routes" />);
    await expect.element(screen.getByText('Synthetic row 1', { exact: true })).toBeVisible();
  });
});
