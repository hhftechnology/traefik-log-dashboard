// The interactive geography map: MapLibre GL JS drawing the app's country
// points on the configured basemap. Loaded only through a dynamic import, so
// the dashboard's first render never waits for MapLibre, its worker or tiles.
//
// One map per mount. Data and selection reach the map through one effect
// that updates the existing source and layer; the theme reaches it from the
// theme store as a diffed setStyle whose transformStyle carries the app's
// source and layers, so the camera stays where the user left it. Anything
// that keeps the map from drawing (no WebGL2, a style or tile failure, going
// offline) is reported through onFailure and the parent shows the fallback.
import { useEffect, useRef, useState } from 'react'; // eslint-disable-line no-restricted-syntax -- one effect hands new data and selection to the imperative map
import {
  GPUInitializationError,
  Map as MapLibreMap,
  NavigationControl,
  setWorkerUrl,
  type GeoJSONSource,
  type MapGeoJSONFeature,
  type MapLayerMouseEvent,
  type StyleSpecification,
} from 'maplibre-gl';
import 'maplibre-gl/dist/maplibre-gl.css';
import workerUrl from 'maplibre-gl/dist/maplibre-gl-worker.mjs?worker&url';
import type { FeatureCollection, Point } from 'geojson';
import { useMountEffect } from '@/hooks/useMountEffect';
import { themeStore } from '@/utils/stores/theme-store';
import { countryName } from '@/utils/geography';
import type { CountryProperties, PlacedCountry } from '@/utils/geo-features';
import { toFeatureCollection } from '@/utils/geo-features';
import {
  APP_SOURCE,
  CLUSTER_LAYER,
  CLUSTER_MAX_ZOOM,
  POINT_LAYER,
  SELECTED_LAYER,
  attributionHtml,
  readColors,
  styleUrlFor,
  withAppLayers,
  type MapProvider,
} from './mapStyle';

setWorkerUrl(workerUrl);

export type MapFailure = 'webgl' | 'style' | 'tiles' | 'offline';

/** A place the map shows at the current camera: one country or a cluster of them. */
export interface VisiblePlace {
  key: string;
  codes: string[];
  requests: number;
  /** Where the place is drawn, in CSS pixels from the map's top left (browser tests click there). */
  x: number;
  y: number;
}

export interface GeoMapProps {
  placed: readonly PlacedCountry[];
  provider: MapProvider;
  selected: string | null;
  onSelectCountry: (code: string | null) => void;
  onFailure: (reason: MapFailure) => void;
  label: string;
}

/** How long the style and first tiles may take before the map gives up. */
const LOAD_TIMEOUT_MS = 20_000;
/** How long a lost WebGL context may take to come back. */
const CONTEXT_RESTORE_MS = 5_000;

function reducedMotion(): boolean {
  return typeof window !== 'undefined' && !!window.matchMedia && window.matchMedia('(prefers-reduced-motion: reduce)').matches;
}

