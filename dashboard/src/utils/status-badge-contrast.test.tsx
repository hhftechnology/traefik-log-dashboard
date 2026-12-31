// The status hues from status-badge.ts, rendered as YADS Badges in a real
// browser: every hue the dashboard uses stays readable in both themes
// (#79, discussion #105: dark mode).
import { describe, expect, it } from 'vitest';
import { render } from 'vitest-browser-react';
import { Badge } from '@/yads/components/Badge';
import { setTheme } from '@/test/theme';
import { contrastRatio } from '@/test/contrast';
import { httpMethodHue, httpStatusHue, TONE_HUE } from './status-badge';

const hues = [
  ...new Set([
    ...Object.values(TONE_HUE),
    ...['GET', 'POST', 'PUT', 'PATCH', 'DELETE', 'HEAD'].map(httpMethodHue),
    ...[100, 200, 301, 404, 500].map(httpStatusHue),
  ]),
];

describe('status badges', () => {
  it.each(['light', 'dark'] as const)('keep every dashboard hue at 4.5:1 or better in the %s theme', async (theme) => {
    setTheme(theme);
    const screen = await render(
      <div className="bg-surface-canvas flex flex-wrap gap-2 p-4">
        {hues.map((hue) => (
          <Badge key={hue} color={hue} data-testid={hue}>
            {hue} 200
          </Badge>
        ))}
      </div>,
    );

    for (const hue of hues) {
      const badge = screen.getByTestId(hue).element();
      const style = getComputedStyle(badge);
      expect(contrastRatio(style.color, style.backgroundColor), hue).toBeGreaterThanOrEqual(4.5);
    }
  });

  it('is not interactive and names its status in text', async () => {
    const screen = await render(<Badge color={httpStatusHue(503)}>503</Badge>);
    const badge = screen.getByText('503');
    await expect.element(badge).toBeVisible();
    expect(badge.element().tabIndex).toBe(-1);
    expect(badge.element().tagName).toBe('SPAN');
  });
});
