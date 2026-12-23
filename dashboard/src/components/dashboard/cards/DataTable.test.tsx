import { describe, expect, it, vi } from 'vitest';
import { render } from 'vitest-browser-react';
import { userEvent } from 'vitest/browser';
import type { ColumnDef } from '@tanstack/react-table';
import { setTheme } from '@/test/theme';
import { textContrast } from '@/test/contrast';
import { DataTable } from './DataTable';

interface Row {
  path: string;
  hits: number;
}

const columns: ColumnDef<Row, unknown>[] = [
  { accessorKey: 'path', header: 'Path' },
  { accessorKey: 'hits', header: 'Hits' },
];

const data: Row[] = [
  { path: '/synthetic/b', hits: 2 },
  { path: '/synthetic/a', hits: 30 },
  { path: '/synthetic/c', hits: 10 },
];

function paths(screen: Awaited<ReturnType<typeof render>>) {
  return screen
    .getByRole('row')
    .elements()
    .slice(1)
    .map((row) => row.querySelector('td')?.textContent);
}

describe('DataTable on YADS table parts', () => {
  it('renders column headers and every row', async () => {
    const screen = await render(<DataTable columns={columns} data={data} />);

    await expect.element(screen.getByRole('columnheader', { name: 'Path' })).toBeVisible();
    await expect.element(screen.getByRole('columnheader', { name: 'Hits' })).toBeVisible();
    expect(paths(screen)).toEqual(['/synthetic/b', '/synthetic/a', '/synthetic/c']);
    await expect.element(screen.getByText('3 of 3 row(s)')).toBeVisible();
  });

  it('shows the empty state', async () => {
    const screen = await render(<DataTable columns={columns} data={[]} />);
    await expect.element(screen.getByText('No results.')).toBeVisible();
  });

  it('sorts from a keyboard-operable sort button and reports it on the header', async () => {
    const screen = await render(<DataTable columns={columns} data={data} />);
    const sort = screen.getByRole('button', { name: 'Sort by Path' });
    const header = screen.getByRole('columnheader', { name: 'Path' });
    await expect.element(header).toHaveAttribute('aria-sort', 'none');

    (sort.element() as HTMLElement).focus();
    await userEvent.keyboard('{Enter}');
    await expect.element(header).toHaveAttribute('aria-sort', 'ascending');
    expect(paths(screen)).toEqual(['/synthetic/a', '/synthetic/b', '/synthetic/c']);

    await userEvent.keyboard('{Enter}');
    await expect.element(header).toHaveAttribute('aria-sort', 'descending');
    expect(paths(screen)).toEqual(['/synthetic/c', '/synthetic/b', '/synthetic/a']);
  });

  it('calls onRowClick with the row data', async () => {
    const onRowClick = vi.fn();
    const screen = await render(<DataTable columns={columns} data={data} onRowClick={onRowClick} />);

    await userEvent.click(screen.getByText('/synthetic/c'));
    expect(onRowClick).toHaveBeenCalledWith({ path: '/synthetic/c', hits: 10 });
  });

  it.each(['light', 'dark'] as const)('keeps headers and cells readable in the %s theme', async (theme) => {
    setTheme(theme);
    const screen = await render(
      <div className="bg-surface-canvas p-4">
        <DataTable columns={columns} data={data} />
      </div>,
    );

    expect(textContrast(screen.getByText('Path', { exact: true }).element())).toBeGreaterThanOrEqual(4.5);
    expect(textContrast(screen.getByText('/synthetic/a').element())).toBeGreaterThanOrEqual(4.5);
  });
});
