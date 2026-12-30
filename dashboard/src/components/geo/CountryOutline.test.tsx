// Country outlines (T18.4): a known code draws the sprite's symbol before the
// text, hidden from screen readers; private, unknown, unmapped and missing
// codes draw only the text; a country name is never turned into a code; the
// sprite is put in the page once however many outlines are drawn.
import { describe, expect, it } from 'vitest';
import { render } from 'vitest-browser-react';
import CountryOutline from './CountryOutline';
import { hasCountryOutline, loadOutlineSprite } from './outline-sprite';

const uses = (root: HTMLElement) => [...root.querySelectorAll('use')].map((u) => u.getAttribute('href'));

describe('CountryOutline', () => {
  it('draws DE as #cc-DE before the name, and the name stays the accessible text', async () => {
    const screen = await render(
      <ul>
        <li aria-label="Germany">
          <CountryOutline code="DE">Germany</CountryOutline>
        </li>
      </ul>,
    );
    await expect.element(screen.getByRole('listitem', { name: 'Germany' })).toBeVisible();
    await expect.element(screen.getByText('Germany', { exact: true })).toBeVisible();
    expect(uses(screen.container)).toEqual(['#cc-DE']);
    const svg = screen.container.querySelector('svg[data-code="DE"]');
    expect(svg?.getAttribute('aria-hidden')).toBe('true');
    expect(svg?.getAttribute('focusable')).toBe('false');
    await loadOutlineSprite();
    expect(document.getElementById('cc-DE')?.tagName.toLowerCase()).toBe('symbol');
    // The glyph takes its size from the box, not from the sprite.
    const box = (svg as SVGElement).getBoundingClientRect();
    expect(Math.round(box.width)).toBe(16);
  });

  it('draws only the text for XX, private, unknown and a missing code', async () => {
    const screen = await render(
      <div>
        <CountryOutline code="XX">Somewhere</CountryOutline>
        <CountryOutline code={null}>Private network</CountryOutline>
        <CountryOutline code={undefined}>Unknown location</CountryOutline>
        <CountryOutline code="private">Private</CountryOutline>
        <CountryOutline code="de">lower case</CountryOutline>
      </div>,
    );
    for (const text of ['Somewhere', 'Private network', 'Unknown location', 'Private', 'lower case']) {
      await expect.element(screen.getByText(text, { exact: true })).toBeVisible();
    }
    expect(uses(screen.container)).toEqual([]);
    expect(screen.container.querySelectorAll('[data-testid="country-outline"]')).toHaveLength(5);
  });

  it('never guesses a code from a name: Niger is not NG', async () => {
    const screen = await render(
      <div>
        <CountryOutline code={null}>Niger</CountryOutline>
        <CountryOutline code="NE">Niger</CountryOutline>
        <CountryOutline code="NG">Nigeria</CountryOutline>
      </div>,
    );
    expect(uses(screen.container)).toEqual(['#cc-NE', '#cc-NG']);
    expect(hasCountryOutline('Niger')).toBe(false);
    expect(hasCountryOutline('NE')).toBe(true);
  });

  it('puts the sprite in the page once for many outlines', async () => {
    const codes = ['DE', 'FR', 'US', 'JP', 'BR', 'FJ', 'ID', 'NZ'];
    const screen = await render(
      <div>
        {Array.from({ length: 400 }, (_, i) => (
          <CountryOutline key={i} code={codes[i % codes.length]}>
            {codes[i % codes.length]}
          </CountryOutline>
        ))}
      </div>,
    );
    await loadOutlineSprite();
    expect(screen.container.querySelectorAll('use')).toHaveLength(400);
    expect(document.querySelectorAll('[data-country-outlines]')).toHaveLength(1);
    for (const code of codes) expect(document.getElementById(`cc-${code}`)).not.toBeNull();
  });
});
