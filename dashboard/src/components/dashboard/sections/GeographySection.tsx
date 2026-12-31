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
import { memo, Suspense, lazy, useMemo } from 'react';
import { AlertTriangle, Globe, Lock } from 'lucide-react';
import { Card, CardContent, CardHeader, CardTitle } from '@/components/layout/SectionCard';
import { Skeleton } from '@/yads/components/Skeleton';
import { formatFullNumber } from '@/yads/components/Chart';
import TimeRangeControl from '@/components/dashboard/TimeRangeControl';
import SummaryStatus from '@/components/dashboard/SummaryStatus';
import LocationTable from '@/components/dashboard/cards/LocationTable';
import type { GeoDiagnostic } from '@/hooks/useGeoLocation';
import type { GeographyState } from '@/hooks/useGeography';
import type { SummaryRange } from '@/hooks/useSummaries';
import { countryName, locationRows, mapLocations, type GeographySummary } from '@/utils/geography';
import { selectionStore, useSelected } from '@/utils/stores/selection-store';
import { useConfig } from '@/utils/contexts/ConfigContext';

const InteractiveGeoMap = lazy(() => import('../cards/InteractiveGeoMap'));

export interface GeographySectionProps {
  geography: GeographyState;
  range: SummaryRange;
  onRangeChange: (range: SummaryRange) => void;
  diagnostic?: GeoDiagnostic | null;
  /** The user lacks geography:read: nothing is read and the section says so. */
  denied?: boolean;
}

function Diagnostic({ diagnostic }: { diagnostic: GeoDiagnostic }) {
  return (
    <Card className="border-warning/40 bg-warning-muted" role="status" data-testid="geo-diagnostic" data-reason={diagnostic.reason}>
      <CardContent className="p-4">
        <div className="flex items-start gap-3">
          <AlertTriangle className="h-4 w-4 mt-0.5 text-warning" aria-hidden />
          <div className="space-y-1 text-sm">
            <p className="font-medium text-warning">{diagnostic.message}</p>
            {diagnostic.providerHint && <p className="text-warning/80">{diagnostic.providerHint}</p>}
          </div>
        </div>
      </CardContent>
    </Card>
  );
}

const selectCountry = (code: string | null) => selectionStore.select({ country: code });

function Figures({ data }: { data: GeographySummary }) {
  const selected = useSelected('country');
  const setSelected = selectCountry;
  const { countryOutlines } = useConfig().config;
  const rows = useMemo(() => locationRows(data), [data]);
  const locations = useMemo(() => mapLocations(data), [data]);
  const chosen = selected ? data.countries.find((c) => c.code === selected) ?? null : null;

  return (
    <>
      <Card className="hover:shadow-md transition-shadow" role="group" aria-label="Requests by location">
        <CardHeader className="flex flex-row items-start justify-between space-y-0 pb-2">
          <div>
            <CardTitle className="text-sm font-semibold uppercase tracking-wide">Requests by location</CardTitle>
            <p className="text-xs text-content-subtle mt-1">
              Countries are worked out on the server when each request arrives. Cities are not recorded.
            </p>
          </div>
          <Globe className="h-5 w-5 text-action-primary-background" aria-hidden />
        </CardHeader>
        <CardContent className="space-y-3">
          <LocationTable rows={rows} total={data.total} selected={selected} onSelectCountry={setSelected} outlines={countryOutlines} />
          {chosen && (
            <p className="text-sm" role="status" data-testid="selected-country">
              {countryName(chosen.code)} ({chosen.code}): {formatFullNumber(chosen.requests)} requests
              {data.total ? `, ${((chosen.requests / data.total) * 100).toFixed(1)}% of the total` : ''}
            </p>
          )}
        </CardContent>
      </Card>

      {locations.length > 0 && (
        <Suspense
          fallback={(
            <div className="h-[500px] rounded-lg border bg-surface-background-primary p-6">
              <Skeleton className="h-full w-full" />
            </div>
          )}
        >
          <InteractiveGeoMap locations={locations} selected={selected} onSelectCountry={setSelected} />
        </Suspense>
      )}
    </>
  );
}

function GeographySection({ geography, range, onRangeChange, diagnostic = null, denied = false }: GeographySectionProps) {
  const { data, loading, error, reload } = geography;
  return (
    <section className="space-y-6" aria-labelledby="geography-heading">
      <header className="flex flex-col gap-3 md:flex-row md:items-start md:justify-between">
        <h2 id="geography-heading" className="text-base font-semibold">Geography</h2>
        <TimeRangeControl value={range} onChange={onRangeChange} interval={data?.interval ?? null} />
      </header>
      {denied ? (
        <div role="status" className="flex flex-col items-center gap-2 rounded-lg border bg-surface-background-primary py-12 text-center text-content-subtle">
          <Lock className="h-6 w-6" aria-hidden />
          <p className="text-sm font-medium text-content-primary">You don’t have permission to see locations.</p>
          <p className="text-xs">Ask an administrator for the geography permission.</p>
        </div>
      ) : (
        <>
          {diagnostic && <Diagnostic diagnostic={diagnostic} />}
          {data ? <Figures data={data} /> : <SummaryStatus loading={loading} error={error} onRetry={reload} />}
        </>
      )}
    </section>
  );
}

export default memo(GeographySection);
