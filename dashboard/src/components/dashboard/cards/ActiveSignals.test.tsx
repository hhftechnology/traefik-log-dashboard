// Signals come from the server's summaries only: agents down, error and
// latency levels, alerts and a range that isn't fully summarized.
import { describe, expect, it } from 'vitest';
import { render } from 'vitest-browser-react';
import { setTheme } from '@/test/theme';
import { textContrast } from '@/test/contrast';
import { summaryData } from '@/test/summary-fixtures';
import ActiveSignals, { deriveSignals } from './ActiveSignals';

describe('deriveSignals', () => {
  it('names offline agents and nothing else for a healthy range', () => {
    const signals = deriveSignals(summaryData());
    expect(signals.map((s) => s.id)).toEqual(['agents-offline']);
    expect(signals[0]).toMatchObject({ title: '1 of 2 agents offline', severity: 'critical' });
  });

  it('flags server errors, slow answers, alerts and an incomplete range', () => {
    const data = summaryData({ complete: false });
    data.overview.requests = { total: 1000, errors4xx: 150, errors5xx: 80 };
    data.overview.latency.p95Ms = 1500;
    data.overview.alerts.triggered = 2;
    const ids = deriveSignals(data).map((s) => s.id);
    expect(ids).toEqual(['agents-offline', 'errors-5xx', 'errors-4xx', 'latency-p95', 'alerts', 'incomplete']);
  });

  it('says nothing about errors when the totals are unknown', () => {
    const ids = deriveSignals(summaryData({ missing: true })).map((s) => s.id);
    expect(ids).toEqual(['incomplete']);
  });
});

describe('ActiveSignals', () => {
  it('shows "all systems normal" without signals', async () => {
    const screen = await render(<ActiveSignals signals={[]} />);
    await expect.element(screen.getByText('All systems normal')).toBeVisible();
  });

  it('lists signals with their severity for screen readers', async () => {
    const screen = await render(<ActiveSignals signals={deriveSignals(summaryData())} />);
    const card = screen.getByRole('group', { name: 'Active signals' });
    await expect.element(card.getByRole('listitem')).toMatchTextContent('Critical: 1 of 2 agents offline');
  });

  it.each(['light', 'dark'] as const)('keeps signal titles readable in the %s theme', async (theme) => {
    setTheme(theme);
    const screen = await render(<ActiveSignals signals={deriveSignals(summaryData())} />);
    const title = screen.getByRole('listitem').element().querySelector('p')!;
    expect(title.textContent).toContain('1 of 2 agents offline');
    expect(textContrast(title)).toBeGreaterThanOrEqual(4.5);
  });
});
