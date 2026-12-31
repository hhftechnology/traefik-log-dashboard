// A KPI card shows its figure, a marker when the server flags the figure as
// incomplete or estimated, and a sparkline only when it has one.
import { describe, expect, it } from 'vitest';
import { render } from 'vitest-browser-react';
import { Activity } from 'lucide-react';
import { setTheme } from '@/test/theme';
import { textContrast } from '@/test/contrast';
import KpiCard from './KpiCard';

describe('KpiCard', () => {
  it('shows a populated figure and its description', async () => {
    const screen = await render(<KpiCard title="Requests" value="11,560" description="3.21 req/s" icon={Activity} sparklineData={[1, 3, 2, 4]} />);
    const card = screen.getByRole('group', { name: 'Requests' });
    await expect.element(card).toMatchTextContent('11,560');
    await expect.element(card).toMatchTextContent('3.21 req/s');
    await expect.element(card.getByText('Incomplete')).not.toBeInTheDocument();
  });

  it('marks an incomplete figure', async () => {
    const screen = await render(<KpiCard title="Requests" value="9,000" icon={Activity} marker="incomplete" />);
    const marker = screen.getByText('Incomplete', { exact: true });
    await expect.element(marker).toBeVisible();
    await expect.element(marker).toHaveAttribute('title', expect.stringContaining('summarized yet'));
  });

  it('marks an estimate', async () => {
    const screen = await render(<KpiCard title="Active services" value="100+" icon={Activity} marker="estimate" />);
    await expect.element(screen.getByText('Estimate', { exact: true })).toBeVisible();
  });

  it('shows a missing figure as text, without a sparkline', async () => {
    const screen = await render(<KpiCard title="Requests" value="No data" description="No summaries cover this range yet" icon={Activity} />);
    await expect.element(screen.getByText('No data')).toBeVisible();
    expect(screen.container.querySelector('svg.recharts-surface')).toBeNull();
  });

  it.each(['light', 'dark'] as const)('keeps the title readable in the %s theme', async (theme) => {
    setTheme(theme);
    const screen = await render(<KpiCard title="Requests" value="1" icon={Activity} />);
    expect(textContrast(screen.getByText('Requests', { exact: true }).element())).toBeGreaterThanOrEqual(4.5);
  });
});
