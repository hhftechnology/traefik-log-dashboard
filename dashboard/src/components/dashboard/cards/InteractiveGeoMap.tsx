// The geography map card (T18.3). It places the listed countries at their
// Natural Earth label points and draws them with MapLibre on the configured
// basemap (OpenFreeMap by default; ClientSettings.map), loaded lazily so the
// dashboard never waits for it. Clusters show the sum of their countries'
// requests. Clicking a country selects it the same way the table does
// (onSelectCountry), and the table and map highlight it together.
//
// When the browser has no WebGL2, is offline, the basemap is turned off or
// the style or tiles fail, the card shows a static outline with the same
// dots and a banner saying why; the table above always has the counts.
// Private, unknown and "other" requests never get a place on the map.
import { Suspense, memo, useMemo, useState } from 'react';
import { Globe } from 'lucide-react';
import { Icon } from '@/yads/components/Icon';
import { Card, CardContent, CardHeader, CardTitle } from '@/components/layout/SectionCard';
import { Button } from '@/yads/components/Button';
import { GeoMapSkeleton } from '@/components/maps/GeoMapSkeleton';
import { useConfig } from '@/utils/contexts/ConfigContext';
import { countryName } from '@/utils/geography';
import { placeCountries } from '@/utils/geo-features';
import type { GeoLocation } from '@/utils/types';
import MapFallback, { type FallbackReason } from '@/components/maps/MapFallback';
import type { MapFailure } from '@/components/maps/GeoMap';
import { hasWebGL2 } from '@/components/maps/mapStyle';
import { lazyPart } from '@/utils/lazy-part';

const GeoMap = lazyPart(() => import('@/components/maps/GeoMap'));

/** A city of the drill-down (T27.6): code is its path key, such as DE/BY/Munich. */
export interface CityPoint {
  code: string;
  name: string;
  requests: number;
  lng: number;
  lat: number;
}

interface Props {
  /** The listed countries: country is the ISO code, count the requests. */
  locations: GeoLocation[];
  selected?: string | null;
  onSelectCountry?: (code: string | null) => void;
  /** When set, the map draws these cities instead of the countries. */
  cities?: CityPoint[] | null;
  onSelectCity?: (code: string | null) => void;
}

function startReason(enabled: boolean): FallbackReason | null {
  if (!enabled) return 'disabled';
  if (typeof navigator !== 'undefined' && navigator.onLine === false) return 'offline';
  return hasWebGL2() ? null : 'webgl';
}

function InteractiveGeoMap({ locations, selected = null, onSelectCountry, cities = null, onSelectCity }: Props) {
  const { config } = useConfig();
  const provider = config.map;
  const [failure, setFailure] = useState<FallbackReason | null>(() => startReason(provider.enabled));
  const [attempt, setAttempt] = useState(0);
  const countries = useMemo(
    () => placeCountries(locations.map((l) => ({ code: l.country, requests: l.count }))),
    [locations],
  );
  const showCities = !!cities && cities.length > 0;
  const placed = useMemo(
    () => (showCities ? cities.map((c) => ({ code: c.code, requests: c.requests, lng: c.lng, lat: c.lat })) : countries.placed),
    [showCities, cities, countries.placed],
  );
  const unplaced = showCities ? [] : countries.unplaced;
  const cityNames = useMemo(() => new Map((cities ?? []).map((c) => [c.code, c.name])), [cities]);
  const nameOf = useMemo(() => (showCities ? (code: string) => cityNames.get(code) ?? code : countryName), [showCities, cityNames]);
  const select = (code: string | null) => (showCities ? onSelectCity?.(code) : onSelectCountry?.(code));
  const retry = () => {
    const next = startReason(provider.enabled);
    setFailure(next);
    if (next === null) setAttempt((n) => n + 1);
  };

  return (
    <Card role="group" aria-label={showCities ? 'Map of requests by city' : 'Map of requests by country'}>
      <CardHeader className="flex flex-row items-start justify-between space-y-0 pb-2">
        <div>
          <CardTitle>{showCities ? 'Map of requests by city' : 'Map of requests by country'}</CardTitle>
          <p className="text-xs text-content-subtle mt-1">
            {showCities
              ? 'Each city sits at its approximate point from the location database; nearby cities join into one circle with their summed requests.'
              : 'Each country sits at its centre; nearby countries join into one circle with their summed requests.'}
          </p>
        </div>
        <Icon icon={Globe} size="large" className="text-action-primary-background" />
      </CardHeader>
      <CardContent className="space-y-3">
        {failure ? (
          <MapFallback
            placed={placed}
            nameOf={nameOf}
            reason={failure}
            selected={selected}
            action={
              failure === 'disabled' ? undefined : (
                <Button appearance="secondary" size="small" onClick={retry}>
                  Try the map again
                </Button>
              )
            }
          />
        ) : (
          <Suspense fallback={<GeoMapSkeleton />}>
            <GeoMap
              key={attempt}
              placed={placed}
              provider={provider}
              selected={selected}
              onSelectCountry={select}
              onFailure={(reason: MapFailure) => setFailure(reason)}
              label={showCities ? 'Globe of requests by city' : 'Globe of requests by country'}
              nameOf={nameOf}
            />
          </Suspense>
        )}
        {unplaced.length > 0 && (
          <p className="text-xs text-content-subtle" data-testid="map-unplaced">
            Not on the map (no known centre): {unplaced.map((c) => `${countryName(c.code)} (${c.code})`).join(', ')}.
          </p>
        )}
      </CardContent>
    </Card>
  );
}

export default memo(InteractiveGeoMap);
