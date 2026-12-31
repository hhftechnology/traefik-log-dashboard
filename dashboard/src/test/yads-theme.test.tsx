// A token sample page for the vendored YADS theme, rendered in a real browser
// with the app's stylesheet: the YADS font, semantic surface and content
// tokens in light and dark, and a few primitives. Parity screenshots against
// the YADS Storybook at the pinned commit are taken from this page.
import '@fontsource/inter/400.css';
import '@fontsource-variable/geist-mono';
import { describe, expect, it } from 'vitest';
import { render } from 'vitest-browser-react';
import { Badge } from '@/yads/components/Badge';
import { Button } from '@/yads/components/Button';
import { Card } from '@/yads/components/Card';
import { setTheme } from './theme';

function TokenSample() {
  return (
    <div data-testid="sample" className="bg-surface-canvas text-content-primary font-sans p-4">
      <Card data-testid="card">
        <p className="text-content-subtle">Synthetic requests in the last hour</p>
        <p className="font-mono">1,024</p>
        <Badge>Synthetic</Badge>
      </Card>
      <Button>Synthetic action</Button>
    </div>
  );
}

const style = (element: Element) => getComputedStyle(element);

describe('YADS theme', () => {
  it('renders the token sample with the YADS fonts and primitives', async () => {
    const screen = await render(<TokenSample />);

    await expect.element(screen.getByRole('button', { name: 'Synthetic action' })).toBeVisible();
    await expect.element(screen.getByText('Synthetic', { exact: true })).toBeVisible();
    expect(style(screen.getByTestId('sample').element()).fontFamily).toMatch(/^"?Inter"?/);
    expect(style(screen.getByText('1,024').element()).fontFamily).toMatch(/Geist Mono/);
  });

  it('switches the semantic surface and content tokens with the dark class', async () => {
    const screen = await render(<TokenSample />);
    const sample = screen.getByTestId('sample').element();
    const light = { background: style(sample).backgroundColor, color: style(sample).color };

    setTheme('dark');
    const dark = { background: style(sample).backgroundColor, color: style(sample).color };

    expect(light.background).not.toBe('rgba(0, 0, 0, 0)');
    expect(dark.background).not.toBe(light.background);
    expect(dark.color).not.toBe(light.color);
  });
});
