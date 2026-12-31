// The geography section shows the server's country counts for the range:
// the table first, the map from the same countries, private and unknown
// requests in the table only, and diagnostics from the server's status.
import { describe, expect, it, vi } from 'vitest';
import { render } from 'vitest-browser-react';
import { userEvent } from 'vitest/browser';
import { ApiError } from '@/api/client';
import { setTheme } from '@/test/theme';
import { textContrast } from '@/test/contrast';
import { geographyData, missingGeography } from '@/test/geography-fixtures';
import { DEFAULT_RANGE } from '@/hooks/useSummaries';
import type { GeographyState } from '@/hooks/useGeography';
import type { GeoDiagnostic } from '@/hooks/useGeoLocation';
import type { GeoLocation } from '@/utils/types';
import { selectionStore } from '@/utils/stores/selection-store';
import GeographySection from './GeographySection';

// The map card (T18.3) loads MapLibre and tiles; here it only shows what it
// got and selects France the way a click on the map does.
const mapRenders = { count: 0 };

vi.mock('../cards/InteractiveGeoMap', () => ({
  default: ({
    locations,
    selected,
    onSelectCountry,
  }: {
    locations: GeoLocation[];
    selected?: string | null;
    onSelectCountry?: (code: string | null) => void;
  }) => {
    mapRenders.count += 1;
    return (
    <div>
      <div data-testid="map">{locations.map((l) => `${l.country}:${l.count}`).join(' ')}</div>
      <div data-testid="map-selected">{selected ?? 'none'}</div>
      <button type="button" onClick={() => onSelectCountry?.('FR')}>
        Select France on the map
      </button>
    </div>
    );
  },
}));

function state(over: Partial<GeographyState> = {}): GeographyState {
  return { data: null, loading: false, error: null, reload: vi.fn(), ...over };
}

function renderSection(geography: GeographyState, diagnostic: GeoDiagnostic | null = null, denied = false) {
  return render(<GeographySection geography={geography} range={DEFAULT_RANGE} onRangeChange={vi.fn()} diagnostic={diagnostic} denied={denied} />);
}

