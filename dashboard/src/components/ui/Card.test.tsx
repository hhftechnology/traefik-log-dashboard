import { describe, expect, it } from 'vitest';
import { render } from 'vitest-browser-react';
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from './Card';

describe('Card', () => {
  it('renders its title, description and content in a real browser', async () => {
    const screen = await render(
      <Card data-testid="card">
        <CardHeader>
          <CardTitle>Requests</CardTitle>
          <CardDescription>Synthetic traffic in the last hour</CardDescription>
        </CardHeader>
        <CardContent>1,024</CardContent>
      </Card>,
    );

    await expect.element(screen.getByText('Requests')).toBeVisible();
    await expect.element(screen.getByText('Synthetic traffic in the last hour')).toBeVisible();
    await expect.element(screen.getByText('1,024')).toBeVisible();
    // Proves this runs in a browser with layout, not in a DOM emulation.
    const card = screen.getByTestId('card').element();
    expect(card.getBoundingClientRect().width).toBeGreaterThan(0);
  });

  it('passes extra class names through to the element', async () => {
    const screen = await render(<Card data-testid="card" className="synthetic-extra" />);

    await expect.element(screen.getByTestId('card')).toHaveClass('synthetic-extra');
    await expect.element(screen.getByTestId('card')).toHaveClass('rounded-lg');
  });
});
