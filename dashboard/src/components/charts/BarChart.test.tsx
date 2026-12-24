// Breakdown bars on the 17-service fixture: the top N and an "Other" row
// add up to the server's total in the bars and in the table view, before
// and after the display limit changes (#188). Each bar is reachable from
// the keyboard and reports a selection; an unknown count is "—", not 0.
import { describe, expect, it, vi } from 'vitest';
import { render } from 'vitest-browser-react';
import { userEvent } from 'vitest/browser';
import { setTheme } from '@/test/theme';
import services from '@/test/fixtures/breakdown/services-17.json';
import { topN } from '@/utils/top-n';
import BarChart from './BarChart';

const num = (text: string | null | undefined) => Number((text ?? '').replace(/[^0-9]/g, ''));

function ranking(limit: number, onSelect?: (key: string | null) => void) {
  const { rows, other, total } = topN(services.list, limit);
  return render(
    <BarChart
      label="Top Services, largest first"
      rows={rows.map((r) => ({ key: r.key, value: r.requests }))}
      other={{ label: `Other (${17 - rows.length} services)`, value: other }}
      total={total}
      unit="requests"
      keyHeader="Service"
      onSelect={onSelect}
    />,
  );
}

describe('BarChart', () => {
  for (const limit of [10, 5]) {
    it(`shows the top ${limit} and an Other row that close the 17 services' total`, async () => {
      const screen = await ranking(limit);
      const list = screen.getByRole('list', { name: 'Top Services, largest first' });
      const items = list.getByRole('listitem').elements();
      expect(items).toHaveLength(limit + 1);
      const values = items.map((li) => num(li.textContent?.replace(/^.*@docker/, '').replace(/^Other \(\d+ services\)/, '')));
      expect(values.reduce((a, b) => a + b, 0)).toBe(services.total);
      await expect.element(screen.getByTestId('bar-other')).toMatchTextContent(`Other (${17 - limit} services)`);
      await expect.element(screen.getByTestId('bar-chart-summary')).toMatchTextContent(`Total ${services.total.toLocaleString('en-US')} requests.`);
    });

    it(`has a table view whose rows add up to the total, with limit ${limit}`, async () => {
      const screen = await ranking(limit);
      await userEvent.click(screen.getByRole('radio', { name: 'Table' }));
      const table = screen.getByTestId('bar-table');
      const rows = table.getByRole('row').elements().slice(1); // header first
      expect(rows).toHaveLength(limit + 2); // services, Other, Total
      const cells = rows.map((tr) => [...tr.querySelectorAll('th, td')].map((c) => c.textContent?.trim() ?? ''));
      const total = cells.at(-1)!;
      expect(total[0]).toBe('Total');
      expect(num(total[1])).toBe(services.total);
      expect(total[2]).toBe('100.0%');
      expect(cells.slice(0, -1).reduce((a, c) => a + num(c[1]), 0)).toBe(services.total);
      expect(cells[0]).toEqual(['svc-00@docker', '1,000', '8.7%']);
    });
  }

  it('reaches every bar from the keyboard and reports the selection', async () => {
    const onSelect = vi.fn();
    const screen = await ranking(10, onSelect);
    const bars = screen.getByRole('list').getByRole('button');
    await userEvent.click(bars.nth(0));
    expect(onSelect).toHaveBeenLastCalledWith('svc-00@docker');
    await expect.element(bars.nth(0)).toHaveAttribute('aria-pressed', 'true');
    await userEvent.keyboard('{ArrowDown}');
    await expect.element(bars.nth(1)).toHaveFocus();
    await userEvent.keyboard('{Enter}');
    expect(onSelect).toHaveBeenLastCalledWith('svc-01@docker');
    await userEvent.keyboard('{Enter}');
    expect(onSelect).toHaveBeenLastCalledWith(null);
    await userEvent.keyboard('{End}');
    await expect.element(bars.nth(9)).toHaveFocus();
  });

  it('writes an unknown count as "—" and draws no bar for it', async () => {
    const screen = await render(
      <BarChart label="Hosts" rows={[{ key: 'a.example.test', value: 10 }, { key: 'b.example.test', value: null }]} other={{ label: 'Other', value: null }} total={null} unit="requests" />,
    );
    const items = screen.getByRole('listitem').elements();
    expect(items[1].textContent).toContain('—');
    expect(items[1].querySelector('[data-bar-fill]')).toBeNull();
    await expect.element(screen.getByTestId('bar-other')).toMatchTextContent('—');
    await expect.element(screen.getByTestId('bar-chart-summary')).toMatchTextContent('Total not known.');
  });

  it('links the summary to the bars and paints them with the data-viz palette in both themes', async () => {
    for (const theme of ['light', 'dark'] as const) {
      setTheme(theme);
      const screen = await ranking(3);
      const list = screen.getByRole('list').element();
      const summary = screen.getByTestId('bar-chart-summary').element();
      expect(list.getAttribute('aria-describedby')).toBe(summary.id);
      const fill = list.querySelector<HTMLElement>('[data-bar-fill]')!;
      expect(fill.getAttribute('style')).toContain('--data-viz-categorical-01');
      expect(getComputedStyle(fill).backgroundColor).not.toBe('rgba(0, 0, 0, 0)');
      await screen.unmount();
    }
    setTheme('light');
  });
});