describe('GeographySection', () => {
  it('shows the table and gives the map only the countries', async () => {
    const screen = await renderSection(state({ data: geographyData() }));
    const card = screen.getByRole('group', { name: 'Requests by location' });
    await expect.element(card.getByRole('table', { name: 'Requests by location' })).toBeVisible();
    await expect.element(card.getByTestId('location-table-total')).toHaveTextContent('Total 23 requests');
    await expect.element(screen.getByTestId('map')).toHaveTextContent('DE:6 FR:3 GB:2 US:1');
    await expect.element(screen.getByText('Cities are not recorded.', { exact: false })).toBeVisible();
  });

  it('shows the selected country with its share', async () => {
    const screen = await renderSection(state({ data: geographyData() }));
    const germany = screen.getByRole('button', { name: 'Germany' });
    (germany.element() as HTMLElement).focus();
    await userEvent.keyboard('{Enter}');
    await expect.element(screen.getByTestId('selected-country')).toHaveTextContent('Germany (DE): 6 requests, 26.1% of the total');
  });

  it('shares one selection between the table and the map', async () => {
    const screen = await renderSection(state({ data: geographyData() }));
    await userEvent.click(screen.getByRole('button', { name: 'Germany' }));
    await expect.element(screen.getByTestId('map-selected')).toHaveTextContent('DE');
    await userEvent.click(screen.getByRole('button', { name: 'Select France on the map' }));
    await expect.element(screen.getByRole('button', { name: 'France' })).toHaveAttribute('aria-pressed', 'true');
    await expect.element(screen.getByRole('button', { name: 'Germany' })).toHaveAttribute('aria-pressed', 'false');
    await expect.element(screen.getByTestId('selected-country')).toMatchTextContent('France (FR): 3 requests,');
  });

  it('a country picked in another view shows in the table and the map, with one map render per pick (D#184)', async () => {
    const screen = await renderSection(state({ data: geographyData() }));
    await expect.element(screen.getByTestId('map-selected')).toHaveTextContent('none');
    const before = mapRenders.count;
    selectionStore.select({ country: 'GB' });
    await expect.element(screen.getByTestId('map-selected')).toHaveTextContent('GB');
    await expect.element(screen.getByRole('button', { name: 'United Kingdom' })).toHaveAttribute('aria-pressed', 'true');
    expect(mapRenders.count - before).toBe(1);
    // A service pick is not the map's business: no render.
    selectionStore.select({ service: 'app@docker' });
    await new Promise((resolve) => requestAnimationFrame(() => requestAnimationFrame(resolve)));
    expect(mapRenders.count - before).toBe(1);
    // Another agent: the pick is gone.
    selectionStore.setAgent('agt_other');
    await expect.element(screen.getByTestId('map-selected')).toHaveTextContent('none');
  });

  it('draws no map when only private and unknown requests are known', async () => {
    const screen = await renderSection(state({ data: geographyData({ items: [], totals: { requests: 11, privateRequests: 6, unknownRequests: 5 } }) }));
    await expect.element(screen.getByRole('row', { name: /Private network/ })).toBeVisible();
    expect(screen.getByTestId('map').elements()).toHaveLength(0);
  });

  it('shows loading before anything arrives', async () => {
    const screen = await renderSection(state({ loading: true }));
    await expect.element(screen.getByText('Loading summaries…')).toBeVisible();
    await expect.element(screen.getByRole('radiogroup', { name: 'Time range' })).toBeVisible();
  });

  it('shows an error with a way to try again', async () => {
    const reload = vi.fn();
    const screen = await renderSection(state({ error: new ApiError(500, { error: 'internal', message: 'x' }), reload }));
    await expect.element(screen.getByText('Couldn’t load the summaries')).toBeVisible();
    await userEvent.click(screen.getByRole('button', { name: 'Try again' }));
    expect(reload).toHaveBeenCalledOnce();
  });

  it('says when the user may not see the agent', async () => {
    const screen = await renderSection(state({ error: new ApiError(403, { error: 'forbidden', message: 'x' }) }));
    await expect.element(screen.getByText('You don’t have permission to see these metrics.')).toBeVisible();
  });

  it('says when the user has no geography permission, and shows no figures', async () => {
    const screen = await renderSection(state(), null, true);
    await expect.element(screen.getByText('You don’t have permission to see locations.')).toBeVisible();
    expect(screen.getByRole('table').elements()).toHaveLength(0);
  });

  it('shows unknown totals as unknown, never as zero', async () => {
    const screen = await renderSection(state({ data: missingGeography }));
    await expect.element(screen.getByTestId('location-table-empty')).toHaveTextContent('Not known for this range yet');
    await expect.element(screen.getByText('Incomplete', { exact: true })).toBeVisible();
  });

  it('shows the server diagnostic', async () => {
    const screen = await renderSection(state({ data: geographyData() }), {
      reason: 'database_missing',
      message: 'No location database is loaded, so public addresses count as unknown.',
    });
    const note = screen.getByTestId('geo-diagnostic');
    await expect.element(note).toHaveAttribute('data-reason', 'database_missing');
    await expect.element(note).toMatchTextContent('No location database is loaded');
  });

  it.each(['light', 'dark'] as const)('keeps the table readable in the %s theme', async (theme) => {
    setTheme(theme);
    const screen = await renderSection(state({ data: geographyData() }), { reason: 'all_private_or_unknown', message: 'Every request in this range came from a private address.' });
    await expect.element(screen.getByText('Every request in this range came from a private address.')).toBeVisible();
    expect(textContrast(screen.getByText('Every request in this range came from a private address.').element())).toBeGreaterThanOrEqual(4.5);
    const germany = screen.getByRole('button', { name: 'Germany' });
    await expect.element(germany).toBeVisible();
    expect(textContrast(germany.element())).toBeGreaterThanOrEqual(4.5);
    setTheme('light');
  });
});
