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

interface Props {
  /** The listed countries: country is the ISO code, count the requests. */
  locations: GeoLocation[];
  selected?: string | null;
  onSelectCountry?: (code: string | null) => void;
}

function startReason(enabled: boolean): FallbackReason | null {
  if (!enabled) return 'disabled';
  if (typeof navigator !== 'undefined' && navigator.onLine === false) return 'offline';
  return hasWebGL2() ? null : 'webgl';
}

function InteractiveGeoMap({ locations, selected = null, onSelectCountry }: Props) {
  const { config } = useConfig();
  const provider = config.map;
  const [failure, setFailure] = useState<FallbackReason | null>(() => startReason(provider.enabled));
  const [attempt, setAttempt] = useState(0);
  const { placed, unplaced } = useMemo(
    () => placeCountries(locations.map((l) => ({ code: l.country, requests: l.count }))),
    [locations],
  );
  const select = (code: string | null) => onSelectCountry?.(code);
  const retry = () => {
    const next = startReason(provider.enabled);
    setFailure(next);
    if (next === null) setAttempt((n) => n + 1);
  };

  return (
    <Card role="group" aria-label="Map of requests by country">
      <CardHeader className="flex flex-row items-start justify-between space-y-0 pb-2">
        <div>
          <CardTitle>Map of requests by country</CardTitle>
          <p className="text-xs text-content-subtle mt-1">
            Each country sits at its centre; nearby countries join into one circle with their summed requests.
          </p>
        </div>
        <Icon icon={Globe} size="large" className="text-action-primary-background" />
      </CardHeader>
      <CardContent className="space-y-3">
        {failure ? (
          <MapFallback
            placed={placed}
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
              label="Globe of requests by country"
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
