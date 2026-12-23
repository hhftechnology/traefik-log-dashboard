import { describe, expect, it } from 'vitest';
import { render } from 'vitest-browser-react';
import { setTheme } from '@/test/theme';
import { AppStoreIcon, DiscordIcon, PlayStoreIcon } from './BrandIcons';

const marks = [
  ['Discord', DiscordIcon],
  ['Google Play', PlayStoreIcon],
  ['App Store', AppStoreIcon],
] as const;

const cases = marks.flatMap(([name, Mark]) => (['light', 'dark'] as const).map((theme) => [name, Mark, theme] as const));

describe('BrandIcons', () => {
  it.each(cases)('draws the %s mark decoratively in the current text color', async (_name, Mark, theme) => {
    setTheme(theme);
    const screen = await render(
      <span className="text-content-primary" data-testid="label">
        <Mark data-testid="mark" className="h-4 w-4" />
      </span>,
    );
    const mark = screen.getByTestId('mark').element();
    expect(mark.getAttribute('aria-hidden')).toBe('true');
    expect(getComputedStyle(mark).fill).toBe(getComputedStyle(screen.getByTestId('label').element()).color);
    expect(mark.getBoundingClientRect().width).toBeGreaterThan(0);
  });
});
