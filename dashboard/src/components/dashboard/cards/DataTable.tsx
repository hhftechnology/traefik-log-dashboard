'use client';

import { useState, useRef } from 'react';
import {
  useReactTable,
  getCoreRowModel,
  getFilteredRowModel,
  getSortedRowModel,
  flexRender,
  type ColumnDef,
  type SortingState,
  type VisibilityState,
} from '@tanstack/react-table';
import { useVirtualizer } from '@tanstack/react-virtual';
import { Search, ChevronDown, ArrowUpDown, ArrowUp, ArrowDown } from 'lucide-react';
import { Table } from '@/yads/components/Table';
import { InputGroup } from '@/yads/components/Input';
import { Menu } from '@/yads/components/Menu';
import { Button } from '@/yads/components/Button';
import { cn } from '@/yads/lib/cn';
import { focusRing } from '@/yads/lib/focus';

interface DataTableProps<TData> {
  columns: ColumnDef<TData, unknown>[];
  data: TData[];
  searchKey?: string;
  searchPlaceholder?: string;
  onRowClick?: (row: TData) => void;
  defaultColumnVisibility?: VisibilityState;
  /** Controlled sort and column choice, for callers that keep them (per user). */
  sorting?: SortingState;
  onSortingChange?: (sorting: SortingState) => void;
  columnVisibility?: VisibilityState;
  onColumnVisibilityChange?: (visibility: VisibilityState) => void;
  /** A stable row id, so React keeps rows across re-sorts and streaming. */
  getRowId?: (row: TData, index: number) => string;
  virtualizeRows?: boolean;
  /** Rows related to the dashboard's shared selection get a highlight (D#184); none are hidden. */
  isRowLinked?: (row: TData) => boolean;
  rowHeight?: number;
  maxHeight?: string;
  /** Names the scrolling table for assistive technology. */
  label?: string;
}

/** A column takes its size and shares the room left over in proportion. */
function columnWidth(size: number) {
  return { flex: `${size} 0 ${size}px`, minWidth: 0 };
}

// Rows touch each other and the box clips them, so their ring is inside.
const rowFocus = 'outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-focus-focus-outer-border';

