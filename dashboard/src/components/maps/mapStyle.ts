// The app's globe and layers on top of a provider's MapLibre style. The
// palettes here are the one place with raw colors: they paint a picture of
// the earth, and MapLibre takes no CSS variables. Every app source
// and layer id starts with "app-", so a theme switch (a diffed setStyle with
// transformStyle) can carry them from the old style to the new one and the
// camera never moves. Clusters sum the countries' requests through
// clusterProperties: point_count counts countries, not requests.
import type {
  CircleLayerSpecification,
  ExpressionSpecification,
  GeoJSONSourceSpecification,
  LayerSpecification,
  StyleSpecification,
  SymbolLayerSpecification,
} from 'maplibre-gl';
import type { FeatureCollection, Point } from 'geojson';
import type { CountryProperties } from '@/utils/geo-features';
import { DEFAULT_CLIENT_SETTINGS } from '@/utils/config/runtime-config';

export interface MapProvider {
  enabled: boolean;
  lightStyleUrl: string;
  darkStyleUrl: string;
  /** Plain text, shown escaped; never HTML. */
  attribution: string;
}

export type MapTheme = 'light' | 'dark';

export const APP_SOURCE = 'app-locations';
export const CLUSTER_LAYER = 'app-clusters';
export const CLUSTER_LABEL_LAYER = 'app-cluster-labels';
export const POINT_LAYER = 'app-points';
export const POINT_LABEL_LAYER = 'app-point-labels';
export const SELECTED_LAYER = 'app-selected';
export const GLOW_LAYER = 'app-glow';
export const PULSE_LAYER = 'app-pulse';
/** Above this zoom every country is drawn on its own. */
export const CLUSTER_MAX_ZOOM = 6;

/** The basemaps used unless the server's owner chooses others. */
const DEFAULT_STYLES: Record<MapTheme, string> = {
  light: DEFAULT_CLIENT_SETTINGS.map.lightStyleUrl,
  dark: DEFAULT_CLIENT_SETTINGS.map.darkStyleUrl,
};

/** Colors for the default basemaps, whose own dark style is close to black on black. */
interface Palette {
  land: string;
  forest: string;
  water: string;
  border: string;
  road: string;
  label: string;
  halo: string;
  sky: string;
  horizon: string;
}

const PALETTES: Record<MapTheme, Palette> = {
  light: {
    land: '#fbf5ea',
    forest: '#e6ecd3',
    water: '#a9cfe6',
    border: '#a08d7c',
    road: '#e3d5c3',
    label: '#3c2a21',
    halo: '#fffaf2',
    sky: '#7fb8dc',
    horizon: '#ffffff',
  },
  dark: {
    land: '#6484a8',
    forest: '#668ea0',
    water: '#1a3f6b',
    border: '#d3e2f2',
    road: '#86a3c2',
    label: '#ffffff',
    halo: '#16283f',
    sky: '#2f6fb0',
    horizon: '#8fc6ff',
  },
};

export interface MapColors {
  marker: string;
  markerText: string;
  outline: string;
  selected: string;
}

/** Whether the browser can make a WebGL2 context; the context is released at once. */
export function hasWebGL2(): boolean {
  if (typeof document === 'undefined') return false;
  try {
    const gl = document.createElement('canvas').getContext('webgl2');
    if (!gl) return false;
    gl.getExtension('WEBGL_lose_context')?.loseContext();
    return true;
  } catch {
    return false;
  }
}

/** The style URL for a theme. */
export function styleUrlFor(provider: MapProvider, theme: MapTheme): string {
  return theme === 'dark' ? provider.darkStyleUrl : provider.lightStyleUrl;
}

