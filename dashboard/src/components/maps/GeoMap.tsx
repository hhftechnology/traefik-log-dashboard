// The interactive geography map: MapLibre GL JS drawing the app's country
// points on a globe of the configured basemap. The globe opens on the busiest
// country and turns slowly until someone uses it (globe.ts); the buttons
// under it fly to the countries with the most requests. Loaded only through a dynamic import, so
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
  Popup,
  setWorkerUrl,
  type GeoJSONSource,
  type MapLayerMouseEvent,
  type StyleSpecification,
} from 'maplibre-gl';
import 'maplibre-gl/dist/maplibre-gl.css';
// As it is, not "?worker&url": bundling this ready-made file again breaks it on
// the globe, and only in production builds.
import workerUrl from 'maplibre-gl/dist/maplibre-gl-worker.mjs?url';
import './map.css';
import type { FeatureCollection, Point } from 'geojson';
import { Globe, Minus, Plus } from 'lucide-react';
import { Button } from '@/yads/components/Button';
import { useMountEffect } from '@/hooks/useMountEffect';
import { themeStore } from '@/utils/stores/theme-store';
import { countryName } from '@/utils/geography';
import type { CountryProperties, PlacedCountry } from '@/utils/geo-features';
import { toFeatureCollection } from '@/utils/geo-features';
import { cn } from '@/yads/lib/cn';
import CountryFlag from '@/components/geo/CountryFlag';
import { flagUrl } from '@/components/geo/flags';
import { GLOBE_HEIGHT } from './globe-size';
import { enableSwipe, prefersReducedMotion, startSpin, wholeGlobeZoom, type Spin } from './globe';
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
  /** A place's name; countryName by default. City points (T27.6) have a path key as code, not a country code. */
  nameOf?: (code: string) => string;
}

/** How long the style and first tiles may take before the map gives up. */
const LOAD_TIMEOUT_MS = 20_000;
/** How long a lost WebGL context may take to come back. */
const CONTEXT_RESTORE_MS = 5_000;

/** How long a flight to a place takes, or no time at all under reduced motion. */
const flight = (ms: number) => (prefersReducedMotion() ? 0 : ms);
/** How many of the busiest countries get a button under the globe. */
const TOP_PLACES = 5;

function busiest(placed: readonly PlacedCountry[]): PlacedCountry[] {
  return [...placed].sort((a, b) => b.requests - a.requests).slice(0, TOP_PLACES);
}

/** What the popup over a chosen country says, with its flag. */
function popupContent(point: PlacedCountry, nameOf: (code: string) => string): HTMLElement {
  const line = document.createElement('span');
  line.className = 'flex items-center gap-2';
  const url = flagUrl(point.code.slice(0, 2));
  if (url) {
    const flag = document.createElement('img');
    flag.src = url;
    flag.alt = '';
    flag.className = 'h-3.5 w-5 rounded-xs ring-1 ring-content-primary/20';
    line.append(flag);
  }
  line.append(`${nameOf(point.code)}: ${point.requests.toLocaleString('en')} requests`);
  return line;
}

