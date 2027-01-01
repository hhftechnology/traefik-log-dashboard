// Where a service or router is reached from (T27.7): the reverse of the
// drill-down. It lists the countries, or the regions or cities, that sent
// requests to one service or router over the selected range, from the
// server's geography breakdown. Regions and cities are narrowed to the
// selected country when one is picked. A place row selects its country, so
// the map and the drill-down follow; "Open requests" shows the service's or
// router's requests in the request explorer.
import { memo, useMemo, useState } from 'react';
import { Compass, X } from 'lucide-react';
import { Button } from '@/yads/components/Button';
import { Icon } from '@/yads/components/Icon';
import { SegmentedControl } from '@/yads/components/SegmentedControl';
import { Card, CardContent, CardHeader, CardTitle } from '@/components/layout/SectionCard';
import { useRangedRead, type RangedFetcher } from '@/hooks/useRangedRead';
import type { SummaryRange } from '@/hooks/useSummaries';
import { countryName } from '@/utils/geography';
import { selectionStore, useSelected } from '@/utils/stores/selection-store';
import { DRILL_TOP, drillRows, spreadFetcher, type GeoBy, type GeoLevel, type GeographySpread, type GeoPath } from '@/utils/geo-drill';
import { DrillTable, ReadNotice } from './GeoDrillDown';
import { collectionNote } from './geo-drill-format';

export type SpreadFetcherFactory = (by: GeoBy, name: string, level: GeoLevel, country?: string) => RangedFetcher<GeographySpread>;

export interface GeoWhereFromProps {
  reach: { by: GeoBy; name: string };
  agentId?: string | null;
  range: SummaryRange;
  refreshMs?: number;
  /** Regions and cities are counted (DASHBOARD_GEO_CITIES). */
  cities: boolean;
  onClose: () => void;
  /** Shows the service's or router's requests in the request explorer. */
  onOpenRequests?: (by: GeoBy, name: string) => void;
  fetcher?: SpreadFetcherFactory;
  /** Picks a country; without it the shared selection is set directly. */
  onSelectCountry?: (country: string | null) => void;
}

function GeoWhereFrom({ reach, agentId, range, refreshMs, cities, onClose, onOpenRequests, fetcher = spreadFetcher, onSelectCountry }: GeoWhereFromProps) {
  const country = useSelected('country');
  const [picked, setLevel] = useState<GeoLevel>('country');
  const level: GeoLevel = cities ? picked : 'country';
  const narrowTo = level === 'country' ? undefined : (country ?? undefined);
  const fetch = useMemo(() => fetcher(reach.by, reach.name, level, narrowTo), [fetcher, reach.by, reach.name, level, narrowTo]);
  const read = useRangedRead({
    agentId,
    range,
    top: DRILL_TOP,
    fetcher: fetch,
    refreshMs,
    extraKey: `${reach.by}:${reach.name}|${level}|${narrowTo ?? ''}`,
  });
  const rows = useMemo(() => (read.data ? drillRows(read.data) : []), [read.data]);
  const note = collectionNote(read.data?.collection, read.data?.interval.from);
  const kind = reach.by === 'service' ? 'service' : 'router';
  const open = (p: GeoPath) => (onSelectCountry ? onSelectCountry(p.country ?? null) : selectionStore.select({ country: p.country ?? null }));
  const scope = narrowTo ? ` in ${countryName(narrowTo)}` : '';

  return (
    <Card role="group" aria-label={`Where ${reach.name} is reached from`} data-testid="geo-where-from">
      <CardHeader className="flex flex-row items-start justify-between gap-2 space-y-0 pb-2">
        <div className="min-w-0 space-y-1">
          <CardTitle className="flex items-center gap-2">
            <Icon icon={Compass} size="small" className="text-action-primary-background" />
            <span className="truncate">
              Where this {kind} is reached from{scope}
            </span>
          </CardTitle>
          <p className="truncate font-mono text-xs text-content-subtle" title={reach.name}>
            {reach.name}
          </p>
        </div>
        <div className="flex shrink-0 items-center gap-2">
          {onOpenRequests && (
            <Button size="small" appearance="secondary" onClick={() => onOpenRequests(reach.by, reach.name)}>
              Open requests
            </Button>
          )}
          <Button size="small" appearance="ghost" onClick={onClose} aria-label="Close where from" startIcon={X} />
        </div>
      </CardHeader>
      <CardContent className="space-y-3">
        {cities && (
          <SegmentedControl aria-label="Level" value={level} onValueChange={(v) => setLevel(v as GeoLevel)}>
            <SegmentedControl.Item value="country">Countries</SegmentedControl.Item>
            <SegmentedControl.Item value="region">Regions</SegmentedControl.Item>
            <SegmentedControl.Item value="city">Cities</SegmentedControl.Item>
          </SegmentedControl>
        )}
        {level !== 'country' && !narrowTo && (
          <p className="text-xs text-content-subtle">Pick a country in the table or on the map to narrow the {level === 'region' ? 'regions' : 'cities'} to it.</p>
        )}
        {note && <p className="text-xs text-content-subtle">{note}</p>}
        <ReadNotice read={read} what="where it is reached from" />
        {read.data && <DrillTable rows={rows} total={read.data.totals.requests ?? null} onOpen={open} label={`Places ${reach.name} is reached from`} />}
      </CardContent>
    </Card>
  );
}

export default memo(GeoWhereFrom);
