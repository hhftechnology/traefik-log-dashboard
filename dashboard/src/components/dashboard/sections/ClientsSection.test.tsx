// The clients section ranks user agents, countries and hosts from the
// server's summaries, each list closing the range's total, and lists the
// client addresses of the live records in full (issue 232).
import { describe, expect, it, vi } from 'vitest';
import { render } from 'vitest-browser-react';
import { userEvent } from 'vitest/browser';
import { ApiError } from '@/api/client';
import { setTheme } from '@/test/theme';
import { textContrast } from '@/test/contrast';
import { clientMetrics } from '@/test/geography-fixtures';
import { summaryData } from '@/test/summary-fixtures';
import { DEFAULT_RANGE, type SummaryState } from '@/hooks/useSummaries';
import type { ClientMetricsState } from '@/hooks/useClientMetrics';
import ClientsSection from './ClientsSection';

function clients(over: Partial<ClientMetricsState> = {}): ClientMetricsState {
  return { data: null, loading: false, error: null, reload: vi.fn(), ...over };
}

const summary: SummaryState = { data: summaryData(), loading: false, error: null, reload: vi.fn() };

const LIVE = [
  { ClientHost: '2001:db8:1:2:3:4:5:6', ClientAddr: '' },
  { ClientHost: '', ClientAddr: '[2001:db8::1]:443' },
  { ClientHost: '', ClientAddr: '192.0.2.10:51234' },
  { ClientHost: '', ClientAddr: '192.0.2.10:51235' },
  { ClientHost: '10.0.0.5', ClientAddr: '10.0.0.5:40000' },
  { ClientHost: 'client.example.test', ClientAddr: '' },
];

function renderClients(state: ClientMetricsState, liveLogs = LIVE, topItemsLimit = 10) {
  return render(
    <ClientsSection clients={state} summary={summary} range={DEFAULT_RANGE} onRangeChange={vi.fn()} topItemsLimit={topItemsLimit} liveLogs={liveLogs} />,
  );
}

describe('ClientsSection', () => {
  it('ranks user agents and countries from the server, each closing the total', async () => {
    const screen = await renderClients(clients({ data: clientMetrics() }));
    await expect.element(screen.getByRole('group', { name: 'Requests in range' })).toMatchTextContent('23');
    await expect.element(screen.getByRole('group', { name: 'Distinct clients' })).toMatchTextContent('Not counted');
    const agents = screen.getByRole('group', { name: 'User Agents' });
    await expect.element(agents.getByTestId('ranking-summary')).toMatchTextContent('23 requests · 3 user agents');
    const countries = screen.getByRole('group', { name: 'Countries' });
    await expect.element(countries.getByText('Germany (DE)', { exact: true })).toBeVisible();
    await expect.element(countries.getByText('Private network', { exact: true })).toBeVisible();
    await expect.element(countries.getByText('Unknown location', { exact: true })).toBeVisible();
    await expect.element(countries.getByTestId('ranking-summary')).toMatchTextContent('23 requests');
  });

  it('ranks hosts from the traffic summary', async () => {
    const screen = await renderClients(clients({ data: clientMetrics() }));
    await expect.element(screen.getByRole('group', { name: 'Hosts' })).toBeVisible();
  });

  it('lists live client addresses in full and says where they come from (issue 232)', async () => {
    const screen = await renderClients(clients({ data: clientMetrics() }));
    const card = screen.getByRole('group', { name: 'Client addresses' });
    await expect.element(card.getByTestId('client-addresses-summary')).toMatchTextContent('Counted from the 6 records loaded in this browser');
    await expect.element(card.getByText('2001:db8:1:2:3:4:5:6', { exact: true })).toBeVisible();
    await expect.element(card.getByText('2001:db8::1', { exact: true })).toBeVisible();
    await expect.element(card.getByText('192.0.2.10', { exact: true })).toBeVisible();
    await expect.element(card.getByText('No IP address', { exact: true })).toBeVisible();
    expect(card.getByText('2001:db8:1:2:3:4:5', { exact: true }).elements()).toHaveLength(0);
    await expect.element(card.getByRole('row', { name: /192\.0\.2\.10/ })).toMatchTextContent('2');
  });

  it('keeps addresses past the display limit in an Other row', async () => {
    const screen = await renderClients(clients({ data: clientMetrics() }), LIVE, 2);
    await expect.element(screen.getByRole('row', { name: /Other \(2 addresses\)/ })).toBeVisible();
  });

  it('shows the live addresses while the server answer loads', async () => {
    const screen = await renderClients(clients({ loading: true }));
    await expect.element(screen.getByText('Loading summaries…')).toBeVisible();
    await expect.element(screen.getByText('2001:db8:1:2:3:4:5:6', { exact: true })).toBeVisible();
  });

  it('shows an error with a way to try again', async () => {
    const reload = vi.fn();
    const screen = await renderClients(clients({ error: new ApiError(500, { error: 'internal', message: 'x' }), reload }));
    await expect.element(screen.getByText('Couldn’t load the summaries')).toBeVisible();
    await userEvent.click(screen.getByRole('button', { name: 'Try again' }));
    expect(reload).toHaveBeenCalledOnce();
  });

  it('says when the user may not see the agent', async () => {
    const screen = await renderClients(clients({ error: new ApiError(403, { error: 'forbidden', message: 'x' }) }));
    await expect.element(screen.getByText('You don’t have permission to see these metrics.')).toBeVisible();
    expect(screen.getByRole('group', { name: 'User Agents' }).elements()).toHaveLength(0);
  });

  it('shows unknown totals as unknown and no records as empty', async () => {
    const missing = clientMetrics({
      totals: { requests: null, uniqueClients: null },
      top: {
        clientIps: { items: [], otherRequests: null },
        userAgents: { items: [], otherRequests: null },
        countries: { items: [], otherRequests: null },
      },
    });
    const screen = await renderClients(clients({ data: missing }), []);
    await expect.element(screen.getByRole('group', { name: 'Requests in range' })).toMatchTextContent('Not known');
    await expect.element(screen.getByRole('group', { name: 'User Agents' }).getByText('Not known for this range yet')).toBeVisible();
    await expect.element(screen.getByText('No records loaded yet')).toBeVisible();
  });

  it.each(['light', 'dark'] as const)('keeps addresses and rankings readable in the %s theme', async (theme) => {
    setTheme(theme);
    const screen = await renderClients(clients({ data: clientMetrics() }));
    const address = screen.getByText('2001:db8:1:2:3:4:5:6', { exact: true });
    await expect.element(address).toBeVisible();
    expect(textContrast(address.element())).toBeGreaterThanOrEqual(4.5);
    const agent = screen.getByText('Chrome', { exact: true });
    expect(textContrast(agent.element())).toBeGreaterThanOrEqual(4.5);
    setTheme('light');
  });
});
