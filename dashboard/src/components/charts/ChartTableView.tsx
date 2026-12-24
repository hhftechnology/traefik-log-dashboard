// The table view of a time-series chart: the same rows the chart plots, one
// per bucket, values right-aligned, a gap written as "No data" and never as
// 0, and each bucket's state spelled out. Switching between the chart and
// this table shows the same numbers.
import { Table, type TableColumn } from '@/yads/components/Table';
import { formatFullNumber, type ChartSeries } from '@/yads/components/Chart';
import { rowValue, type SeriesRowBase } from '@/utils/series';
import { STATE_TEXT } from './engine/describe';

export interface ChartTableViewProps {
  rows: readonly SeriesRowBase[];
  series: readonly ChartSeries[];
  /** The table's accessible name. */
  label: string;
  /** A bucket start as text (the full date and time). */
  formatTime: (start: number) => string;
  /** What the values count, shown in each value header, such as "requests". */
  unit?: string;
}

export default function ChartTableView({ rows, series, label, formatTime, unit }: ChartTableViewProps) {
  const columns: TableColumn<SeriesRowBase>[] = [
    {
      key: 't',
      header: 'Interval start',
      renderCell: (row) => <time dateTime={new Date(row.t).toISOString()}>{formatTime(row.t)}</time>,
    },
    ...series.map((s): TableColumn<SeriesRowBase> => ({
      key: s.key,
      header: unit ? `${s.label} (${unit})` : s.label,
      numeric: true,
      align: 'right',
      renderCell: (row) => {
        const value = rowValue(row, s.key);
        return value !== null ? formatFullNumber(value) : 'No data';
      },
    })),
    {
      key: 'state',
      header: 'Summary',
      renderCell: (row) => <span data-state={row.state}>{STATE_TEXT[row.state]}</span>,
    },
  ];

  return (
    <div className="max-h-80 overflow-auto" data-testid="chart-table">
      <Table label={label} columns={columns} data={rows} idKey="t" density="compact" emptyState="No intervals in this range." />
    </div>
  );
}
