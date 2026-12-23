import { describe, expect, it } from 'vitest';
import { render } from 'vitest-browser-react';
import { setTheme } from '@/test/theme';
import { textContrast } from '@/test/contrast';
import { Card, CardContent, CardDescription, CardFooter, CardHeader, CardTitle } from './SectionCard';

function Sample() {
  return (
    <div className="bg-surface-canvas p-4">
      <Card data-testid="card">
        <CardHeader>
          <CardTitle>Requests</CardTitle>
          <CardDescription>Synthetic traffic in the last hour</CardDescription>
        </CardHeader>
        <CardContent>1,024</CardContent>
        <CardFooter>Updated now</CardFooter>
      </Card>
    </div>
  );
}

describe('SectionCard', () => {
  it('renders the title as a heading with its description, content and footer', async () => {
    const screen = await render(<Sample />);

    await expect.element(screen.getByRole('heading', { level: 3, name: 'Requests' })).toBeVisible();
    await expect.element(screen.getByText('Synthetic traffic in the last hour')).toBeVisible();
    await expect.element(screen.getByText('1,024')).toBeVisible();
    await expect.element(screen.getByText('Updated now')).toBeVisible();
    expect(screen.getByTestId('card').element().getBoundingClientRect().width).toBeGreaterThan(0);
  });

  it('passes extra class names through to the YADS card surface', async () => {
    const screen = await render(<Card data-testid="card" className="synthetic-extra" />);
    const card = screen.getByTestId('card');

    await expect.element(card).toHaveClass('synthetic-extra');
    await expect.element(card).toHaveClass('bg-surface-background-primary');
  });

  it.each(['light', 'dark'] as const)('keeps title and description readable in the %s theme', async (theme) => {
    setTheme(theme);
    const screen = await render(<Sample />);

    expect(textContrast(screen.getByText('Requests').element())).toBeGreaterThanOrEqual(4.5);
    expect(textContrast(screen.getByText('Synthetic traffic in the last hour').element())).toBeGreaterThanOrEqual(4.5);
  });
});
