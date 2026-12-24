// The response-time meters show p50, p95 and p99 exactly as the API's
// distribution fields give them (never an average of anything), with the
// value always written out in ms; a missing percentile is "No data", never
// 0 ms. The meters expose their values, the table view shows the same
// figures, and nothing animates.
import { describe, expect, it } from 'vitest';
import { render } from 'vitest-browser-react';
import { userEvent } from 'vitest/browser';
import ResponseTimeGauge from './ResponseTimeGauge';

const api = { p50Ms: 38, p95Ms: 180, p99Ms: 420, averageMs: 61 };

describe('ResponseTimeGauge', () => {
  it('shows the API percentiles as they are, in ms', async () => {
    const screen = await render(<ResponseTimeGauge latency={api} />);
    const values = screen.getByTestId('meter-value').elements().map((el) => el.textContent);
    expect(values).toEqual(['38 ms', '180 ms', '420 ms']);
    await expect.element(screen.getByTestId('latency-mean')).toHaveTextContent('Mean 61 ms');
    // Not the mean of the percentiles, not the mean of anything.
    expect(values).not.toContain(`${Math.round((38 + 180 + 420) / 3)} ms`);
  });

  it('gives each percentile a meter with its value, scale and status', async () => {
    const screen = await render(<ResponseTimeGauge latency={api} />);
    const meters = screen.getByRole('meter').elements();
    expect(meters.map((m) => m.getAttribute('aria-valuenow'))).toEqual(['38', '180', '420']);
    expect(meters.every((m) => m.getAttribute('aria-valuemax') === '1000')).toBe(true);
    expect(meters[2].getAttribute('aria-valuetext')).toBe('420 ms, At or above 200 ms');
    expect(meters.map((m) => m.querySelector('[data-tone]')?.getAttribute('data-tone'))).toEqual(['success', 'success', 'warning']);
  });

  it('shows missing percentiles as No data, never 0 ms', async () => {
    const screen = await render(<ResponseTimeGauge latency={{ p50Ms: null, p95Ms: null, p99Ms: null, averageMs: null }} />);
    const values = screen.getByTestId('meter-value').elements().map((el) => el.textContent);
    expect(values).toEqual(['No data', 'No data', 'No data']);
    expect(screen.getByRole('meter').elements()).toHaveLength(0);
    await expect.element(screen.getByRole('group', { name: 'Response time percentiles', exact: true })).not.toMatchTextContent('0 ms');
    await expect.element(screen.getByText(/Duration is unavailable/)).toBeVisible();
  });

  it('shows one missing percentile as No data beside the known ones', async () => {
    const screen = await render(<ResponseTimeGauge latency={{ ...api, p99Ms: null }} />);
    const values = screen.getByTestId('meter-value').elements().map((el) => el.textContent);
    expect(values).toEqual(['38 ms', '180 ms', 'No data']);
    await expect.element(screen.getByTestId('latency-summary')).toMatchTextContent('p99 no data');
  });

  it('has a table view of the same figures', async () => {
    const screen = await render(<ResponseTimeGauge latency={{ ...api, p50Ms: null }} />);
    await userEvent.click(screen.getByRole('radio', { name: 'Table' }));
    const rows = screen.getByTestId('latency-table').getByRole('row').elements().slice(1);
    const cells = rows.map((tr) => [...tr.querySelectorAll('th, td')].map((c) => c.textContent?.trim()));
    expect(cells).toEqual([
      ['p50', 'No data', 'No data'],
      ['p95', '180', 'Under 200 ms'],
      ['p99', '420', 'At or above 200 ms'],
    ]);
  });

  it('widens the shared scale when p99 is past it, and never animates', async () => {
    const screen = await render(<ResponseTimeGauge latency={{ p50Ms: 90, p95Ms: 1400, p99Ms: 3100, averageMs: 300 }} />);
    const meters = screen.getByRole('meter').elements();
    expect(meters.every((m) => m.getAttribute('aria-valuemax') === '5000')).toBe(true);
    for (const fill of screen.getByRole('group', { name: 'Response time percentiles', exact: true }).element().querySelectorAll('[data-tone]')) {
      const style = getComputedStyle(fill);
      expect(style.transitionDuration.split(',').every((d) => d.trim() === '0s')).toBe(true);
      expect(style.animationName).toBe('none');
    }
  });
});
