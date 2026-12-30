// A small country silhouette before a country name or a client address
// (T18.4, behind features.countryOutlines). The outline is decoration: it is
// hidden from screen readers and the text beside it carries the meaning, so
// the name or address is always there and an address stays selectable.
//
// The code must already be a normalized upper-case ISO 3166-1 alpha-2 code
// from the data layer. A name is never turned into a code, so "Niger" never
// becomes NG. Private, unknown, unmapped or missing codes draw no outline,
// only the text, with a blank of the same width so rows stay aligned.
import type { ReactNode } from 'react';
import { useMountEffect } from '@/hooks/useMountEffect';
import { hasCountryOutline, loadOutlineSprite } from './outline-sprite';

export interface CountryOutlineProps {
  code: string | null | undefined;
  children?: ReactNode;
}

/** The glyph itself; mounting one makes sure the sprite is in the page. */
function Glyph({ code }: { code: string }) {
  useMountEffect(() => {
    void loadOutlineSprite();
  });
  return (
    <svg aria-hidden="true" focusable="false" viewBox="0 0 24 24" className="size-4 shrink-0 fill-current text-muted-foreground" data-code={code}>
      <use href={`#cc-${code}`} />
    </svg>
  );
}

export default function CountryOutline({ code, children }: CountryOutlineProps) {
  return (
    <span className="inline-flex min-w-0 max-w-full items-center gap-1.5" data-testid="country-outline">
      {hasCountryOutline(code) ? (
        <Glyph key={code} code={code} />
      ) : (
        <span aria-hidden="true" className="size-4 shrink-0" />
      )}
      {children}
    </span>
  );
}
