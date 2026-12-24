// Traffic rankings from the server's summaries. With 17 services and a
// display limit of 10, the card lists 10 services and an "Other" row whose
// count closes the total, and still says 17 services (#188, #21).
import { describe, expect, it, vi } from 'vitest';
import { render } from 'vitest-browser-react';
import { userEvent } from 'vitest/browser';
import { ApiError } from '@/api/client';
import { setTheme } from '@/test/theme';
import { textContrast } from '@/test/contrast';
import { serviceRequests, summaryData } from '@/test/summary-fixtures';
import { DEFAULT_RANGE, type SummaryState } from '@/hooks/useSummaries';
import TrafficSection from './TrafficSection';

function state(over: Partial<SummaryState> = {}): SummaryState {
  return { data: null, loading: false, error: null, reload: vi.fn(), ...over };
}

async function renderTraffic(summary: SummaryState, topItemsLimit = 10) {
  return render(<TrafficSection summary={summary} range={DEFAULT_RANGE} onRangeChange={vi.fn()} topItemsLimit={topItemsLimit} />);
}

function sum(from: number, to: number): number {
  let total = 0;
  for (let i = from; i < to; i++) total += serviceRequests(i);
  return total;
}

function servicesCard(screen: Awaited<ReturnType<typeof render>>) {
  return screen.getByRole('group', { name: 'Top Services' });
}

describe('TrafficSection', () => {
  it('lists the top 10 of 17 services and an Other row that closes the total', async () => {
    const data = summaryData({ services: 17 });
    const total = data.traffic.totals.requests!;
    const screen = await renderTraffic(state({ data }));
    const card = servicesCard(screen);

    await expect.element(card.getByTestId('ranking-summary')).toMatchTextContent(`${total.toLocaleString('en-US')} requests · 17 services`);
    const rows = card.getByRole('listitem').elements();
    expect(rows).toHaveLength(11); // 10 services and Other
    const other = card.getByTestId('ranking-other');
    await expect.element(other).toMatchTextContent('Other (7 services)');
    await expect.element(other).toMatchTextContent(sum(10, 17).toLocaleString('en-US'));

    const shown = rows.slice(0, 10).map((row) => Number(row.textContent!.replace(/^.*@docker/, '').replace(/,/g, '')));
    expect(shown.reduce((a, b) => a + b, 0) + sum(10, 17)).toBe(total);
  });

  it('keeps the total and the count when the display limit changes', async () => {
    const data = summaryData({ services: 17 });
    const screen = await renderTraffic(state({ data }), 5);
    const card = servicesCard(screen);
    await expect.element(card.getByTestId('ranking-summary')).toMatchTextContent('11,560 requests · 17 services');
    expect(card.getByRole('listitem').elements()).toHaveLength(6);
    await expect.element(card.getByTestId('ranking-other')).toMatchTextContent('Other (12 services)');
    await expect.element(card.getByTestId('ranking-other')).toMatchTextContent(sum(5, 17).toLocaleString('en-US'));
  });

  it('says "at least" when the server cut the list', async () => {
    const screen = await renderTraffic(state({ data: summaryData({ services: 120, cap: 100 }) }));
    const card = servicesCard(screen);
    await expect.element(card.getByTestId('ranking-summary')).toMatchTextContent('100+ services');
    await expect.element(card.getByTestId('ranking-other')).toMatchTextContent('Other (90+ services)');
  });

  it('shows the response mix from the exact 4xx and 5xx totals', async () => {
    const data = summaryData();
    const screen = await renderTraffic(state({ data }));
    const mix = screen.getByRole('group', { name: 'Response mix' });
    await expect.element(mix).toMatchTextContent(`${data.traffic.totals.errors5xx!.toLocaleString()} 5xx`);
    await expect.element(mix).toMatchTextContent('% successful');
  });

  it('shows loading before anything arrives', async () => {
    const screen = await renderTraffic(state({ loading: true }));
    await expect.element(screen.getByText('Loading summaries…')).toBeVisible();
    await expect.element(screen.getByRole('radiogroup', { name: 'Time range' })).toBeVisible();
  });

  it('shows an error with a way to try again', async () => {
    const reload = vi.fn();
    const screen = await renderTraffic(state({ error: new ApiError(500, { error: 'internal', message: 'x' }), reload }));
    await expect.element(screen.getByText('Couldn’t load the summaries')).toBeVisible();
    await userEvent.click(screen.getByRole('button', { name: 'Try again' }));
    expect(reload).toHaveBeenCalledOnce();
  });

  it('says when the user may not see the agent', async () => {
    const screen = await renderTraffic(state({ error: new ApiError(403, { error: 'forbidden', message: 'x' }) }));
    await expect.element(screen.getByText('You don’t have permission to see these metrics.')).toBeVisible();
    await expect.element(screen.getByRole('group', { name: 'Top Services' })).not.toBeInTheDocument();
  });

  it('shows unknown figures as unknown, never as zero', async () => {
    const screen = await renderTraffic(state({ data: summaryData({ missing: true }) }));
    const card = servicesCard(screen);
    await expect.element(card.getByText('Not known for this range yet')).toBeVisible();
    await expect.element(card.getByTestId('ranking-summary')).toMatchTextContent('Total not known');
    await expect.element(screen.getByRole('group', { name: 'Response mix' })).toMatchTextContent('Not known for this range yet.');
  });

  it('shows an empty range as empty', async () => {
    const screen = await renderTraffic(state({ data: summaryData({ services: 0 }) }));
    await expect.element(servicesCard(screen).getByText('No services in this range')).toBeVisible();
  });

  it('marks a range that is not fully summarized', async () => {
    const screen = await renderTraffic(state({ data: summaryData({ complete: false }) }));
    await expect.element(screen.getByText('Incomplete', { exact: true })).toBeVisible();
  });

  it.each(['light', 'dark'] as const)('keeps service names readable in the %s theme', async (theme) => {
    setTheme(theme);
    const screen = await renderTraffic(state({ data: summaryData() }));
    const name = screen.getByText('svc-00@docker', { exact: true });
    await expect.element(name).toBeVisible();
    expect(textContrast(name.element())).toBeGreaterThanOrEqual(4.5);
  });
});
