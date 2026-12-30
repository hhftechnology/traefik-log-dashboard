// The location table lists countries, the countries past the list, private
// addresses and unknown locations, and its rows add up to the server's
// total. Private and unknown rows never get a country code. A country is
// selected from the keyboard, the same event the map uses (T18.3).
import { describe, expect, it, vi } from 'vitest';
import { render } from 'vitest-browser-react';
import { userEvent } from 'vitest/browser';
import { setTheme } from '@/test/theme';
import { textContrast } from '@/test/contrast';
import { geographyData, missingGeography } from '@/test/geography-fixtures';
import { locationRows, rowsTotal } from '@/utils/geography';
import LocationTable from './LocationTable';

function renderTable(data = geographyData(), onSelectCountry = vi.fn(), selected: string | null = null) {
  return render(<LocationTable rows={locationRows(data)} total={data.total} selected={selected} onSelectCountry={onSelectCountry} />);
}

describe('LocationTable', () => {
  it('lists every country, private and unknown, adding up to the total', async () => {
    const data = geographyData();
    const screen = await renderTable(data);
    const table = screen.getByRole('table', { name: 'Requests by location' });
    await expect.element(table).toBeVisible();
    for (const name of ['Germany', 'France', 'United Kingdom', 'United States', 'Private network', 'Unknown location']) {
      await expect.element(table.getByText(name, { exact: true })).toBeVisible();
    }
    expect(rowsTotal(locationRows(data))).toBe(23);
    await expect.element(screen.getByTestId('location-table-total')).toHaveTextContent('Total 23 requests');
    const germany = screen.getByRole('row', { name: /Germany/ });
    await expect.element(germany).toMatchTextContent('DE');
    await expect.element(germany).toMatchTextContent('26.1%');
  });

  it('gives private and unknown rows no country code and no button', async () => {
    const screen = await renderTable();
    const priv = screen.getByRole('row', { name: /Private network/ });
    await expect.element(priv).toMatchTextContent('—');
    expect(priv.getByRole('button').elements()).toHaveLength(0);
    const unknown = screen.getByRole('row', { name: /Unknown location/ });
    expect(unknown.getByRole('button').elements()).toHaveLength(0);
  });

  it('adds an Other countries row when the server cut the list', async () => {
    const data = geographyData({ items: [{ countryCode: 'DE', requests: 6 }], otherRequests: 6 });
    const screen = await renderTable(data);
    await expect.element(screen.getByRole('row', { name: /Other countries/ })).toMatchTextContent('6');
    await expect.element(screen.getByTestId('location-table-total')).toHaveTextContent('Total 23 requests');
  });

  it('selects a country from the keyboard and clears it again', async () => {
    const onSelect = vi.fn();
    const screen = await renderTable(geographyData(), onSelect);
    const germany = screen.getByRole('button', { name: 'Germany' });
    (germany.element() as HTMLElement).focus();
    await userEvent.keyboard('{Enter}');
    expect(onSelect).toHaveBeenLastCalledWith('DE');
    await screen.unmount();

    const selected = await renderTable(geographyData(), onSelect, 'DE');
    const pressed = selected.getByRole('button', { name: 'Germany' });
    await expect.element(pressed).toHaveAttribute('aria-pressed', 'true');
    (pressed.element() as HTMLElement).focus();
    await userEvent.keyboard(' ');
    expect(onSelect).toHaveBeenLastCalledWith(null);
  });

  it('says when nothing is known for the range yet, never 0', async () => {
    const screen = await renderTable(missingGeography);
    await expect.element(screen.getByTestId('location-table-empty')).toHaveTextContent('Not known for this range yet');
  });

  it('says when the range has no requests', async () => {
    const screen = await renderTable(geographyData({ items: [], totals: { requests: 0, privateRequests: 0, unknownRequests: 0 } }));
    await expect.element(screen.getByTestId('location-table-empty')).toHaveTextContent('No requests in this range');
  });

  it.each(['light', 'dark'] as const)('keeps country names readable in the %s theme', async (theme) => {
    setTheme(theme);
    const screen = await renderTable();
    const name = screen.getByRole('button', { name: 'Germany' });
    await expect.element(name).toBeVisible();
    expect(textContrast(name.element())).toBeGreaterThanOrEqual(4.5);
    setTheme('light');
  });
});
