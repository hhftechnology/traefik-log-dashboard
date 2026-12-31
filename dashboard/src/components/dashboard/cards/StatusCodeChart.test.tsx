// Status classes from a status fixture with every class 1xx to 5xx and two
// unknown statuses: the bars, the table view and the stated total all equal
// the API total, unknown statuses included (#188). Each class keeps its
// fixed status hue, and an unknown error rate is "No data", not 0%.
import { describe, expect, it } from 'vitest';
import { render } from 'vitest-browser-react';
import { userEvent } from 'vitest/browser';
import statuses from '@/test/fixtures/breakdown/statuses.json';
import { summaryData } from '@/test/summary-fixtures';
import { statusBreakdown } from '@/utils/summary-figures';
import type { SummaryData } from '@/hooks/useSummaries';
import StatusCodeChart from './StatusCodeChart';

const num = (text: string | null | undefined) => Number((text ?? '').replace(/[^0-9]/g, ''));

function fixture(): SummaryData {
  const base = summaryData();
  return {
    ...base,
    traffic: {
      ...base.traffic,
      totals: { ...base.traffic.totals, ...statuses.totals },
      top: { ...base.traffic.top, statuses: statuses.statuses },
    },
  };
}

describe('StatusCodeChart', () => {
  it('lists every class with unknown statuses and adds up to the API total', async () => {
    const breakdown = statusBreakdown(fixture())!;
    const screen = await render(<StatusCodeChart breakdown={breakdown} errorRate={8.54} />);
    const card = screen.getByRole('group', { name: 'Status codes' });
    await expect.element(card.getByTestId('status-total')).toMatchTextContent('9,600 requests');

    const items = card.getByRole('listitem').elements();
    const shown = items.map((li) => li.textContent ?? '');
    expect(shown.map((t) => t.replace(/[\d,]+$/, ''))).toEqual([
      '1xx Informational',
      '2xx Success',
      '3xx Redirect',
      '4xx Client error',
      '5xx Server error',
      'Unknown status',
    ]);
    const counts = shown.map((t) => num(t.match(/[\d,]+$/)?.[0]));
    expect(counts).toEqual([40, 7800, 900, 700, 120, 40]);
    expect(counts.reduce((a, b) => a + b, 0)).toBe(statuses.totals.requests);
    await expect.element(card.getByTestId('status-error-rate')).toHaveTextContent('8.54%');
  });

  it('paints each class in its status hue', async () => {
    const screen = await render(<StatusCodeChart breakdown={statusBreakdown(fixture())!} errorRate={1} />);
    const fills = [...screen.getByRole('list').element().querySelectorAll<HTMLElement>('[data-bar-fill]')].map((el) => el.getAttribute('style') ?? '');
    expect(fills[1]).toContain('--success');
    expect(fills[2]).toContain('--info');
    expect(fills[3]).toContain('--warning');
    expect(fills[4]).toContain('--content-danger');
    expect(fills[5]).toContain('--content-subtle');
  });

  it('has a table view with shares and the total', async () => {
    const screen = await render(<StatusCodeChart breakdown={statusBreakdown(fixture())!} errorRate={1} />);
    await userEvent.click(screen.getByRole('radio', { name: 'Table' }));
    const rows = screen.getByTestId('status-table').getByRole('row').elements().slice(1);
    const cells = rows.map((tr) => [...tr.querySelectorAll('th, td')].map((c) => c.textContent?.trim() ?? ''));
    expect(cells.at(-1)).toEqual(['Total', '9,600', '100.0%']);
    expect(cells.find((c) => c[0] === 'Unknown status')).toEqual(['Unknown status', '40', '0.4%']);
    expect(cells.slice(0, -1).reduce((a, c) => a + num(c[1]), 0)).toBe(9600);
  });

  it('shows the requests the server did not itemize instead of dropping them', async () => {
    const data = fixture();
    data.traffic.top.statuses = { items: [{ key: '200', requests: 7000 }], otherRequests: 2600 };
    const screen = await render(<StatusCodeChart breakdown={statusBreakdown(data)!} errorRate={null} />);
    await expect.element(screen.getByTestId('status-total')).toMatchTextContent('didn’t itemize every status');
    await expect.element(screen.getByRole('list')).toMatchTextContent('Not itemized by the server1,780');
    await expect.element(screen.getByTestId('status-error-rate')).toHaveTextContent('No data');
  });
});
