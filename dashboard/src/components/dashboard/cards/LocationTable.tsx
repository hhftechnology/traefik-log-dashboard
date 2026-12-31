// Requests by place for the selected range: one row per country, then the
// countries past the list, private addresses and public addresses with no
// known country, so the rows add up to the server's total. Private and
// unknown rows never get a country code. Each country's name is a button:
// Tab reaches it, Enter or Space selects the country (again clears it), and
// onSelectCountry hears the ISO code, the same event the map uses (T18.3).
// With outlines on (features.countryOutlines, T18.4) a small outline comes
// before each name; the name text stays either way.
import { memo, type ReactNode } from 'react';
import CountryOutline from '@/components/geo/CountryOutline';
import { Table, type TableColumn } from '@/yads/components/Table';
import { formatFullNumber } from '@/yads/components/Chart';
import { rowsTotal, type LocationRow } from '@/utils/geography';

export interface LocationTableProps {
  rows: readonly LocationRow[];
  /** Every request in the range, from the server; null when unknown. */
  total: number | null;
  /** The selected ISO code, or null. */
  selected?: string | null;
  onSelectCountry?: (code: string | null) => void;
  /** Draw a country outline before each name (features.countryOutlines). */
  outlines?: boolean;
}

const NONE = '—';

function share(value: number | null, total: number | null): string {
  if (value === null || total === null || total <= 0) return NONE;
  return `${((value / total) * 100).toFixed(1)}%`;
}

function count(value: number | null): string {
  return value === null ? NONE : formatFullNumber(value);
}

function LocationTable({ rows, total, selected = null, onSelectCountry, outlines = false }: LocationTableProps) {
  const sum = rowsTotal([...rows]);
  const label = (code: string | null, text: ReactNode) => (outlines ? <CountryOutline code={code}>{text}</CountryOutline> : text);
  const columns: TableColumn<LocationRow>[] = [
    {
      key: 'name',
      header: 'Location',
      rowTarget: true,
      renderCell: (row) => {
        if (row.kind !== 'country' || !row.code) {
          return <span className="text-content-subtle">{label(null, row.name)}</span>;
        }
        const code = row.code;
        const pressed = selected === code;
        return (
          <button
            type="button"
            aria-pressed={pressed}
            className={`rounded px-1 text-left font-medium hover:underline focus-visible:outline-2 focus-visible:outline-offset-1 ${pressed ? 'bg-surface-background-subtle' : ''}`}
            onClick={() => onSelectCountry?.(pressed ? null : code)}
          >
            {label(code, row.name)}
          </button>
        );
      },
    },
    { key: 'code', header: 'Code', renderCell: (row) => <span className="font-mono text-xs">{row.code ?? NONE}</span> },
    { key: 'requests', header: 'Requests', numeric: true, align: 'right', renderCell: (row) => count(row.requests) },
    { key: 'share', header: 'Share of total', numeric: true, align: 'right', renderCell: (row) => share(row.requests, total) },
  ];

  if (rows.length === 0) {
    return (
      <p className="py-8 text-center text-sm text-content-subtle" data-testid="location-table-empty">
        {total === null ? 'Not known for this range yet' : 'No requests in this range'}
      </p>
    );
  }

  return (
    <div className="space-y-2" data-testid="location-table">
      <div className="max-h-[28rem] overflow-auto">
        <Table label="Requests by location" columns={columns} data={rows} idKey="key" density="compact" />
      </div>
      <p className="text-xs text-content-subtle" data-testid="location-table-total">
        {total === null ? 'Total not known' : `Total ${formatFullNumber(total)} requests`}
        {sum !== null && total !== null && sum !== total ? ` · rows add up to ${formatFullNumber(sum)}` : ''}
      </p>
    </div>
  );
}

export default memo(LocationTable);
