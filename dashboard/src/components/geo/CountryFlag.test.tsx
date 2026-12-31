// A country's flag is decoration beside its name: known codes get a picture,
// anything else a globe of the same width, and nothing is read out.
import { describe, expect, it } from 'vitest';
import { render } from 'vitest-browser-react';
import { ConfigContext, toDashboardConfig } from '@/utils/contexts/ConfigContext';
import { getRuntimeConfig } from '@/utils/config/runtime-config';
import CountryFlag, { CountryLabel } from './CountryFlag';
import { loadFlags } from './flags';

const box = (root: Element) => root.querySelector<HTMLElement>('[data-testid="country-flag"]')!;

describe('CountryFlag', () => {
  it('shows a flag before the name, hidden from screen readers', async () => {
    await loadFlags();
    const screen = await render(<CountryLabel code="JP">Japan</CountryLabel>);
    await expect.element(screen.getByText('Japan')).toBeVisible();
    await expect.poll(() => box(screen.container).querySelector('img')).not.toBeNull();
    const flag = box(screen.container);
    const image = flag.querySelector('img')!;
    await image.decode();
    expect(image.naturalWidth).toBeGreaterThan(0);
    expect([image.offsetWidth, image.offsetHeight]).toEqual([20, 14]);
    // A white flag needs an edge on a white page.
    expect(getComputedStyle(image).boxShadow).not.toBe('none');
    expect(flag.getAttribute('aria-hidden')).toBe('true');
  });

  it.each([null, undefined, 'de', 'private', 'ZZZ'])('shows a globe, not a flag, for %s', async (code) => {
    await loadFlags();
    const screen = await render(<CountryFlag code={code} />);
    expect(box(screen.container).querySelector('img')).toBeNull();
    expect(box(screen.container).querySelector('svg')).not.toBeNull();
    expect(box(screen.container).offsetWidth).toBe(20);
  });

  it('draws the outline instead when country outlines are on', async () => {
    const config = { ...toDashboardConfig(getRuntimeConfig()), countryOutlines: true };
    const screen = await render(
      <ConfigContext.Provider value={{ config, loading: false, error: null }}>
        <CountryLabel code="JP">Japan</CountryLabel>
      </ConfigContext.Provider>,
    );
    await expect.element(screen.getByText('Japan')).toBeVisible();
    expect(box(screen.container)).toBeNull();
  });
});
