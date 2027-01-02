// The geography drill-down (T27.6): from a country picked in the table or
// on the map, down to its regions and cities, with the services or routers
// each place reached, for the selected agent and range. It reads the
// server's geography breakdown, so it covers the whole range, not the
// records loaded in the browser. Each level's rows add up to the level
// above with its not-known and other rows; a count the server does not have
// shows as a dash, never 0. The breadcrumb walks back up.
import { memo, useMemo } from 'react';
import { MapPin } from 'lucide-react';
import { Banner } from '@/yads/components/Banner';
import { Button } from '@/yads/components/Button';
import { Breadcrumbs } from '@/yads/components/Breadcrumbs';
import { Icon } from '@/yads/components/Icon';
import { SegmentedControl } from '@/yads/components/SegmentedControl';
import { Table, pixel, proportional, type TableColumn } from '@/yads/components/Table';
import { Card, CardContent, CardHeader, CardTitle } from '@/components/layout/SectionCard';
import { CountryLabel } from '@/components/geo/CountryFlag';
import type { GeoDrillState } from '@/hooks/useGeoDrill';
import type { RangedState } from '@/hooks/useRangedRead';
import { countryName } from '@/utils/geography';
import { collectionNote, count, share } from './geo-drill-format';
import { childLevel, drillRows, pathKey, type DrillRow, type GeoBy, type GeographyBreakdown, type GeoPath } from '@/utils/geo-drill';

export interface GeoDrillDownProps {
  drill: GeoDrillState;
  /** Opens where a service or router is reached from (T27.7). */
  onWhereFrom?: (by: GeoBy, name: string) => void;
}

function placeTitle(path: GeoPath): string {
  if (!path.country) return 'the world';
  if (path.city) return path.city;
  if (path.region) return `${path.region}, ${countryName(path.country)}`;
  return countryName(path.country);
}

/**
 * What a read's answer is worth: whether its range is incomplete, whether
 * the last refresh failed (the answer shown is the one before), or, with no
 * answer yet, that it is loading or failed. A failed read can be retried.
 */
export function ReadNotice({ read, what }: { read: RangedState<{ interval: { complete: boolean } }>; what: string }) {
  const retry = (
    <Button size="small" appearance="secondary" onClick={read.reload}>
      Retry
    </Button>
  );
  if (!read.data) {
    if (!read.error) return <p className="text-sm text-content-subtle">Loading…</p>;
    return (
      <div role="status" className="flex flex-wrap items-center gap-2 text-sm text-content-subtle">
        <span>{`Could not read ${what}.`}</span>
        {retry}
      </div>
    );
  }
  return (
    <>
      {read.error != null && (
        <div role="status" className="flex flex-wrap items-center gap-2 text-xs text-content-subtle" data-testid="geo-stale">
          <span>Could not refresh. This is the last answer and may be out of date.</span>
          {retry}
        </div>
      )}
      {!read.data.interval.complete && (
        <p className="text-xs text-content-subtle" data-testid="geo-incomplete">
          Not complete for this range: an agent did not collect all of it, or it has not settled yet.
        </p>
      )}
    </>
  );
}

export function DrillTable({ rows, total, onOpen, label }: { rows: DrillRow[]; total: number | null; onOpen: (p: GeoPath) => void; label: string }) {
  const columns: TableColumn<DrillRow>[] = [
    {
      key: 'name',
      header: 'Place',
      rowTarget: true,
      width: proportional(2, 168),
      renderCell: (row) =>
        row.path ? (
          <button
            type="button"
            className="max-w-full rounded px-1 text-left font-semibold hover:underline focus-visible:outline-2 focus-visible:outline-offset-1"
            onClick={() => row.path && onOpen(row.path)}
          >
            <CountryLabel code={row.country}>{row.name}</CountryLabel>
          </button>
        ) : (
          <CountryLabel code={null} className="px-1 text-content-subtle">
            {row.name}
          </CountryLabel>
        ),
    },
    { key: 'requests', header: 'Requests', width: proportional(1, 84), numeric: true, align: 'right', renderCell: (r) => count(r.requests) },
    { key: 'share', header: 'Share', width: pixel(84), numeric: true, align: 'right', renderCell: (r) => share(r.requests, total) },
  ];
  if (rows.length === 0) {
    return <p className="py-6 text-center text-sm text-content-subtle">{total === null ? 'Not known for this range' : 'No requests in this range'}</p>;
  }
  return (
    <div className="max-h-96 overflow-auto">
      <Table label={label} columns={columns} data={rows} idKey="key" density="compact" />
    </div>
  );
}

interface NameRow {
  key: string;
  name: string;
  requests: number | null;
  other?: boolean;
}

