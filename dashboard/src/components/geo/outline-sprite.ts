// The country outline sprite (scripts/build-outlines.mjs, T18.4) is put in
// the page once, hidden, the first time an outline is drawn. Its symbols are
// then drawn by <use href="#cc-XX">, so no row makes a request: the sprite
// comes in its own chunk, one cached request, and only when outlines are on.
import { codes } from '@/assets/country-outlines.manifest.json';

const KNOWN: ReadonlySet<string> = new Set(codes);

/** True for an upper-case ISO 3166-1 alpha-2 code the sprite has an outline for. */
export function hasCountryOutline(code: string | null | undefined): code is string {
  return typeof code === 'string' && /^[A-Z]{2}$/.test(code) && KNOWN.has(code);
}

const MARK = 'data-country-outlines';
let loading: Promise<void> | null = null;

/** Puts the sprite in the page once; later calls share the first load. */
export function loadOutlineSprite(): Promise<void> {
  if (typeof document === 'undefined') return Promise.resolve();
  if (document.querySelector(`[${MARK}]`)) return Promise.resolve();
  loading ??= import('@/assets/country-outlines.svg?raw')
    .then(({ default: svg }) => {
      if (document.querySelector(`[${MARK}]`)) return;
      // The sprite is our own generated file, parsed as SVG, never HTML.
      const parsed = new DOMParser().parseFromString(svg, 'image/svg+xml').documentElement;
      const holder = document.createElement('div');
      holder.setAttribute(MARK, '');
      holder.hidden = true;
      holder.setAttribute('aria-hidden', 'true');
      holder.style.cssText = 'position:absolute;width:0;height:0;overflow:hidden';
      holder.appendChild(document.importNode(parsed, true));
      document.body.appendChild(holder);
    })
    .catch(() => {
      loading = null;
    });
  return loading;
}
