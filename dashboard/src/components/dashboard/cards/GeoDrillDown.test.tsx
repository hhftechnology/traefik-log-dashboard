// The drill-down card walks from a country to its regions and cities and
// lists the services or routers of the open place, with a breadcrumb back.
import { describe, expect, it, vi } from 'vitest';
import { render } from 'vitest-browser-react';
import type { GeoDrillState } from '@/hooks/useGeoDrill';
import type { GeographyBreakdown, GeographyPlaces } from '@/utils/geo-drill';
import GeoDrillDown from './GeoDrillDown';

const interval = { from: '2026-01-02T00:00:00.000Z', to: '2026-01-02T01:00:00.000Z', complete: true };

const regions: GeographyPlaces = {
  interval,
  level: 'region',
  countryCode: 'DE',
  regionCode: null,
  totals: { requests: 7 },
  items: [
    { countryCode: 'DE', regionCode: 'BY', region: 'Bavaria', city: null, latitude: null, longitude: null, requests: 4 },
    { countryCode: 'DE', regionCode: 'BE', region: 'Berlin', city: null, latitude: null, longitude: null, requests: 2 },
  ],
  privateRequests: 0,
  unknownRequests: 0,
  notKnownRequests: 1,
  notCollectedRequests: 0,
  otherRequests: 0,
  collection: { approximate: false, collectedSince: '2026-01-01T00:00:00.000Z' },
};

const services: GeographyBreakdown = {
  interval,
  by: 'service',
  place: { countryCode: 'DE', regionCode: null, city: null },
  totals: { requests: 7 },
  items: [
    { name: 'web@docker', requests: 4 },
    { name: 'api@docker', requests: 3 },
  ],
  otherRequests: 0,
  collection: { approximate: true, collectedSince: '2026-01-02T00:30:00.000Z' },
};

function drill(over: Partial<GeoDrillState> = {}): GeoDrillState {
  return {
    path: { country: 'DE' },
    setPath: vi.fn(),
    by: 'service',
    setBy: vi.fn(),
    breakdown: true,
    cities: true,
    places: { data: regions, loading: false, error: null, reload: vi.fn() },
    services: { data: services, loading: false, error: null, reload: vi.fn() },
    ...over,
  };
}

describe('GeoDrillDown', () => {
  it('lists regions and services of a country, opens a region and asks where a service is reached from', async () => {
    const state = drill();
    const whereFrom = vi.fn();
    const screen = await render(<GeoDrillDown drill={state} onWhereFrom={whereFrom} />);
    await expect.element(screen.getByRole('table', { name: 'Regions' })).toBeVisible();
    await expect.element(screen.getByText('Region not known')).toBeVisible();
    await expect.element(screen.getByRole('table', { name: 'Services of this place' })).toBeVisible();
    await expect.element(screen.getByTestId('geo-collection-note')).toBeVisible();
    expect(screen.getByTestId('geo-collection-note').element().textContent).toContain('Collected since');
    await screen.getByRole('button', { name: 'Bavaria (BY)' }).click();
    expect(state.setPath).toHaveBeenCalledWith({ country: 'DE', region: 'BY' });
    await screen.getByRole('button', { name: 'Where web@docker is reached from' }).click();
    expect(whereFrom).toHaveBeenCalledWith('service', 'web@docker');
    await screen.getByRole('link', { name: 'World' }).click();
    expect(state.setPath).toHaveBeenCalledWith({});
  });

  it('says beside the place table when its own collection starts late or is approximate, apart from the services note', async () => {
    const late = { ...regions, notKnownRequests: 0, notCollectedRequests: 1, collection: { approximate: true, collectedSince: '2026-01-02T00:30:00.000Z' } };
    const screen = await render(<GeoDrillDown drill={drill({ places: { data: late, loading: false, error: null, reload: vi.fn() } })} />);
    await expect.element(screen.getByTestId('geo-places-collection-note')).toBeVisible();
    const text = screen.getByTestId('geo-places-collection-note').element().textContent ?? '';
    expect(text).toContain('Collected since');
    expect(text).toContain('Small entries may count low');
    await expect.element(screen.getByText('Not collected (cities off)')).toBeVisible();
    await expect.element(screen.getByTestId('geo-collection-note')).toBeVisible();
  });

  it('says when regions and cities are off, and when the breakdown is off', async () => {
    const off = await render(<GeoDrillDown drill={drill({ cities: false })} />);
    await expect.element(off.getByTestId('geo-cities-off')).toBeVisible();
    const none = await render(<GeoDrillDown drill={drill({ breakdown: false })} />);
    await expect.element(none.getByText('Services and routers by place are off')).toBeVisible();
  });

  it('shows nothing at the world level', async () => {
    const screen = await render(<GeoDrillDown drill={drill({ path: {} })} />);
    expect(screen.container.querySelector('[data-testid="geo-drill-down"]')).toBeNull();
  });
});
