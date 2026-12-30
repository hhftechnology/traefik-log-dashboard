// The map card's fallback (T18.3): with no WebGL2, or with the basemap
// turned off, the card never loads MapLibre and shows a static outline with
// the same countries, a banner that says why and a way to try again.
// Countries with no known centre are named under the map, never placed.
import { afterEach, describe, expect, it, vi } from 'vitest';
import { render } from 'vitest-browser-react';
import { userEvent } from 'vitest/browser';
import InteractiveGeoMap from './InteractiveGeoMap';

const locations = [
  { country: 'DE', count: 6 },
  { country: 'FR', count: 3 },
  { country: 'GB', count: 2 },
  { country: 'US', count: 1 },
];

function withoutWebGL2() {
  const original = HTMLCanvasElement.prototype.getContext;
  return vi.spyOn(HTMLCanvasElement.prototype, 'getContext').mockImplementation(function (this: HTMLCanvasElement, kind: string, ...rest: unknown[]) {
    if (kind === 'webgl2') return null;
    return (original as (...args: unknown[]) => RenderingContext | null).call(this, kind, ...rest);
  } as typeof original);
}

afterEach(() => {
  vi.restoreAllMocks();
  delete (window as { __DASHBOARD_CONFIG__?: unknown }).__DASHBOARD_CONFIG__;
});

describe('InteractiveGeoMap', () => {
  it('shows the static map and a banner when the browser has no WebGL2', async () => {
    const getContext = withoutWebGL2();
    const screen = await render(<InteractiveGeoMap locations={locations} selected="FR" />);
    const fallback = screen.getByTestId('map-fallback');
    await expect.element(fallback).toHaveAttribute('data-reason', 'webgl');
    await expect.element(screen.getByText('Interactive map unavailable in this browser')).toBeVisible();
    await expect.element(screen.getByRole('img', { name: /World outline/ })).toBeVisible();
    const dots = [...screen.getByTestId('static-map').element().querySelectorAll('circle')];
    expect(dots.map((d) => [d.dataset.code, Number(d.dataset.requests)])).toEqual([
      ['DE', 6],
      ['FR', 3],
      ['GB', 2],
      ['US', 1],
    ]);
    expect(dots.reduce((sum, d) => sum + Number(d.dataset.requests), 0)).toBe(12);
    expect(screen.getByTestId('map-frame').elements()).toHaveLength(0);

    await userEvent.click(screen.getByRole('button', { name: 'Try the map again' }));
    await expect.element(screen.getByTestId('map-fallback')).toHaveAttribute('data-reason', 'webgl');
    expect(getContext.mock.calls.filter(([kind]) => kind === 'webgl2').length).toBeGreaterThanOrEqual(2);
  });

  it('draws no basemap and asks for no tiles when the administrator turned it off', async () => {
    (window as { __DASHBOARD_CONFIG__?: unknown }).__DASHBOARD_CONFIG__ = {
      map: { enabled: false, lightStyleUrl: 'https://tiles.example.test/l', darkStyleUrl: 'https://tiles.example.test/d', attribution: '' },
    };
    const screen = await render(<InteractiveGeoMap locations={locations} />);
    await expect.element(screen.getByTestId('map-fallback')).toHaveAttribute('data-reason', 'disabled');
    await expect.element(screen.getByText('The basemap is turned off', { exact: false })).toBeVisible();
    expect(screen.getByRole('button', { name: 'Try the map again' }).elements()).toHaveLength(0);
  });

  it('names countries it cannot place instead of inventing a place', async () => {
    withoutWebGL2();
    const screen = await render(<InteractiveGeoMap locations={[...locations, { country: 'ZZ', count: 4 }]} />);
    await expect.element(screen.getByTestId('map-unplaced')).toHaveTextContent(/\(ZZ\)/);
    const codes = [...screen.getByTestId('static-map').element().querySelectorAll('circle')].map((d) => d.dataset.code);
    expect(codes).not.toContain('ZZ');
  });
});
