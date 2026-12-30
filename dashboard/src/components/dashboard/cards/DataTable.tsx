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
}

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
          <InputGroup className="flex-1 max-w-sm">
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
      <div className="rounded-lg border overflow-hidden" role={virtualizeRows ? 'table' : undefined} aria-rowcount={virtualizeRows ? rows.length + 1 : undefined}>
        {virtualizeRows ? (
          <>
            {/* Virtualized table - div-based header to match div-based rows */}
            <div className="border-b bg-muted/50" role="rowgroup">
              {table.getHeaderGroups().map((headerGroup) => (
                <div key={headerGroup.id} className="flex items-center" role="row">
                  {headerGroup.headers.map((header) => (
                    <div
                      key={header.id}
                      role="columnheader"
                      data-column={header.column.id}
                      aria-sort={
                        header.column.getIsSorted() === 'asc' ? 'ascending' : header.column.getIsSorted() === 'desc' ? 'descending' : undefined
                      }
                      className={`px-2 h-10 flex items-center text-sm font-medium text-muted-foreground select-none ${
                        header.column.getCanSort() ? 'cursor-pointer hover:bg-muted/80 hover:text-foreground transition-colors' : ''
                      }`}
                      style={{ width: header.getSize() }}
                      onClick={header.column.getToggleSortingHandler()}
                      onKeyDown={(event) => {
                        if (header.column.getCanSort() && (event.key === 'Enter' || event.key === ' ')) {
                          event.preventDefault();
                          header.column.toggleSorting();
                        }
                      }}
                      tabIndex={header.column.getCanSort() ? 0 : undefined}
                    >
                      <div className="flex items-center gap-1.5 overflow-hidden">
                        <span className="truncate">
                          {header.isPlaceholder
                            ? null
                            : flexRender(header.column.columnDef.header, header.getContext())}
                        </span>
                        {header.column.getCanSort() && (
                          <span className="shrink-0">
                            {{
                              asc: <ArrowUp className="h-3.5 w-3.5 text-primary" />,
                              desc: <ArrowDown className="h-3.5 w-3.5 text-primary" />,
                            }[header.column.getIsSorted() as string] ?? (
                              <ArrowUpDown className="h-3 w-3 opacity-30" />
                            )}
                          </span>
                        )}
                      </div>
                    </div>
                  ))}
                </div>
              ))}
            </div>
            <div
              ref={parentRef}
              style={{ maxHeight, overflow: 'auto' }}
              role="rowgroup"
            >
              <div style={{ height: `${virtualizer.getTotalSize()}px`, position: 'relative' }}>
                {virtualizer.getVirtualItems().map((virtualRow) => {
                  const row = rows[virtualRow.index];
                  const linked = isRowLinked?.(row.original) ?? false;
                  return (
                    <div
                      key={row.id}
                      role="row"
                      data-linked={linked || undefined}
                      className={`absolute top-0 left-0 w-full flex items-center border-b transition-colors ${
                        onRowClick ? 'cursor-pointer hover:bg-muted/50' : 'hover:bg-muted/30'
                      } ${linked ? 'bg-primary/10' : ''}`}
                      style={{
                        height: `${virtualRow.size}px`,
                        transform: `translateY(${virtualRow.start}px)`,
                      }}
                      onClick={onRowClick ? () => onRowClick(row.original) : undefined}
                    >
                      {row.getVisibleCells().map((cell) => (
                        <div
                          key={cell.id}
                          role="cell"
                          className="px-2 text-sm overflow-hidden"
                          style={{ width: cell.column.getSize() }}
                        >
                          {flexRender(cell.column.columnDef.cell, cell.getContext())}
                        </div>
                      ))}
                    </div>
                  );
                })}
              </div>
            </div>
          </>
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
                    className={isRowLinked?.(row.original) ? 'bg-primary/10' : undefined}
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
      <div className="text-xs text-muted-foreground" data-testid="row-count">
        {rows.length} of {data.length} row(s)
        {globalFilter && ` (filtered)`}
      </div>
    </div>
  );
}