export default function GeoMap({ placed, provider, selected, onSelectCountry, onFailure, label, nameOf = countryName }: GeoMapProps) {
  const container = useRef<HTMLDivElement>(null);
  const mapRef = useRef<MapLibreMap | null>(null);
  const data = useRef<FeatureCollection<Point, CountryProperties>>(toFeatureCollection(placed));
  const chosen = useRef(selected);
  const handlers = useRef({ onSelectCountry, onFailure });
  handlers.current = { onSelectCountry, onFailure };
  const scan = useRef<() => void>(() => {});
  const popup = useRef<Popup | null>(null);
  const spin = useRef<Spin | null>(null);
  const spinAgain = useRef<() => void>(() => {});
  /** The globe turns again when the flight back to the whole of it lands. */
  const turnOnLanding = useRef(false);
  /** The last selection came from the map itself, which then stays where it is. */
  const pickedOnMap = useRef(false);
  const [places, setPlaces] = useState<VisiblePlace[]>([]);

  const startPlaces = placed;
  useMountEffect(() => {
    const el = container.current;
    if (!el) return undefined;
    let disposed = false;
    let loaded = false;
    let baseTiles = false;
    let failed = false;
    let spinning = false;
    let needsScan = true;
    let restoreTimer: ReturnType<typeof setTimeout> | undefined;
    const fail = (reason: MapFailure) => {
      if (disposed || failed) return;
      failed = true;
      handlers.current.onFailure(reason);
    };

    const theme = () => themeStore().getSnapshot().resolvedTheme;
    let shownTheme = theme();
    const transform = (_previous: StyleSpecification | undefined, next: StyleSpecification) =>
      withAppLayers(next, data.current, {
        theme: shownTheme,
        styleUrl: styleUrlFor(provider, shownTheme),
        colors: readColors(shownTheme),
        selected: chosen.current,
      });
    let map: MapLibreMap;
    try {
      map = new MapLibreMap({
        container: el,
        style: styleUrlFor(provider, shownTheme),
        transformStyle: transform,
        center: [10, 20],
        zoom: 0,
        attributionControl: {
          compact: false,
          customAttribution: provider.attribution ? attributionHtml(provider.attribution) : undefined,
        },
        maplibreLogo: false,
        // The page scrolls past the map: the wheel zooms it with Ctrl held.
        cooperativeGestures: true,
        dragRotate: false,
        pitchWithRotate: false,
        touchPitch: false,
        reduceMotion: prefersReducedMotion() || undefined,
        fadeDuration: prefersReducedMotion() ? 0 : 300,
      });
    } catch (err) {
      fail(err instanceof GPUInitializationError ? 'webgl' : 'style');
      return undefined;
    }
    mapRef.current = map;
    map.touchZoomRotate.disableRotation();
    map.keyboard.disableRotation();
    const removeSwipe = enableSwipe(map);

    // The turning globe. Whatever someone does with it ends the turn, and a
    // mouse over it holds it still, so that its circles can be read and hit.
    let hovered = false;
    spinAgain.current = () => {
      if (disposed || spinning || prefersReducedMotion()) return;
      spinning = true;
      spin.current = startSpin(map, () => {
        spinning = false;
        updateCamera();
        scan.current();
      });
      spin.current.setPaused(hovered);
    };
    const halt = () => {
      turnOnLanding.current = false;
      spin.current?.stop();
    };
    const onEnter = (e: PointerEvent) => {
      if (e.pointerType !== 'mouse') return;
      hovered = true;
      spin.current?.setPaused(true);
    };
    const onLeave = () => {
      hovered = false;
      spin.current?.setPaused(false);
    };
    el.addEventListener('pointerdown', halt);
    el.addEventListener('keydown', halt);
    el.addEventListener('pointerenter', onEnter);
    el.addEventListener('pointerleave', onLeave);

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
      for (const f of map.querySourceFeatures(APP_SOURCE)) {
        if (f.geometry.type !== 'Point') continue;
        const p = f.properties ?? {};
        const at = map.project(f.geometry.coordinates as [number, number]);
        // A query of the whole view misses places on a globe, so each one is
        // looked for where it would be. On the far side it is not drawn there.
        const drawn = map
          .queryRenderedFeatures([at.x, at.y], { layers: [CLUSTER_LAYER, POINT_LAYER] })
          .some((d) => (p.cluster ? d.properties?.cluster_id === p.cluster_id : d.properties?.code === p.code));
        if (!drawn) continue;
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
      // Opens on the selected country, or a little west of the busiest one, so
      // that it turns into view.
      const picked = startPlaces.find((c) => c.code === chosen.current);
      const first = picked ?? busiest(startPlaces)[0];
      const latitude = Math.max(-35, Math.min(35, first?.lat ?? 20));
      map.jumpTo({
        center: [(first?.lng ?? 25) - (picked || prefersReducedMotion() ? 0 : 25), latitude],
        zoom: wholeGlobeZoom(el.clientWidth, el.clientHeight, latitude),
      });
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
    map.once('idle', () => {
      if (!chosen.current) spinAgain.current();
    });
    map.on('moveend', () => {
      if (spinning) return;
      updateCamera();
      scan.current();
      if (turnOnLanding.current && !map.isMoving()) {
        turnOnLanding.current = false;
        spinAgain.current();
      }
    });
    map.on('click', CLUSTER_LAYER, async (e: MapLayerMouseEvent) => {
      const f = e.features?.[0];
      if (!f || f.geometry.type !== 'Point') return;
      const zoom = await map.getSource<GeoJSONSource>(APP_SOURCE)?.getClusterExpansionZoom(Number(f.properties?.cluster_id));
      if (disposed || zoom === undefined) return;
      map.easeTo({ center: f.geometry.coordinates as [number, number], zoom, duration: flight(400) });
    });
    map.on('click', POINT_LAYER, (e: MapLayerMouseEvent) => {
      const code = e.features?.[0]?.properties?.code;
      if (typeof code !== 'string') return;
      pickedOnMap.current = true;
      handlers.current.onSelectCountry(chosen.current === code ? null : code);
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
      spin.current?.stop();
      spin.current = null;
      removeSwipe();
      el.removeEventListener('pointerdown', halt);
      el.removeEventListener('keydown', halt);
      el.removeEventListener('pointerenter', onEnter);
      el.removeEventListener('pointerleave', onLeave);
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
      popup.current?.remove();
      if (point) {
        turnOnLanding.current = false;
        spin.current?.stop();
        popup.current = new Popup({ closeButton: false, closeOnClick: false, focusAfterOpen: false, offset: 20, locationOccludedOpacity: 0 })
          .setLngLat([point.lng, point.lat])
          .setDOMContent(popupContent(point, nameOf))
          .addTo(map);
        if (!pickedOnMap.current) {
          map.flyTo({
            center: [point.lng, point.lat],
            zoom: Math.max(map.getZoom(), Math.min(CLUSTER_MAX_ZOOM, 4)),
            duration: flight(1800),
          });
        }
      }
      pickedOnMap.current = false;
    }
  }, [placed, selected, nameOf]);

  const zoomBy = (step: number) => {
    turnOnLanding.current = false;
    spin.current?.stop();
    const map = mapRef.current;
    map?.easeTo({ zoom: map.getZoom() + step, duration: flight(300) });
  };
  const showWorld = () => {
    const map = mapRef.current;
    if (!map) return;
    spin.current?.stop();
    onSelectCountry(null);
    const { clientWidth, clientHeight } = map.getContainer();
    turnOnLanding.current = true;
    map.flyTo({ center: [map.getCenter().lng, 20], zoom: wholeGlobeZoom(clientWidth, clientHeight, 20), duration: flight(1200) });
  };

  return (
    <div className="flex flex-col gap-3">
      <div className={cn('globe-sky relative overflow-hidden rounded-lg border', GLOBE_HEIGHT)} data-testid="map-frame">
        <div ref={container} className="h-full w-full" role="region" aria-label={label} data-testid="geo-map" data-selected={selected ?? ''} />
        <div className="absolute right-2 top-2 flex flex-col gap-1">
          <Button appearance="secondary" startIcon={Plus} aria-label="Zoom in" onClick={() => zoomBy(1)} />
          <Button appearance="secondary" startIcon={Minus} aria-label="Zoom out" onClick={() => zoomBy(-1)} />
        </div>
      </div>
      <div className="flex flex-wrap gap-2" role="group" aria-label="Places with the most requests">
        <Button appearance="ghost" startIcon={Globe} onClick={showWorld}>
          World
        </Button>
        {busiest(placed).map((place) => (
          <Button
            key={place.code}
            appearance={place.code === selected ? 'secondary' : 'ghost'}
            aria-pressed={place.code === selected}
            onClick={() => onSelectCountry(place.code === selected ? null : place.code)}
          >
            <span className="flex items-center gap-2">
              <CountryFlag code={place.code.slice(0, 2)} small />
              {`${nameOf(place.code)} · ${place.requests.toLocaleString('en')}`}
            </span>
          </Button>
        ))}
      </div>
      <ul className="sr-only" aria-label="Places on the map" data-testid="map-places">
        {places.map((p) => (
          <li key={p.key} data-codes={p.codes.join(',')} data-requests={p.requests} data-x={p.x} data-y={p.y}>
            {p.codes.map(nameOf).join(', ')}: {p.requests.toLocaleString('en')} requests
          </li>
        ))}
      </ul>
    </div>
  );
}