export function DataTable<TData>({
  columns,
  data,
  searchKey,
  searchPlaceholder = 'Search...',
  onRowClick,
  defaultColumnVisibility,
  sorting: sortingProp,
  onSortingChange,
  columnVisibility: visibilityProp,
  onColumnVisibilityChange,
  getRowId,
  virtualizeRows = false,
  isRowLinked,
  rowHeight = 40,
  maxHeight = '500px',
  label = 'Records',
}: DataTableProps<TData>) {
  const [ownSorting, setOwnSorting] = useState<SortingState>([]);
  const [globalFilter, setGlobalFilter] = useState('');
  const [ownVisibility, setOwnVisibility] = useState<VisibilityState>(
    defaultColumnVisibility || {}
  );
  const sorting = sortingProp ?? ownSorting;
  const columnVisibility = visibilityProp ?? ownVisibility;

  const table = useReactTable({
    data,
    columns,
    getRowId,
    state: { sorting, globalFilter, columnVisibility },
    onSortingChange: (updater) => {
      const next = typeof updater === 'function' ? updater(sorting) : updater;
      setOwnSorting(next);
      onSortingChange?.(next);
    },
    onGlobalFilterChange: setGlobalFilter,
    onColumnVisibilityChange: (updater) => {
      const next = typeof updater === 'function' ? updater(columnVisibility) : updater;
      setOwnVisibility(next);
      onColumnVisibilityChange?.(next);
    },
    getCoreRowModel: getCoreRowModel(),
    getFilteredRowModel: getFilteredRowModel(),
    getSortedRowModel: getSortedRowModel(),
  });

  const { rows } = table.getRowModel();
  const parentRef = useRef<HTMLDivElement>(null);

  const virtualizer = useVirtualizer({
    count: rows.length,
    getScrollElement: () => parentRef.current,
    estimateSize: () => rowHeight,
    overscan: 15,
    enabled: virtualizeRows,
  });

  return (
    <div className="space-y-3">
      {/* Toolbar */}
      <div className="flex items-center gap-2">
        {searchKey !== undefined && (
          <InputGroup className="min-w-0 flex-1 md:max-w-sm">
            <InputGroup.Addon align="inline-start" icon={Search} />
            <InputGroup.Input
              type="search"
              aria-label={searchPlaceholder}
              placeholder={searchPlaceholder}
              value={globalFilter}
              onChange={(e) => setGlobalFilter(e.target.value)}
            />
          </InputGroup>
        )}
        <Menu>
          <Menu.Trigger
            render={
              <Button appearance="secondary" endIcon={ChevronDown} className="ml-auto">
                Columns
              </Button>
            }
          />
          <Menu.Popup align="end" className="w-48">
            {table
              .getAllColumns()
              .filter((column) => column.getCanHide())
              .map((column) => (
                <Menu.CheckboxItem
                  key={column.id}
                  checked={column.getIsVisible()}
                  onCheckedChange={(value) => column.toggleVisibility(!!value)}
                >
                  {typeof column.columnDef.header === 'string'
                    ? column.columnDef.header
                    : column.id}
                </Menu.CheckboxItem>
              ))}
          </Menu.Popup>
        </Menu>
      </div>

      {/* Table */}
      <div className="rounded-lg border overflow-hidden">
        {virtualizeRows ? (
          // One box scrolls the header and the rows together, so the columns
          // stay under their names; the rows are divs with table roles because
          // only the visible ones exist.
          <div
            ref={parentRef}
            role="table"
            aria-rowcount={rows.length + 1}
            tabIndex={0}
            aria-label={label}
            className={cn('overflow-auto', focusRing)}
            style={{ maxHeight }}
          >
            <div style={{ minWidth: table.getTotalSize() }}>
              <div role="rowgroup" className="sticky top-0 z-10 border-b border-surface-border bg-surface-background-subtle">
                {table.getHeaderGroups().map((headerGroup) => (
                  <div key={headerGroup.id} role="row" aria-rowindex={1} className="flex items-center">
                    {headerGroup.headers.map((header) => {
                      const name = header.isPlaceholder ? null : flexRender(header.column.columnDef.header, header.getContext());
                      const sorted = header.column.getIsSorted();
                      const SortIcon = sorted === 'asc' ? ArrowUp : sorted === 'desc' ? ArrowDown : ArrowUpDown;
                      return (
                        <div
                          key={header.id}
                          role="columnheader"
                          data-column={header.column.id}
                          aria-sort={sorted === 'asc' ? 'ascending' : sorted === 'desc' ? 'descending' : undefined}
                          className="h-10 px-1 py-1 text-sm text-content-subtle"
                          style={columnWidth(header.getSize())}
                        >
                          {header.column.getCanSort() ? (
                            <button
                              type="button"
                              onClick={header.column.getToggleSortingHandler()}
                              className={cn(
                                'flex h-full w-full cursor-pointer items-center gap-1.5 rounded-input px-1 font-semibold hover:bg-surface-canvas-overlay hover:text-content-emphasized',
                                focusRing,
                              )}
                            >
                              <span className="truncate">{name}</span>
                              <SortIcon className={cn('size-3.5 shrink-0', !sorted && 'opacity-50')} aria-hidden />
                            </button>
                          ) : (
                            <span className="flex h-full items-center px-1 font-semibold">{name}</span>
                          )}
                        </div>
                      );
                    })}
                  </div>
                ))}
              </div>
              {rows.length === 0 && <p className="py-8 text-center text-content-subtle">No results.</p>}
              <div role="rowgroup" style={{ height: `${virtualizer.getTotalSize()}px`, position: 'relative' }}>
                {virtualizer.getVirtualItems().map((virtualRow) => {
                  const row = rows[virtualRow.index];
                  const linked = isRowLinked?.(row.original) ?? false;
                  const open = onRowClick && (() => onRowClick(row.original));
                  return (
                    <div
                      key={row.id}
                      role="row"
                      data-linked={linked || undefined}
                      aria-rowindex={virtualRow.index + 2}
                      tabIndex={open ? 0 : undefined}
                      className={cn(
                        'absolute top-0 left-0 flex w-full items-center border-b border-surface-border hover:bg-surface-canvas-overlay',
                        linked && 'bg-action-primary-background/10',
                        open && ['cursor-pointer', rowFocus],
                      )}
                      style={{ height: `${virtualRow.size}px`, transform: `translateY(${virtualRow.start}px)` }}
                      onClick={open}
                      onKeyDown={
                        open &&
                        ((event) => {
                          if (event.target !== event.currentTarget || (event.key !== 'Enter' && event.key !== ' ')) return;
                          event.preventDefault();
                          open();
                        })
                      }
                    >
                      {row.getVisibleCells().map((cell) => (
                        <div key={cell.id} role="cell" className="overflow-hidden px-2 text-sm" style={columnWidth(cell.column.getSize())}>
                          {flexRender(cell.column.columnDef.cell, cell.getContext())}
                        </div>
                      ))}
                    </div>
                  );
                })}
              </div>
            </div>
          </div>
        ) : (
          <table className="w-full border-separate border-spacing-0 font-sans text-sm">
            <Table.Header>
              {table.getHeaderGroups().map((headerGroup) => (
                <Table.Row key={headerGroup.id}>
                  {headerGroup.headers.map((header) => {
                    const name = header.isPlaceholder
                      ? null
                      : flexRender(header.column.columnDef.header, header.getContext());
                    const sorted = header.column.getIsSorted();
                    return (
                      <Table.Head
                        key={header.id}
                        sortDirection={
                          header.column.getCanSort()
                            ? sorted === 'asc'
                              ? 'ascending'
                              : sorted === 'desc'
                                ? 'descending'
                                : 'none'
                            : undefined
                        }
                        sortLabel={`Sort by ${typeof header.column.columnDef.header === 'string' ? header.column.columnDef.header : header.id}`}
                        onSort={() => header.column.toggleSorting()}
                      >
                        {name}
                      </Table.Head>
                    );
                  })}
                </Table.Row>
              ))}
            </Table.Header>
            <Table.Body>
              {rows.length === 0 ? (
                <Table.Row>
                  <Table.Cell colSpan={columns.length} className="h-24 text-center text-content-subtle">
                    No results.
                  </Table.Cell>
                </Table.Row>
              ) : (
                rows.map((row) => (
                  <Table.Row
                    key={row.id}
                    data-linked={isRowLinked?.(row.original) || undefined}
                    className={isRowLinked?.(row.original) ? 'bg-action-primary-background/10' : undefined}
                    hoverable
                    clickable={Boolean(onRowClick)}
                    onClick={onRowClick ? () => onRowClick(row.original) : undefined}
                  >
                    {row.getVisibleCells().map((cell) => (
                      <Table.Cell key={cell.id}>
                        {flexRender(cell.column.columnDef.cell, cell.getContext())}
                      </Table.Cell>
                    ))}
                  </Table.Row>
                ))
              )}
            </Table.Body>
          </table>
        )}
      </div>

      {/* Row count */}
      <div className="text-sm text-content-subtle" data-testid="row-count">
        {rows.length} of {data.length} row(s)
        {globalFilter && ` (filtered)`}
      </div>
    </div>
  );
}