/** The configured credit as safe HTML for the attribution control. */
export function attributionHtml(text: string): string {
  return text.replace(/[&<>"']/g, (c) => `&#${c.charCodeAt(0)};`);
}

/**
 * Turns a CSS color, such as a YADS token in oklch(), into rgb() that the
 * style parser accepts, by painting it on a 1x1 canvas.
 */
export function cssColor(value: string, fallback: string): string {
  if (typeof document === 'undefined' || !value) return fallback;
  const canvas = document.createElement('canvas');
  canvas.width = 1;
  canvas.height = 1;
  const ctx = canvas.getContext('2d', { willReadFrequently: true });
  if (!ctx) return fallback;
  ctx.fillStyle = fallback;
  ctx.fillStyle = value;
  ctx.fillRect(0, 0, 1, 1);
  const [r, g, b, a] = ctx.getImageData(0, 0, 1, 1).data;
  return `rgba(${r}, ${g}, ${b}, ${(a / 255).toFixed(3)})`;
}

/**
 * The marker colors for a theme. Light takes the YADS tokens on <html>. On the
 * dark globe requests glow amber, because the chart blue sinks into the sea.
 */
export function readColors(theme: MapTheme): MapColors {
  if (theme === 'dark') return { marker: '#ffb84d', markerText: '#2a1600', outline: '#fff1d6', selected: '#ffffff' };
  const css = typeof document === 'undefined' ? null : getComputedStyle(document.documentElement);
  const token = (name: string) => css?.getPropertyValue(name).trim() ?? '';
  return {
    marker: cssColor(token('--data-viz-categorical-01'), 'rgb(37, 99, 235)'),
    markerText: cssColor(token('--content-inverse'), 'rgb(255, 255, 255)'),
    outline: cssColor(token('--surface-canvas'), 'rgb(255, 255, 255)'),
    selected: cssColor(token('--content-primary'), 'rgb(17, 24, 39)'),
  };
}

/** The app's GeoJSON source: one point per country, clustered with request sums. */
export function appSource(data: FeatureCollection<Point, CountryProperties>): GeoJSONSourceSpecification {
  return {
    type: 'geojson',
    data,
    cluster: true,
    clusterRadius: 45,
    clusterMaxZoom: CLUSTER_MAX_ZOOM,
    clusterProperties: { requests: ['+', ['get', 'requests']] },
  };
}

/** Marker radius by request count, times `scale`. */
export function markerRadius(scale: number): ExpressionSpecification {
  return ['interpolate', ['linear'], ['sqrt', ['get', 'requests']], 1, 9 * scale, 30, 18 * scale, 300, 30 * scale];
}

const RADIUS = markerRadius(1);

/**
 * The app's layers. Labels show requests, never point_count; they need the
 * style's glyphs, so they use a font stack the base style already uses and
 * are left out when the style has no glyphs (the circles still show).
 */
export function appLayers(colors: MapColors, font: string[] | null, selected: string | null): LayerSpecification[] {
  // The light around every circle, and the ring that grows out of it while
  // the globe turns (globe.ts).
  const glow: CircleLayerSpecification = {
    id: GLOW_LAYER,
    type: 'circle',
    source: APP_SOURCE,
    paint: { 'circle-color': colors.marker, 'circle-radius': markerRadius(2.6), 'circle-blur': 1, 'circle-opacity': 0.5 },
  };
  const pulse: CircleLayerSpecification = {
    id: PULSE_LAYER,
    type: 'circle',
    source: APP_SOURCE,
    paint: { 'circle-color': colors.marker, 'circle-radius': RADIUS, 'circle-opacity': 0 },
  };
  const cluster: CircleLayerSpecification = {
    id: CLUSTER_LAYER,
    type: 'circle',
    source: APP_SOURCE,
    filter: ['has', 'point_count'],
    paint: {
      'circle-color': colors.marker,
      'circle-radius': RADIUS,
      'circle-stroke-width': 2,
      'circle-stroke-color': colors.outline,
    },
  };
  const point: CircleLayerSpecification = {
    id: POINT_LAYER,
    type: 'circle',
    source: APP_SOURCE,
    filter: ['!', ['has', 'point_count']],
    paint: {
      'circle-color': colors.marker,
      'circle-radius': RADIUS,
      'circle-stroke-width': 2,
      'circle-stroke-color': colors.outline,
    },
  };
  const ring: CircleLayerSpecification = {
    id: SELECTED_LAYER,
    type: 'circle',
    source: APP_SOURCE,
    filter: ['all', ['!', ['has', 'point_count']], ['==', ['get', 'code'], selected ?? '']],
    paint: {
      'circle-color': 'rgba(0, 0, 0, 0)',
      'circle-radius': ['+', RADIUS, 4],
      'circle-stroke-width': 3,
      'circle-stroke-color': colors.selected,
    },
  };
  const layers: LayerSpecification[] = [glow, pulse, cluster, point, ring];
  if (font) {
    const label = (id: string, filter: SymbolLayerSpecification['filter']): SymbolLayerSpecification => ({
      id,
      type: 'symbol',
      source: APP_SOURCE,
      filter,
      layout: {
        'text-field': ['number-format', ['get', 'requests'], { locale: 'en' }],
        'text-font': font,
        'text-size': 12,
        'text-allow-overlap': true,
        'text-ignore-placement': true,
      },
      paint: { 'text-color': colors.markerText },
    });
    layers.push(label(CLUSTER_LABEL_LAYER, ['has', 'point_count']), label(POINT_LABEL_LAYER, ['!', ['has', 'point_count']]));
  }
  return layers;
}

/** An upright font stack the style itself uses for text, or null when it has none. */
export function styleFont(style: StyleSpecification): string[] | null {
  if (!style.glyphs) return null;
  for (const layer of style.layers) {
    if (layer.type !== 'symbol') continue;
    const font = layer.layout?.['text-font'];
    if (Array.isArray(font) && font.length > 0 && font.every((f) => typeof f === 'string' && !/italic/i.test(f))) return font as string[];
  }
  return null;
}

/** One layer of a default basemap in the globe's colors. */
function recolorLayer(layer: LayerSpecification, colors: Palette): LayerSpecification {
  const sourceLayer = 'source-layer' in layer ? layer['source-layer'] : undefined;
  switch (layer.type) {
    case 'background':
      return { ...layer, paint: { 'background-color': colors.land } };
    case 'fill': {
      const color = sourceLayer === 'water' ? colors.water : /wood|park/.test(layer.id) ? colors.forest : colors.land;
      return { ...layer, paint: { 'fill-color': color } };
    }
    case 'line': {
      const color = sourceLayer === 'boundary' ? colors.border : sourceLayer === 'waterway' ? colors.water : colors.road;
      return { ...layer, paint: { ...layer.paint, 'line-color': color } };
    }
    case 'symbol':
      return {
        ...layer,
        paint: {
          ...layer.paint,
          'text-color': colors.label,
          'text-halo-color': colors.halo,
          'text-halo-width': 1.4,
          'text-halo-blur': 0,
        },
      };
    default:
      return layer;
  }
}

export interface GlobeStyleOptions {
  theme: MapTheme;
  /** The address the style came from. One the owner chose keeps its own colors. */
  styleUrl: string;
  colors: MapColors;
  selected: string | null;
}

/**
 * The provider's style on a globe, with the app's source and layers on top.
 * Used both for the first style and as transformStyle on a theme switch, so
 * nothing the app added is lost and the camera stays where it was.
 */
export function withAppLayers(
  next: StyleSpecification,
  data: FeatureCollection<Point, CountryProperties>,
  { theme, styleUrl, colors, selected }: GlobeStyleOptions,
): StyleSpecification {
  const palette = PALETTES[theme];
  const sources = Object.fromEntries(Object.entries(next.sources).filter(([id]) => !id.startsWith('app-')));
  const own = next.layers.filter((l) => !l.id.startsWith('app-'));
  const base = styleUrl === DEFAULT_STYLES[theme] ? own.map((l) => recolorLayer(l, palette)) : own;
  return {
    ...next,
    projection: { type: 'globe' },
    sky: {
      'sky-color': palette.sky,
      'horizon-color': palette.horizon,
      'atmosphere-blend': ['interpolate', ['linear'], ['zoom'], 0, 1, 4, 0.8, 6, 0],
    },
    sources: { ...sources, [APP_SOURCE]: appSource(data) },
    layers: [...base, ...appLayers(colors, styleFont(next), selected)],
  };
}
