// Where a service or router is reached from: the countries (or regions and
// cities) that sent it requests, with a way to open its requests and close.
import { describe, expect, it, vi } from 'vitest';
import { render } from 'vitest-browser-react';
import { DEFAULT_RANGE } from '@/hooks/useSummaries';
import type { GeographySpread, GeoLevel } from '@/utils/geo-drill';
import GeoWhereFrom from './GeoWhereFrom';

const interval = { from: '2026-01-02T00:00:00.000Z', to: '2026-01-02T01:00:00.000Z', complete: true };

const spread = (level: GeoLevel): GeographySpread => ({
  interval,
  subject: { by: 'service', name: 'web@docker' },
  level,
  countryCode: null,
  totals: { requests: 9 },
  items: [
    { countryCode: 'DE', regionCode: null, region: null, city: null, latitude: null, longitude: null, requests: 5 },
    { countryCode: 'FR', regionCode: null, region: null, city: null, latitude: null, longitude: null, requests: 3 },
  ],
  privateRequests: 1,
  unknownRequests: 0,
  notKnownRequests: 0,
  otherRequests: 0,
  collection: { approximate: false, collectedSince: '2026-01-01T00:00:00.000Z' },
});

describe('GeoWhereFrom', () => {
  it('lists the countries a service is reached from and opens its requests', async () => {
    const fetcher = vi.fn((_by: string, _name: string, level: GeoLevel) => () => Promise.resolve(spread(level)));
    const onClose = vi.fn();
    const onOpenRequests = vi.fn();
    const screen = await render(
      <GeoWhereFrom
        reach={{ by: 'service', name: 'web@docker' }}
        range={DEFAULT_RANGE}
        cities={false}
        onClose={onClose}
        onOpenRequests={onOpenRequests}
        fetcher={fetcher}
      />,
    );
    await expect.element(screen.getByRole('table', { name: 'Places web@docker is reached from' })).toBeVisible();
    await expect.element(screen.getByText('Private network')).toBeVisible();
    expect(fetcher).toHaveBeenCalledWith('service', 'web@docker', 'country', undefined);
    await screen.getByRole('button', { name: 'Open requests' }).click();
    expect(onOpenRequests).toHaveBeenCalledWith('service', 'web@docker');
    await screen.getByRole('button', { name: 'Close where from' }).click();
    expect(onClose).toHaveBeenCalled();
  });

  it('offers regions and cities only when they are counted', async () => {
    const fetcher = vi.fn((_by: string, _name: string, level: GeoLevel) => () => Promise.resolve(spread(level)));
    const screen = await render(
      <GeoWhereFrom reach={{ by: 'router', name: 'api' }} range={DEFAULT_RANGE} cities onClose={vi.fn()} fetcher={fetcher} />,
    );
    await screen.getByRole('radio', { name: 'Cities' }).click();
    await expect.element(screen.getByText(/Pick a country/)).toBeVisible();
    expect(fetcher).toHaveBeenLastCalledWith('router', 'api', 'city', undefined);
  });
});
