// The geography drill-down's state and reads (T27.6): where it stands (the
// country comes from the dashboard's shared selection, the region and city
// are its own), and the places and the services or routers of that place
// for the selected agent and range. The places are read at the city level
// too, so the map can draw the cities of the region while a city is open.
import { useCallback, useEffect, useMemo, useRef, useState } from 'react'; // eslint-disable-line no-restricted-syntax
import type { SummaryRange } from '@/hooks/useSummaries';
import { useRangedRead, type RangedFetcher, type RangedState } from '@/hooks/useRangedRead';
import { selectionStore, useSelected } from '@/utils/stores/selection-store';
import {
  breakdownFetcher,
  DRILL_TOP,
  parsePath,
  pathKey,
  placesFetcher,
  type GeoBy,
  type GeographyBreakdown,
  type GeographyPlaces,
  type GeoPath,
} from '@/utils/geo-drill';

export interface GeoDrillFetchers {
  places: (path: GeoPath) => RangedFetcher<GeographyPlaces>;
  services: (path: GeoPath, by: GeoBy) => RangedFetcher<GeographyBreakdown>;
}

export interface UseGeoDrillOptions {
  agentId?: string | null;
  range: SummaryRange;
  refreshMs?: number;
  breakdown: boolean;
  cities: boolean;
  enabled?: boolean;
  fetchers?: GeoDrillFetchers;
  /** The place key kept in the address (T27.7); without it the place is kept here. */
  urlKey?: string | null;
  setUrlKey?: (key: string | null) => void;
}

export interface GeoDrillState {
  path: GeoPath;
  setPath: (path: GeoPath) => void;
  by: GeoBy;
  setBy: (by: GeoBy) => void;
  breakdown: boolean;
  cities: boolean;
  /** Regions of the country, or cities of the region (also while a city is open). */
  places: RangedState<GeographyPlaces>;
  /** Services or routers of the open place. */
  services: RangedState<GeographyBreakdown>;
}

const SERVER: GeoDrillFetchers = { places: placesFetcher, services: breakdownFetcher };

export function useGeoDrill({ agentId, range, refreshMs, breakdown, cities, enabled = true, fetchers = SERVER, urlKey, setUrlKey }: UseGeoDrillOptions): GeoDrillState {
  const country = useSelected('country');
  // Kept in the address when the caller keeps it there, here otherwise.
  const [localKey, setLocalKey] = useState<string | null>(null);
  const kept = setUrlKey ? (urlKey ?? null) : localKey;
  const keep = setUrlKey ?? setLocalKey;
  const fromKey = parsePath(kept);
  // A place opened from the address (a reload or a shared link) selects its
  // country once, so the table and the map show it too.
  const adopted = useRef(false);
  // eslint-disable-next-line no-restricted-syntax -- selects the address's country in the shared store once, after the first render
  useEffect(() => {
    if (adopted.current || !fromKey.country) return;
    adopted.current = true;
    if (!selectionStore.getState().country) selectionStore.select({ country: fromKey.country });
  }, [fromKey.country]);
  // The region and city belong to the country they were opened under.
  const path: GeoPath = useMemo(() => {
    if (!country) return {};
    if (fromKey.country !== country) return { country };
    return fromKey;
  }, [country, kept]);
  const setPath = useCallback(
    (next: GeoPath) => {
      if ((next.country ?? null) !== selectionStore.getState().country) selectionStore.select({ country: next.country ?? null });
      keep(next.country ? pathKey(next) : null);
    },
    [keep],
  );
  const [by, setBy] = useState<GeoBy>('service');
  // Places one level down; at a city, the cities of its region.
  const placesPath: GeoPath = path.city ? { country: path.country, region: path.region } : path;
  const placesKey = pathKey(placesPath);
  const key = pathKey(path);
  const placeFetch = useMemo(() => fetchers.places(placesPath), [fetchers, placesKey]);
  const serviceFetch = useMemo(() => fetchers.services(path, by), [fetchers, key, by]);
  const on = enabled && breakdown && !!path.country;
  const places = useRangedRead({ agentId, range, top: DRILL_TOP, fetcher: placeFetch, refreshMs, enabled: on && cities, extraKey: placesKey });
  const services = useRangedRead({ agentId, range, top: DRILL_TOP, fetcher: serviceFetch, refreshMs, enabled: on, extraKey: `${key}|${by}` });
  return { path, setPath, by, setBy, breakdown, cities, places, services };
}
