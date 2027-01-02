'use client';

// Geography: requests by country for the selected range, from the server's
// summaries (getGeographyCountries). The table is the main view; the map
// card (T18.3) draws the same countries. Both read the dashboard's shared
// selection (T18.5, D#184), so a country picked in either, or in the
// clients' country ranking, is highlighted in all of them. The browser looks
// nothing up and never retries on refresh (issue 232): what may be missing is
// explained from the server's own status, not guessed from failed lookups.
//
// Every row adds up to the server's total: countries, the countries past
// the list, private addresses and addresses with no known country. Private
// and unknown requests never get a country or a place on the map.
import { memo, Suspense, useMemo, type ReactNode } from 'react';
import { Globe, Lock } from 'lucide-react';
import { Banner } from '@/yads/components/Banner';
import { Icon } from '@/yads/components/Icon';
import { Card, CardContent, CardHeader, CardTitle } from '@/components/layout/SectionCard';
import { GeoMapSkeleton } from '@/components/maps/GeoMapSkeleton';
import { formatFullNumber } from '@/yads/components/Chart';
import TimeRangeControl from '@/components/dashboard/TimeRangeControl';
import SummaryStatus from '@/components/dashboard/SummaryStatus';
import CountryFlag from '@/components/geo/CountryFlag';
import LocationTable from '@/components/dashboard/cards/LocationTable';
import type { GeoDiagnostic } from '@/hooks/useGeoLocation';
import type { GeographyState } from '@/hooks/useGeography';
import type { SummaryRange } from '@/hooks/useSummaries';
import { countryName, locationRows, mapLocations, type GeographySummary } from '@/utils/geography';
import { selectionStore, useSelected } from '@/utils/stores/selection-store';
import type { GeoDrillState } from '@/hooks/useGeoDrill';
import { cityPoints, parsePath, pathKey, type GeoBy } from '@/utils/geo-drill';
import { lazyPart } from '@/utils/lazy-part';

const InteractiveGeoMap = lazyPart(() => import('../cards/InteractiveGeoMap'));
const GeoDrillDown = lazyPart(() => import('../cards/GeoDrillDown'));

export interface GeographySectionProps {
  geography: GeographyState;
  range: SummaryRange;
  onRangeChange: (range: SummaryRange) => void;
  diagnostic?: GeoDiagnostic | null;
  /** The user lacks geography:read: nothing is read and the section says so. */
  denied?: boolean;
  /** The drill-down by region, city, service and router (T27.6). */
  drill?: GeoDrillState | null;
  onWhereFrom?: (by: GeoBy, name: string) => void;
  /** Where a service or router is reached from (T27.7), shown above the figures. */
  whereFrom?: ReactNode;
}

function Diagnostic({ diagnostic }: { diagnostic: GeoDiagnostic }) {
  return (
    <div role="status" data-testid="geo-diagnostic" data-reason={diagnostic.reason}>
      <Banner type="warning" title={diagnostic.message}>
        {diagnostic.providerHint}
      </Banner>
    </div>
  );
}

/** The map card while its code loads. */
function GeoMapCardSkeleton() {
  return (
    <Card>
      <CardContent className="p-4">
        <GeoMapSkeleton />
      </CardContent>
    </Card>
  );
}

const selectCountry = (code: string | null) => selectionStore.select({ country: code });

function Figures({ data, drill = null, onWhereFrom }: { data: GeographySummary; drill?: GeoDrillState | null; onWhereFrom?: GeographySectionProps['onWhereFrom'] }) {
  const selected = useSelected('country');
  // With the drill-down, a country is picked through it, so the address
  // changes with the selection and no region or city of another country
  // stays in it.
  const setPath = drill?.setPath;
  const setSelected = useMemo(
    () => (setPath ? (code: string | null) => setPath(code ? { country: code } : {}) : selectCountry),
    [setPath],
  );
  const rows = useMemo(() => locationRows(data), [data]);
  const locations = useMemo(() => mapLocations(data), [data]);
  const chosen = selected ? data.countries.find((c) => c.code === selected) ?? null : null;
  // Inside a region, the map draws its cities (T27.6).
  const cities = useMemo(() => (drill?.path.region ? cityPoints(drill.places.data) : null), [drill?.path.region, drill?.places.data]);
  const selectedCity = drill?.path.city ? pathKey(drill.path) : null;
  const openCity = (code: string | null) => {
    if (!drill) return;
    const { country, region } = drill.path;
    const city = code ? parsePath(code).city : undefined;
    drill.setPath({ country, region, city });
  };

  return (
    <>
      <Card role="group" aria-label="Requests by location">
        <CardHeader className="flex flex-row items-start justify-between space-y-0 pb-2">
          <div>
            <CardTitle>Requests by location</CardTitle>
            <p className="text-xs text-content-subtle mt-1">
              Countries are worked out on the server when each request arrives.
              {drill?.cities ? ' Pick a country to see its regions, cities, services and routers.' : ' Cities are not recorded.'}
            </p>
          </div>
          <Icon icon={Globe} size="large" className="text-action-primary-background" />
        </CardHeader>
        <CardContent className="space-y-3">
          <LocationTable rows={rows} total={data.total} selected={selected} onSelectCountry={setSelected} />
          {chosen && (
            <p className="flex items-center gap-2 text-sm" role="status" data-testid="selected-country">
              <CountryFlag code={chosen.code} />
              <span>
                {countryName(chosen.code)} ({chosen.code}): {formatFullNumber(chosen.requests)} requests
                {data.total ? `, ${((chosen.requests / data.total) * 100).toFixed(1)}% of the total` : ''}
              </span>
            </p>
          )}
        </CardContent>
      </Card>

      {drill && drill.path.country && (
        <Suspense fallback={null}>
          <GeoDrillDown drill={drill} onWhereFrom={onWhereFrom} />
        </Suspense>
      )}

      {locations.length > 0 && (
        <Suspense fallback={<GeoMapCardSkeleton />}>
          <InteractiveGeoMap
            locations={locations}
            selected={cities && cities.length > 0 ? selectedCity : selected}
            onSelectCountry={setSelected}
            cities={cities}
            onSelectCity={openCity}
          />
        </Suspense>
      )}
    </>
  );
}

function GeographySection({ geography, range, onRangeChange, diagnostic = null, denied = false, drill = null, onWhereFrom, whereFrom = null }: GeographySectionProps) {
  const { data, loading, error, reload } = geography;
  return (
    <section className="space-y-4" aria-labelledby="geography-heading">
      <header className="flex flex-col gap-3 md:flex-row md:items-start md:justify-between">
        <h2 id="geography-heading" className="text-base font-semibold">Geography</h2>
        <TimeRangeControl value={range} onChange={onRangeChange} interval={data?.interval ?? null} />
      </header>
      {denied ? (
        <div role="status" className="flex flex-col items-center gap-2 rounded-lg border bg-surface-background-primary py-12 text-center text-content-subtle">
          <Icon icon={Lock} size="x-large" />
          <p className="text-sm font-semibold text-content-primary">You don’t have permission to see locations.</p>
          <p className="text-xs">Ask an administrator for the geography permission.</p>
        </div>
      ) : (
        <>
          {diagnostic && <Diagnostic diagnostic={diagnostic} />}
          {whereFrom}
          {data ? <Figures data={data} drill={drill} onWhereFrom={onWhereFrom} /> : <SummaryStatus tab="geography" loading={loading} error={error} onRetry={reload} />}
        </>
      )}
    </section>
  );
}

export default memo(GeographySection);