function ServiceTable({ answer, by, onWhereFrom }: { answer: GeographyBreakdown; by: GeoBy; onWhereFrom?: (by: GeoBy, name: string) => void }) {
  const total = answer.totals.requests ?? null;
  const rows: NameRow[] = answer.items.map((i) => ({ key: i.name, name: i.name, requests: i.requests }));
  if (answer.otherRequests == null ? total !== null : answer.otherRequests > 0) {
    rows.push({ key: '\u0000other', name: by === 'service' ? 'Other services' : 'Other routers', requests: answer.otherRequests ?? null, other: true });
  }
  const columns: TableColumn<NameRow>[] = [
    {
      key: 'name',
      header: by === 'service' ? 'Service' : 'Router',
      rowTarget: true,
      width: proportional(2, 168),
      renderCell: (row) =>
        row.other ? (
          <span className="px-1 text-content-subtle">{row.name}</span>
        ) : (
          <span className="flex items-center gap-2">
            <span className="truncate font-mono text-xs" title={row.name}>
              {row.name}
            </span>
            {onWhereFrom && (
              <button
                type="button"
                className="shrink-0 rounded px-1 text-xs text-action-primary-background hover:underline focus-visible:outline-2"
                onClick={() => onWhereFrom(by, row.name)}
                aria-label={`Where ${row.name} is reached from`}
              >
                Where from
              </button>
            )}
          </span>
        ),
    },
    { key: 'requests', header: 'Requests', width: proportional(1, 84), numeric: true, align: 'right', renderCell: (r) => count(r.requests) },
    { key: 'share', header: 'Share', width: pixel(84), numeric: true, align: 'right', renderCell: (r) => share(r.requests, total) },
  ];
  if (rows.length === 0) {
    return <p className="py-6 text-center text-sm text-content-subtle">{total === null ? 'Not known for this range' : 'No requests in this range'}</p>;
  }
  return (
    <div className="max-h-96 overflow-auto">
      <Table label={by === 'service' ? 'Services of this place' : 'Routers of this place'} columns={columns} data={rows} idKey="key" density="compact" />
    </div>
  );
}

function GeoDrillDown({ drill, onWhereFrom }: GeoDrillDownProps) {
  const { path, setPath: onPathChange, by, setBy, breakdown, cities, places: placesRead, services: servicesRead } = drill;
  const level = childLevel(path);
  const showPlaces = cities && !!path.country && level !== null;
  const rows = useMemo(() => (placesRead.data ? drillRows(placesRead.data, path) : []), [placesRead.data, path]);

  if (!path.country) return null;
  const regionName = path.region ? placesRead.data?.items.find((p) => p.regionCode === path.region)?.region : null;
  const crumbs: { label: string; to: GeoPath }[] = [{ label: 'World', to: {} }, { label: countryName(path.country), to: { country: path.country } }];
  if (path.region) crumbs.push({ label: regionName ? `${regionName} (${path.region})` : path.region, to: { country: path.country, region: path.region } });
  if (path.city) crumbs.push({ label: path.city, to: path });

  const note = collectionNote(servicesRead.data?.collection, servicesRead.data?.interval.from);
  // The place table has its own collection: regions and cities can start
  // later than the services, or be capped apart from them.
  const placesNote = collectionNote(placesRead.data?.collection, placesRead.data?.interval.from);
  return (
    <Card role="group" aria-label="Drill-down by place" data-testid="geo-drill-down">
      <CardHeader className="flex flex-row items-start justify-between space-y-0 pb-2">
        <div className="min-w-0 space-y-2">
          <CardTitle>{`Where requests to services come from: ${placeTitle(path)}`}</CardTitle>
          <Breadcrumbs aria-label="Place" separator="chevron" className="min-w-0 [&_li]:min-w-0 [&_ol]:flex-wrap [&_ol]:gap-y-1">
            {crumbs.map((c, i) => (
              <Breadcrumbs.Item
                key={pathKey(c.to) || 'world'}
                href={i === crumbs.length - 1 ? undefined : '#'}
                onClick={(e) => {
                  e.preventDefault();
                  onPathChange(c.to);
                }}
              >
                <span className="block max-w-[12rem] truncate" title={c.label}>
                  {c.label}
                </span>
              </Breadcrumbs.Item>
            ))}
          </Breadcrumbs>
        </div>
        <Icon icon={MapPin} size="large" className="text-action-primary-background" />
      </CardHeader>
      <CardContent className="space-y-4">
        {!breakdown ? (
          <Banner type="info" title="Services and routers by place are off">
            Set DASHBOARD_GEO_BREAKDOWN=true with a local location database to count them.
          </Banner>
        ) : (
          <>
            {note && <p className="text-xs text-content-subtle" data-testid="geo-collection-note">{note}</p>}
            <div className="grid gap-4 lg:grid-cols-2">
              {showPlaces ? (
                <div className="space-y-2">
                  <h3 className="text-sm font-semibold">{level === 'region' ? 'Regions' : 'Cities'}</h3>
                  <ReadNotice read={placesRead} what="places" />
                  {placesNote && (
                    <p className="text-xs text-content-subtle" data-testid="geo-places-collection-note">
                      {placesNote}
                    </p>
                  )}
                  {placesRead.data && (
                    <DrillTable rows={rows} total={placesRead.data.totals.requests ?? null} onOpen={onPathChange} label={level === 'region' ? 'Regions' : 'Cities'} />
                  )}
                  {level === 'city' && (
                    <p className="text-xs text-content-subtle">
                      City locations are approximate: VPN, mobile and cloud addresses often show the provider’s city, not the person’s.
                    </p>
                  )}
                </div>
              ) : (
                !cities && (
                  <p className="text-xs text-content-subtle" data-testid="geo-cities-off">
                    Regions and cities are off. Set DASHBOARD_GEO_CITIES=true with a City database such as GeoLite2-City to drill further.
                  </p>
                )
              )}
              <div className="space-y-2">
                <SegmentedControl aria-label="Show" value={by} onValueChange={(v) => setBy(v as GeoBy)}>
                  <SegmentedControl.Item value="service">Services</SegmentedControl.Item>
                  <SegmentedControl.Item value="router">Routers</SegmentedControl.Item>
                </SegmentedControl>
                <ReadNotice read={servicesRead} what="the breakdown" />
                {servicesRead.data && <ServiceTable answer={servicesRead.data} by={by} onWhereFrom={onWhereFrom} />}
              </div>
            </div>
          </>
        )}
      </CardContent>
    </Card>
  );
}

export default memo(GeoDrillDown);
