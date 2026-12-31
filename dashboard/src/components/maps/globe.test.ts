import { describe, expect, it } from 'vitest';
import type { StyleSpecification } from 'maplibre-gl';
import { wholeGlobeZoom } from './globe';
import { APP_SOURCE, GLOW_LAYER, PULSE_LAYER, withAppLayers, type MapColors } from './mapStyle';

describe('wholeGlobeZoom', () => {
  it('fits the shorter side, and zooms out away from the equator', () => {
    expect(wholeGlobeZoom(1200, 420, 0)).toBe(wholeGlobeZoom(420, 1200, 0));
    expect(wholeGlobeZoom(840, 840, 0) - wholeGlobeZoom(420, 420, 0)).toBeCloseTo(1);
    expect(wholeGlobeZoom(420, 420, 60)).toBeCloseTo(wholeGlobeZoom(420, 420, 0) - 1);
  });

  it('stays a number before the map has a size', () => {
    expect(Number.isFinite(wholeGlobeZoom(0, 0, 0))).toBe(true);
  });
});

describe('withAppLayers', () => {
  const base: StyleSpecification = {
    version: 8,
    sources: {},
    layers: [{ id: 'background', type: 'background', paint: { 'background-color': '#123456' } }],
  };
  const colors = { marker: '#ff0000' } as MapColors;
  const data = { type: 'FeatureCollection' as const, features: [] };

  it('draws any style as a globe with the app’s own places', () => {
    const style = withAppLayers(base, data, { theme: 'dark', styleUrl: 'https://maps.example.test/style', colors, selected: null });
    expect(style.projection).toEqual({ type: 'globe' });
    expect(style.sources).toHaveProperty(APP_SOURCE);
    expect(style.layers.map((l) => l.id)).toEqual(expect.arrayContaining(['background', GLOW_LAYER, PULSE_LAYER]));
  });

  it('keeps the colors of a style the owner chose', () => {
    const style = withAppLayers(base, data, { theme: 'dark', styleUrl: 'https://maps.example.test/style', colors, selected: null });
    expect(style.layers.find((l) => l.id === 'background')).toEqual(base.layers[0]);
  });
});
