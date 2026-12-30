// The app's layers on top of a provider's MapLibre style. Every app source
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
/** Above this zoom every country is drawn on its own. */
export const CLUSTER_MAX_ZOOM = 6;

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

/** The marker colors for the current theme, from the YADS tokens on <html>. */
export function readColors(): MapColors {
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

const RADIUS: ExpressionSpecification = ['interpolate', ['linear'], ['sqrt', ['get', 'requests']], 1, 9, 30, 18, 300, 30];

/**
 * The app's layers. Labels show requests, never point_count; they need the
 * style's glyphs, so they use a font stack the base style already uses and
 * are left out when the style has no glyphs (the circles still show).
 */
export function appLayers(colors: MapColors, font: string[] | null, selected: string | null): LayerSpecification[] {
  const cluster: CircleLayerSpecification = {
    id: CLUSTER_LAYER,
    type: 'circle',
    source: APP_SOURCE,
    filter: ['has', 'point_count'],
    paint: {
      'circle-color': colors.marker,
      'circle-opacity': 0.85,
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
  const layers: LayerSpecification[] = [cluster, point, ring];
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

/** A font stack the style itself uses for text, or null when it has no glyphs. */
export function styleFont(style: StyleSpecification): string[] | null {
  if (!style.glyphs) return null;
  for (const layer of style.layers) {
    if (layer.type !== 'symbol') continue;
    const font = layer.layout?.['text-font'];
    if (Array.isArray(font) && font.length > 0 && font.every((f) => typeof f === 'string')) return font as string[];
  }
  return null;
}

/**
 * The provider's style with the app's source and layers on top. Used both
 * for the first style and as transformStyle on a theme switch, so nothing
 * the app added is lost and the camera stays where it was.
 */
export function withAppLayers(
  next: StyleSpecification,
  data: FeatureCollection<Point, CountryProperties>,
  colors: MapColors,
  selected: string | null,
): StyleSpecification {
  const sources = Object.fromEntries(Object.entries(next.sources).filter(([id]) => !id.startsWith('app-')));
  const layers = next.layers.filter((l) => !l.id.startsWith('app-'));
  return {
    ...next,
    sources: { ...sources, [APP_SOURCE]: appSource(data) },
    layers: [...layers, ...appLayers(colors, styleFont(next), selected)],
  };
}
