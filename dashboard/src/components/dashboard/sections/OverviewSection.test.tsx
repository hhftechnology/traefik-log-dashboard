// Overview figures come from the server's summaries: totals, error rate,
// latency, bytes (#19) and active services (#188). Unknown figures read as
// missing, never zero, and an incomplete range is marked.
import { describe, expect, it, vi } from 'vitest';
import { render } from 'vitest-browser-react';
import { userEvent } from 'vitest/browser';
import { ApiError } from '@/api/client';
import { setTheme } from '@/test/theme';
import { textContrast } from '@/test/contrast';
import { summaryData } from '@/test/summary-fixtures';
import { DEFAULT_RANGE, type SummaryState } from '@/hooks/useSummaries';
import OverviewSection from './OverviewSection';

function state(over: Partial<SummaryState> = {}): SummaryState {
  return { data: null, loading: false, error: null, reload: vi.fn(), ...over };
}

async function renderOverview(summary: SummaryState, onRangeChange = vi.fn()) {
  return render(<OverviewSection summary={summary} range={DEFAULT_RANGE} onRangeChange={onRangeChange} topItemsLimit={10} />);
}

function kpi(screen: Awaited<ReturnType<typeof render>>, title: string) {
  return screen.getByRole('group', { name: title, exact: true });
}

describe('OverviewSection', () => {
  it('shows the server totals and 17 active services', async () => {
    const data = summaryData({ services: 17 });
    const screen = await renderOverview(state({ data }));
    await expect.element(kpi(screen, 'Requests')).toMatchTextContent('11,560');
    await expect.element(kpi(screen, 'Active services')).toMatchTextContent('17');
    await expect.element(kpi(screen, 'Error rate')).toMatchTextContent('4.5%');
    await expect.element(kpi(screen, 'Latency p95')).toMatchTextContent('180 ms');
    await expect.element(kpi(screen, 'Latency p95')).toMatchTextContent('p50 38 ms · p99 420 ms');
    await expect.element(kpi(screen, 'Bytes sent')).toMatchTextContent('70 MB');
    await expect.element(screen.getByText('Incomplete', { exact: true })).not.toBeInTheDocument();
  });

  it('shows the range and the bytes sent in the header (#19)', async () => {
    const screen = await renderOverview(state({ data: summaryData() }));
    const header = screen.getByTestId('time-range');
    await expect.element(header).toMatchTextContent('70 MB sent');
    await expect.element(header).toMatchTextContent('from minute summaries');
    await expect.element(header).toMatchTextContent(' to ');
  });

  it('marks an incomplete range and leaves unsummarized intervals as gaps', async () => {
    const screen = await renderOverview(state({ data: summaryData({ complete: false }) }));
    await expect.element(kpi(screen, 'Requests')).toMatchTextContent('Incomplete');
    await expect.element(screen.getByTestId('chart-summary').first()).toMatchTextContent(/incomplete|gap|no data/i);
  });

  it('shows missing figures as missing, never as zero', async () => {
    const screen = await renderOverview(state({ data: summaryData({ missing: true }) }));
    await expect.element(kpi(screen, 'Requests')).toMatchTextContent('No data');
    await expect.element(kpi(screen, 'Requests')).toMatchTextContent('No summaries cover this range yet');
    await expect.element(kpi(screen, 'Error rate')).toMatchTextContent('No data');
    await expect.element(kpi(screen, 'Latency p95')).toMatchTextContent('—');
    await expect.element(kpi(screen, 'Bytes sent')).toMatchTextContent('Unknown');
    await expect.element(screen.getByText('No status codes summarized for this range yet.')).toBeVisible();
  });

  it('shows an empty range as zero requests', async () => {
    const screen = await renderOverview(state({ data: summaryData({ services: 0 }) }));
    await expect.element(kpi(screen, 'Requests')).toMatchTextContent('0');
    await expect.element(kpi(screen, 'Error rate')).toMatchTextContent('0%');
    await expect.element(kpi(screen, 'Active services')).toMatchTextContent('0');
  });

  it('shows agent status and signals from the summaries', async () => {
    const screen = await renderOverview(state({ data: summaryData() }));
    await expect.element(screen.getByRole('group', { name: 'Agents' })).toMatchTextContent('1 Offline');
    await expect.element(screen.getByRole('group', { name: 'Active signals' })).toMatchTextContent('1 of 2 agents offline');
  });

  it('shows loading, then an error with a way to try again', async () => {
    const loading = await renderOverview(state({ loading: true }));
    await expect.element(loading.getByText('Loading summaries…')).toBeVisible();
    await loading.unmount();

    const reload = vi.fn();
    const failed = await renderOverview(state({ error: new ApiError(0, null), reload }));
    await expect.element(failed.getByText('Couldn’t load the summaries')).toBeVisible();
    await userEvent.click(failed.getByRole('button', { name: 'Try again' }));
    expect(reload).toHaveBeenCalledOnce();
  });

  it('says when the user may not see the agent', async () => {
    const screen = await renderOverview(state({ error: new ApiError(403, { error: 'forbidden', message: 'x' }) }));
    await expect.element(screen.getByText('You don’t have permission to see these metrics.')).toBeVisible();
    await expect.element(screen.getByRole('group', { name: 'Requests' })).not.toBeInTheDocument();
  });

  it('changes the range from the header', async () => {
    const onRangeChange = vi.fn();
    const screen = await renderOverview(state({ data: summaryData() }), onRangeChange);
    await userEvent.click(screen.getByRole('radio', { name: '24 hours' }));
    expect(onRangeChange).toHaveBeenCalledWith({ kind: 'preset', preset: '24h' });
  });

  it.each(['light', 'dark'] as const)('keeps the totals readable in the %s theme', async (theme) => {
    setTheme(theme);
    const screen = await renderOverview(state({ data: summaryData() }));
    const value = kpi(screen, 'Requests').getByText('11,560', { exact: true });
    await expect.element(value).toBeVisible();
    expect(textContrast(value.element())).toBeGreaterThanOrEqual(3);
  });
});