export default function GeoMap({ placed, provider, selected, onSelectCountry, onFailure, label }: GeoMapProps) {
  const container = useRef<HTMLDivElement>(null);
  const mapRef = useRef<MapLibreMap | null>(null);
  const data = useRef<FeatureCollection<Point, CountryProperties>>(toFeatureCollection(placed));
  const chosen = useRef(selected);
  const handlers = useRef({ onSelectCountry, onFailure });
  handlers.current = { onSelectCountry, onFailure };
  const scan = useRef<() => void>(() => {});
  const [places, setPlaces] = useState<VisiblePlace[]>([]);

  useMountEffect(() => {
    const el = container.current;
    if (!el) return undefined;
    let disposed = false;
    let loaded = false;
    let baseTiles = false;
    let failed = false;
    let moved = false;
    let needsScan = true;
    let restoreTimer: ReturnType<typeof setTimeout> | undefined;
    const fail = (reason: MapFailure) => {
      if (disposed || failed) return;
      failed = true;
      handlers.current.onFailure(reason);
    };

    const transform = (_previous: StyleSpecification | undefined, next: StyleSpecification) =>
      withAppLayers(next, data.current, readColors(), chosen.current);

    const theme = () => themeStore().getSnapshot().resolvedTheme;
    let shownTheme = theme();
    let map: MapLibreMap;
    try {
      map = new MapLibreMap({
        container: el,
        style: styleUrlFor(provider, shownTheme),
        transformStyle: transform,
        center: [10, 25],
        zoom: 1,
        attributionControl: {
          compact: false,
          customAttribution: provider.attribution ? attributionHtml(provider.attribution) : undefined,
        },
        maplibreLogo: false,
        reduceMotion: reducedMotion() || undefined,
        fadeDuration: reducedMotion() ? 0 : 300,
      });
    } catch (err) {
      fail(err instanceof GPUInitializationError ? 'webgl' : 'style');
      return undefined;
    }
    mapRef.current = map;
    map.addControl(new NavigationControl({ showCompass: false }), 'top-right');

    const loadTimer = setTimeout(() => {
      if (!loaded || !baseTiles) fail('tiles');
    }, LOAD_TIMEOUT_MS);

    const updateCamera = () => {
      const c = map.getCenter();
      el.dataset.center = `${c.lng.toFixed(4)},${c.lat.toFixed(4)}`;
      el.dataset.zoom = map.getZoom().toFixed(2);
    };

    const scanPlaces = async () => {
      const source = map.getSource<GeoJSONSource>(APP_SOURCE);
      if (!source || !map.getLayer(CLUSTER_LAYER)) return;
      const seen = new Set<string>();
      const found: Promise<VisiblePlace | null>[] = [];
      for (const f of map.queryRenderedFeatures({ layers: [CLUSTER_LAYER, POINT_LAYER] }) as MapGeoJSONFeature[]) {
        const p = f.properties ?? {};
        const at = f.geometry.type === 'Point' ? map.project(f.geometry.coordinates as [number, number]) : { x: NaN, y: NaN };
        const x = Math.round(at.x);
        const y = Math.round(at.y);
        if (p.cluster) {
          const id = Number(p.cluster_id);
          const key = `cluster-${id}`;
          if (seen.has(key)) continue;
          seen.add(key);
          found.push(
            source
              .getClusterLeaves(id, Number.MAX_SAFE_INTEGER, 0)
              .then((leaves) => ({
                key,
                codes: leaves.map((l) => String(l.properties?.code)).sort(),
                requests: Number(p.requests),
                x,
                y,
              }))
              .catch(() => null),
          );
        } else {
          const key = String(p.code);
          if (seen.has(key)) continue;
          seen.add(key);
          found.push(Promise.resolve({ key, codes: [key], requests: Number(p.requests), x, y }));
        }
      }
      const list = (await Promise.all(found)).filter((x): x is VisiblePlace => x !== null);
      if (!disposed) setPlaces(list.sort((a, b) => b.requests - a.requests || a.key.localeCompare(b.key)));
    };
    scan.current = () => {
      needsScan = true;
      map.triggerRepaint();
    };

    map.on('load', () => {
      loaded = true;
      if (!moved && data.current.features.length > 0) {
        let [w, s, e, n] = [180, 90, -180, -90];
        for (const f of data.current.features) {
          const [x, y] = f.geometry.coordinates;
          [w, s, e, n] = [Math.min(w, x), Math.min(s, y), Math.max(e, x), Math.max(n, y)];
        }
        map.fitBounds([w, s, e, n], { padding: 48, maxZoom: 3, duration: 0 });
      }
      updateCamera();
    });
    map.on('data', (e) => {
      if (e.dataType === 'source' && 'tile' in e && e.tile && e.sourceId !== APP_SOURCE) baseTiles = true;
    });
    map.on('error', (e) => {
      const sourceId = (e as { sourceId?: string }).sourceId;
      if (sourceId === APP_SOURCE) return;
      if (!loaded) fail('style');
      else if (sourceId && !baseTiles) fail('tiles');
    });
    map.on('idle', () => {
      // The state the browser tests read: camera, theme and app layers in use.
      updateCamera();
      el.dataset.theme = shownTheme;
      el.dataset.appLayers = String(map.getStyle()?.layers.filter((l) => l.id.startsWith('app-')).length ?? 0);
      if (!needsScan) return;
      needsScan = false;
      void scanPlaces();
    });
    map.on('movestart', (e) => {
      if ((e as { originalEvent?: unknown }).originalEvent) moved = true;
    });
    map.on('moveend', () => {
      updateCamera();
      scan.current();
    });
    map.on('click', CLUSTER_LAYER, async (e: MapLayerMouseEvent) => {
      const f = e.features?.[0];
      if (!f || f.geometry.type !== 'Point') return;
      moved = true;
      const zoom = await map.getSource<GeoJSONSource>(APP_SOURCE)?.getClusterExpansionZoom(Number(f.properties?.cluster_id));
      if (disposed || zoom === undefined) return;
      map.easeTo({ center: f.geometry.coordinates as [number, number], zoom, duration: reducedMotion() ? 0 : 400 });
    });
    map.on('click', POINT_LAYER, (e: MapLayerMouseEvent) => {
      const code = e.features?.[0]?.properties?.code;
      if (typeof code === 'string') handlers.current.onSelectCountry(chosen.current === code ? null : code);
    });
    for (const layer of [CLUSTER_LAYER, POINT_LAYER]) {
      map.on('mouseenter', layer, () => {
        map.getCanvas().style.cursor = 'pointer';
      });
      map.on('mouseleave', layer, () => {
        map.getCanvas().style.cursor = '';
      });
    }
    map.on('webglcontextlost', () => {
      restoreTimer = setTimeout(() => fail('webgl'), CONTEXT_RESTORE_MS);
    });
    map.on('webglcontextrestored', () => clearTimeout(restoreTimer));

    const onOffline = () => fail('offline');
    window.addEventListener('offline', onOffline);
    const unsubscribe = themeStore().subscribe(() => {
      if (disposed || theme() === shownTheme) return;
      shownTheme = theme();
      map.setStyle(styleUrlFor(provider, shownTheme), { diff: true, transformStyle: transform });
      scan.current();
    });

    return () => {
      disposed = true;
      clearTimeout(loadTimer);
      clearTimeout(restoreTimer);
      window.removeEventListener('offline', onOffline);
      unsubscribe();
      mapRef.current = null;
      map.remove();
    };
  });

  // eslint-disable-next-line no-restricted-syntax -- hands new data and the selection to the map that the mount effect made
  useEffect(() => {
    const map = mapRef.current;
    const next = toFeatureCollection(placed);
    const dataChanged = JSON.stringify(next) !== JSON.stringify(data.current);
    const selectionChanged = chosen.current !== selected;
    data.current = next;
    chosen.current = selected;
    if (container.current) container.current.dataset.selected = selected ?? '';
    if (!map) return;
    if (dataChanged) {
      map.getSource<GeoJSONSource>(APP_SOURCE)?.setData(next);
      scan.current();
    }
    if (selectionChanged && map.getLayer(SELECTED_LAYER)) {
      map.setFilter(SELECTED_LAYER, ['all', ['!', ['has', 'point_count']], ['==', ['get', 'code'], selected ?? '']]);
      const point = selected ? placed.find((c) => c.code === selected) : undefined;
      const shown =
        point && map.queryRenderedFeatures({ layers: [POINT_LAYER] }).some((f) => f.properties?.code === point.code);
      if (point && !shown) {
        map.easeTo({
          center: [point.lng, point.lat],
          zoom: Math.max(map.getZoom(), Math.min(CLUSTER_MAX_ZOOM, 4)),
          duration: reducedMotion() ? 0 : 400,
        });
      }
    }
  }, [placed, selected]);

  return (
    <div className="relative h-full w-full">
      <div ref={container} className="h-full w-full" role="region" aria-label={label} data-testid="geo-map" data-selected={selected ?? ''} />
      <ul className="sr-only" aria-label="Places on the map" data-testid="map-places">
        {places.map((p) => (
          <li key={p.key} data-codes={p.codes.join(',')} data-requests={p.requests} data-x={p.x} data-y={p.y}>
            {p.codes.map(countryName).join(', ')}: {p.requests.toLocaleString('en')} requests
          </li>
        ))}
      </ul>
    </div>
  );
}
